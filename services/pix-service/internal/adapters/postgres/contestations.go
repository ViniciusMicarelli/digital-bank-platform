package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/ports"
)

const contestationCols = `id, idempotency_key, transfer_id, end_to_end_id, payer_account_id, receiver_account_id,
	incoming_transfer_id, amount, reason, description, status, reserved_amount, blocked_amount, unrecoverable_amount,
	returned_amount, block_transaction_id, return_transfer_id, analysis_deadline_at, decision, decision_reason,
	decided_by, approved_by, decided_at, created_at, updated_at, payer_customer_id`

func scanContestation(row pgx.Row) (domain.Contestation, error) {
	var (
		c                                           domain.Contestation
		receiver, incoming, blockTx, returnTransfer *uuid.UUID
		customer                                    *uuid.UUID
		reason, status, decision                    string
		deadline, decidedAt                         *time.Time
	)
	err := row.Scan(&c.ID, &c.IdempotencyKey, &c.TransferID, &c.EndToEndID, &c.PayerAccountID, &receiver,
		&incoming, &c.Amount, &reason, &c.Description, &status, &c.ReservedAmount, &c.BlockedAmount, &c.UnrecoverableAmount,
		&c.ReturnedAmount, &blockTx, &returnTransfer, &deadline, &decision, &c.DecisionReason,
		&c.DecidedBy, &c.ApprovedBy, &decidedAt, &c.CreatedAt, &c.UpdatedAt, &customer)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, fmt.Errorf("%w: contestation", domain.ErrNotFound)
	}
	if err != nil {
		return c, err
	}
	c.Reason, c.Status, c.Decision = domain.ContestationReason(reason), domain.ContestationStatus(status), domain.Decision(decision)
	for dst, src := range map[*uuid.UUID]*uuid.UUID{&c.ReceiverAccountID: receiver, &c.IncomingTransferID: incoming,
		&c.BlockTransactionID: blockTx, &c.ReturnTransferID: returnTransfer} {
		if src != nil {
			*dst = *src
		}
	}
	if customer != nil {
		c.PayerCustomerID = *customer
	}
	if deadline != nil {
		c.AnalysisDeadlineAt = *deadline
	}
	if decidedAt != nil {
		c.DecidedAt = *decidedAt
	}
	return c, nil
}

func (s *Store) CreateContestation(ctx context.Context, c domain.Contestation, rules domain.ContestationRules, now time.Time, event outbox.Message) (*domain.Contestation, []byte, error) {
	var (
		existing *domain.Contestation
		fp       []byte
	)
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		// One creation per payer at a time: the monthly limit cannot be raced.
		// The payer is the customer when known (all their accounts share one
		// limit), else the account.
		payer := c.PayerAccountID
		if c.PayerCustomerID != uuid.Nil {
			payer = c.PayerCustomerID
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::TEXT, 0))`, "med:"+payer.String()); err != nil {
			return err
		}
		prev, err := scanContestation(tx.QueryRow(ctx, `SELECT `+contestationCols+` FROM pix_contestations WHERE idempotency_key = $1`, c.IdempotencyKey))
		if err == nil {
			if err := tx.QueryRow(ctx, `SELECT fingerprint FROM pix_contestations WHERE id = $1`, prev.ID).Scan(&fp); err != nil {
				return err
			}
			existing = &prev
			return nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		n, err := monthlyCount(ctx, tx, c.PayerAccountID, c.PayerCustomerID, monthStart)
		if err != nil {
			return err
		}
		if n >= rules.MonthlyLimit {
			return fmt.Errorf("%w: %d per month", domain.ErrContestationLimit, rules.MonthlyLimit)
		}
		// A rejected Pix was reviewed by analysts: it is contested again only
		// after the cooldown (never, by default). An expired one never was.
		var rejectedAt *time.Time
		if err := tx.QueryRow(ctx, `SELECT max(decided_at) FROM pix_contestations
			 WHERE transfer_id = $1 AND status = 'REJECTED'`, c.TransferID).Scan(&rejectedAt); err != nil {
			return err
		}
		if rejectedAt != nil && (rules.RejectCooldown <= 0 || now.Before(rejectedAt.Add(rules.RejectCooldown))) {
			return domain.ErrContestationRejected
		}
		if c.Internal() {
			// Reserve room on the receiver's incoming Pix before anything is
			// blocked, so a refund by the receiver cannot spend it meanwhile.
			in, err := scanTransfer(tx.QueryRow(ctx, `SELECT `+transferCols+` FROM pix_transfers
				WHERE idempotency_key = $1 FOR UPDATE`, "in-internal:"+c.TransferID.String()))
			if err != nil {
				return err
			}
			c.IncomingTransferID = in.ID
			c.ReservedAmount = max(min(c.Amount, in.Amount.Minor()-in.Refunded), 0)
			if c.ReservedAmount > 0 {
				if _, err := tx.Exec(ctx, `UPDATE pix_transfers SET refunded_amount = refunded_amount + $2 WHERE id = $1`,
					in.ID, c.ReservedAmount); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO pix_contestations (id, idempotency_key, fingerprint, transfer_id, end_to_end_id, payer_account_id,
			    receiver_account_id, incoming_transfer_id, amount, reason, description, status, reserved_amount, payer_customer_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
			c.ID, c.IdempotencyKey, c.Fingerprint(), c.TransferID, c.EndToEndID, c.PayerAccountID,
			nullable(c.ReceiverAccountID), nullable(c.IncomingTransferID), c.Amount, c.Reason, c.Description, c.Status, c.ReservedAmount,
			nullable(c.PayerCustomerID))
		if pg.IsUniqueViolation(err, "pix_contestations_one_active") {
			return domain.ErrContestationActive
		}
		if err != nil {
			return err
		}
		return outbox.Insert(ctx, tx, event)
	})
	return existing, fp, err
}

func (s *Store) ContestationByKey(ctx context.Context, key string) (domain.Contestation, []byte, error) {
	c, err := scanContestation(s.pool.QueryRow(ctx, `SELECT `+contestationCols+` FROM pix_contestations WHERE idempotency_key = $1`, key))
	if err != nil {
		return c, nil, err
	}
	var fp []byte
	err = s.pool.QueryRow(ctx, `SELECT fingerprint FROM pix_contestations WHERE id = $1`, c.ID).Scan(&fp)
	return c, fp, err
}

func (s *Store) Contestation(ctx context.Context, id uuid.UUID) (domain.Contestation, error) {
	return scanContestation(s.pool.QueryRow(ctx, `SELECT `+contestationCols+` FROM pix_contestations WHERE id = $1`, id))
}

func (s *Store) UpdateContestation(ctx context.Context, id uuid.UUID, change func(c *domain.Contestation) (ports.ContestationEffects, error)) (domain.Contestation, error) {
	var out domain.Contestation
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		c, err := scanContestation(tx.QueryRow(ctx, `SELECT `+contestationCols+` FROM pix_contestations WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		fx, err := change(&c)
		if err != nil {
			return err
		}
		if fx.ReturnMirror != nil && fx.Return != nil {
			if _, _, err := insertTransfer(ctx, tx, *fx.Return); err != nil {
				return err
			}
			if _, _, err := insertTransfer(ctx, tx, *fx.ReturnMirror); err != nil {
				return err
			}
			// Both rows are born COMPLETED: insertTransfer stores the status it is given.
		}
		if fx.ReleaseReserved > 0 && c.IncomingTransferID != uuid.Nil {
			if _, err := tx.Exec(ctx, `UPDATE pix_transfers SET refunded_amount = refunded_amount - $2 WHERE id = $1`,
				c.IncomingTransferID, fx.ReleaseReserved); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
			UPDATE pix_contestations SET status = $2, reserved_amount = $3, blocked_amount = $4, unrecoverable_amount = $5,
			    returned_amount = $6, block_transaction_id = $7, return_transfer_id = $8, analysis_deadline_at = $9,
			    decision = $10, decision_reason = $11, decided_by = $12, approved_by = $13, decided_at = $14, updated_at = now(),
			    attempts = 0, last_attempt_at = NULL
			 WHERE id = $1`,
			c.ID, c.Status, c.ReservedAmount, c.BlockedAmount, c.UnrecoverableAmount, c.ReturnedAmount,
			nullable(c.BlockTransactionID), nullable(c.ReturnTransferID), nullableTime(c.AnalysisDeadlineAt),
			c.Decision, c.DecisionReason, c.DecidedBy, c.ApprovedBy, nullableTime(c.DecidedAt))
		if err != nil {
			return err
		}
		for _, ev := range fx.Events {
			if err := outbox.Insert(ctx, tx, ev); err != nil {
				return err
			}
		}
		out = c
		return nil
	})
	return out, err
}

func (s *Store) ContestationsFor(ctx context.Context, account uuid.UUID, receiver bool, limit int) ([]domain.Contestation, error) {
	col := "payer_account_id"
	if receiver {
		col = "receiver_account_id"
	}
	rows, err := s.pool.Query(ctx, `SELECT `+contestationCols+` FROM pix_contestations WHERE `+col+` = $1
		ORDER BY created_at DESC, id DESC LIMIT $2`, account, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Contestation, error) { return scanContestation(r) })
}

func (s *Store) ContestationQueue(ctx context.Context, statuses []domain.ContestationStatus, limit int) ([]domain.Contestation, error) {
	list := make([]string, len(statuses))
	for i, st := range statuses {
		list[i] = string(st)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+contestationCols+` FROM pix_contestations WHERE status = ANY($1)
		ORDER BY created_at, id LIMIT $2`, list, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Contestation, error) { return scanContestation(r) })
}

func (s *Store) UnfinishedContestations(ctx context.Context, before, now time.Time, base, ceiling time.Duration, limit int) ([]uuid.UUID, error) {
	// A row that failed waits base * 2^attempts (capped) after its last
	// attempt, and the scan serves the least recently attempted first: a few
	// rows that always fail cannot keep the others out of the batch.
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM pix_contestations
		 WHERE manual_review_at IS NULL
		   AND ((status IN ('REQUESTED', 'ACCEPTING', 'REJECTING', 'EXPIRING') AND updated_at < $1)
		     OR (status = 'BLOCKED' AND analysis_deadline_at <= $2))
		   AND (last_attempt_at IS NULL
		     OR last_attempt_at + make_interval(secs => LEAST($3::float8 * power(2, LEAST(GREATEST(attempts - 1, 0), 20)), $4::float8)) <= $2)
		 ORDER BY COALESCE(last_attempt_at, updated_at), id LIMIT $5`,
		before, now, base.Seconds(), ceiling.Seconds(), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (uuid.UUID, error) {
		var id uuid.UUID
		return id, r.Scan(&id)
	})
}

func (s *Store) RecordContestationAttempt(ctx context.Context, id uuid.UUID, now time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `UPDATE pix_contestations SET attempts = attempts + 1, last_attempt_at = $2
		 WHERE id = $1 RETURNING attempts`, id, now).Scan(&n)
	return n, err
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// monthlyCount counts by customer, which is what the limit is about. While a
// row has no customer (opened before migration 0007, not yet backfilled) it is
// counted for its own account, so the count never drops below what the account
// already did.
func monthlyCount(ctx context.Context, q queryRower, account, customer uuid.UUID, monthStart time.Time) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM pix_contestations
		 WHERE created_at >= $3
		   AND (payer_customer_id = $2 OR (payer_customer_id IS NULL AND payer_account_id = $1)
		        OR ($2::uuid IS NULL AND payer_account_id = $1))`,
		account, nullable(customer), monthStart).Scan(&n)
	return n, err
}

func (s *Store) MonthlyContestationCount(ctx context.Context, account, customer uuid.UUID, monthStart time.Time) (int, error) {
	return monthlyCount(ctx, s.pool, account, customer, monthStart)
}

func (s *Store) ContestationAccountsWithoutCustomer(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT payer_account_id FROM pix_contestations
		 WHERE payer_customer_id IS NULL AND payer_account_id > $1
		 ORDER BY payer_account_id LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (uuid.UUID, error) {
		var id uuid.UUID
		return id, r.Scan(&id)
	})
}

func (s *Store) SetContestationCustomer(ctx context.Context, account, customer uuid.UUID, batch int) (int, error) {
	total := 0
	for {
		tag, err := s.pool.Exec(ctx, `UPDATE pix_contestations SET payer_customer_id = $2
			 WHERE id IN (SELECT id FROM pix_contestations WHERE payer_account_id = $1 AND payer_customer_id IS NULL
			              LIMIT $3 FOR UPDATE SKIP LOCKED)`, account, customer, batch)
		if err != nil {
			return total, err
		}
		total += int(tag.RowsAffected())
		if tag.RowsAffected() == 0 {
			return total, nil
		}
	}
}

func (s *Store) ContestationBacklog(ctx context.Context, now time.Time, within time.Duration) (manual, near int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE manual_review_at IS NOT NULL),
		count(*) FILTER (WHERE status = 'BLOCKED' AND decision = '' AND analysis_deadline_at <= $1)
		FROM pix_contestations
		WHERE manual_review_at IS NOT NULL OR status = 'BLOCKED'`, now.Add(within)).Scan(&manual, &near)
	return manual, near, err
}

// LockContestation holds a transaction-scoped advisory lock on the contestation
// until release. The waiting is done by the database with lock_timeout, so a
// crashed holder frees the lock with its connection.
func (s *Store) LockContestation(ctx context.Context, id uuid.UUID, wait time.Duration) (func(), error) {
	// A slot first: a holder is only admitted if the pool keeps connections
	// for the work it will do under the lock. Waiting for a slot counts in
	// the same wait as the lock itself.
	if err := s.takeLockSlot(ctx, id, wait); err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		<-s.lockSlots
		return nil, err
	}
	release := func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		<-s.lockSlots
	}
	key := "med-decide:" + id.String()
	if wait <= 0 {
		var got bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1::TEXT, 0))`, key).Scan(&got); err != nil {
			release()
			return nil, err
		}
		if !got {
			release()
			return nil, fmt.Errorf("%w: contestation %s", domain.ErrBusy, id)
		}
		return release, nil
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL lock_timeout = '%dms'`, max(wait.Milliseconds(), 1))); err != nil {
		release()
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::TEXT, 0))`, key); err != nil {
		release()
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" { // lock_not_available
			return nil, fmt.Errorf("%w: contestation %s", domain.ErrBusy, id)
		}
		return nil, err
	}
	return release, nil
}

func (s *Store) takeLockSlot(ctx context.Context, id uuid.UUID, wait time.Duration) error {
	select {
	case s.lockSlots <- struct{}{}:
		return nil
	default:
	}
	if wait <= 0 {
		return fmt.Errorf("%w: contestation %s", domain.ErrBusy, id)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case s.lockSlots <- struct{}{}:
		return nil
	case <-timer.C:
		return fmt.Errorf("%w: contestation %s", domain.ErrBusy, id)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Store) ParkContestation(ctx context.Context, id uuid.UUID, now time.Time, reason string) error {
	_, err := s.pool.Exec(ctx, `UPDATE pix_contestations SET manual_review_at = $2, manual_review_reason = $3
		 WHERE id = $1 AND manual_review_at IS NULL`, id, now, reason)
	return err
}
