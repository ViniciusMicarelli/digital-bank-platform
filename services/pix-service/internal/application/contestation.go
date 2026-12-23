package application

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/document"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/telemetry"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/ports"
)

// Fraud contestation of a sent Pix (simulated MED). Every step is idempotent
// and keyed by the contestation id, and the state is written before the
// effect it asks for, so Process can be re-run after any crash:
//
//	REQUESTED -> block -> BLOCKED | NOT_RECOVERABLE
//	BLOCKED -> decision -> ACCEPTING | REJECTING | EXPIRING -> money moves -> RETURNED | REJECTED | EXPIRED
//
// All deadlines, the monthly limit and the four-eyes threshold are
// configuration of the simulation (domain.ContestationRules).

// decideLockWait is how long a decision waits for another one on the same
// contestation. A holder is busy with at most a few calls to the ledger, so
// waiting that long never hides a real outage: if it runs out the caller gets
// ErrBusy (IN_PROGRESS, retry with the same Idempotency-Key), not RETRY_LATER.
const decideLockWait = 30 * time.Second

// contestationLocks serializes work on one contestation inside this process,
// so waiters queue here and only the one that is about to run holds a database
// connection (a pile of waiters cannot starve the pool the holder needs).
type contestationLocks struct {
	mu sync.Mutex
	m  map[uuid.UUID]*localLock
}

type localLock struct {
	ch   chan struct{}
	refs int
}

func (l *contestationLocks) acquire(ctx context.Context, id uuid.UUID, wait time.Duration) (func(), error) {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[uuid.UUID]*localLock{}
	}
	e := l.m[id]
	if e == nil {
		e = &localLock{ch: make(chan struct{}, 1)}
		l.m[id] = e
	}
	e.refs++
	l.mu.Unlock()
	drop := func() {
		l.mu.Lock()
		if e.refs--; e.refs == 0 {
			delete(l.m, id)
		}
		l.mu.Unlock()
	}
	if wait <= 0 {
		select {
		case e.ch <- struct{}{}:
		default:
			drop()
			return nil, fmt.Errorf("%w: contestation %s", domain.ErrBusy, id)
		}
	} else {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case e.ch <- struct{}{}:
		case <-timer.C:
			drop()
			return nil, fmt.Errorf("%w: contestation %s", domain.ErrBusy, id)
		case <-ctx.Done():
			drop()
			return nil, ctx.Err()
		}
	}
	return func() { <-e.ch; drop() }, nil
}

// lockContestation serializes decisions and effects on one contestation: first
// in this process, then across instances in the database.
func (s *Service) lockContestation(ctx context.Context, id uuid.UUID, wait time.Duration) (func(), error) {
	local, err := s.locks.acquire(ctx, id, wait)
	if err != nil {
		return nil, err
	}
	remote, err := s.store.LockContestation(ctx, id, wait)
	if err != nil {
		local()
		return nil, err
	}
	return func() { remote(); local() }, nil
}

// SetContestationRules replaces the simulation parameters.
func (s *Service) SetContestationRules(r domain.ContestationRules) { s.rules = r }

// ContestationRules returns the parameters in force.
func (s *Service) ContestationRules() domain.ContestationRules { return s.rules }

// SetApprovals sets where a four-eyes decision is verified. Without it, a
// decision above the threshold is refused: the service never takes the names
// of two analysts on faith.
func (s *Service) SetApprovals(a ports.Approvals) { s.approvals = a }

// SetMED replaces the simulated block at other banks.
func (s *Service) SetMED(m ports.MED) { s.med = m }

// OpenContestation records the payer's contestation of a Pix they sent and
// drives the precautionary block as far as it can go. Retrying with the same
// key returns the same contestation.
func (s *Service) OpenContestation(ctx context.Context, idemKey string, account, transferID uuid.UUID, reason domain.ContestationReason, description string) (domain.Contestation, error) {
	t, err := s.store.Transfer(ctx, transferID)
	if err != nil {
		return domain.Contestation{}, err
	}
	if t.AccountID != account {
		return domain.Contestation{}, fmt.Errorf("%w: pix transfer", domain.ErrNotFound)
	}
	if t.Direction != domain.Outgoing {
		return domain.Contestation{}, fmt.Errorf("%w: only whoever sent the Pix can contest it", domain.ErrNotContestable)
	}
	probe := domain.Contestation{PayerAccountID: account, TransferID: transferID, Reason: reason, Description: description, Amount: t.Amount.Minor()}
	// A retry returns what was created even after the window has closed.
	if prev, fp, err := s.store.ContestationByKey(ctx, idemKey); err == nil {
		if string(fp) != string(probe.Fingerprint()) {
			return domain.Contestation{}, fmt.Errorf("%w: %q", domain.ErrIdempotencyConflict, idemKey)
		}
		return s.processContestation(ctx, prev.ID)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return domain.Contestation{}, err
	}

	holder, err := s.accounts.Holder(ctx, account)
	if err != nil {
		return domain.Contestation{}, err
	}
	now := s.now()
	c, err := domain.NewContestation(idemKey, t, reason, description, s.rules, now)
	if err != nil {
		return domain.Contestation{}, err
	}
	c.PayerCustomerID = holder.CustomerID
	opened, err := s.event(ctx, "pix.contestation.opened", c.ID.String(), contestationPayload(c))
	if err != nil {
		return domain.Contestation{}, err
	}
	existing, fp, err := s.store.CreateContestation(ctx, c, s.rules, now, opened)
	if err != nil {
		return domain.Contestation{}, err
	}
	if existing != nil {
		if string(fp) != string(c.Fingerprint()) {
			return domain.Contestation{}, fmt.Errorf("%w: %q", domain.ErrIdempotencyConflict, idemKey)
		}
		c = *existing
	}
	telemetry.BusinessEvents.WithLabelValues("pix.contestation.opened", string(domain.ContestationRequested)).Inc()
	return s.processContestation(ctx, c.ID)
}

// BackfillContestationCustomers gives every old contestation its payer's
// customer (account-service is the source: pix-service cannot join its
// database). Idempotent and safe to run at every startup; an account that
// cannot be read now is left for the next run, and the monthly count meanwhile
// falls back to the account. It returns how many rows it filled.
func (s *Service) BackfillContestationCustomers(ctx context.Context) int {
	const accountsPerPage, rowsPerBatch = 200, 1000
	filled := 0
	// Pages by account id (a cursor), so accounts whose customer cannot be
	// resolved now are passed over once instead of being met again forever.
	var after uuid.UUID
	for {
		accounts, err := s.store.ContestationAccountsWithoutCustomer(ctx, after, accountsPerPage)
		if err != nil {
			s.log.ErrorContext(ctx, "contestation customer backfill scan", "error", err)
			return filled
		}
		if len(accounts) == 0 {
			return filled
		}
		for _, account := range accounts {
			after = account
			holder, err := s.accounts.Holder(ctx, account)
			if err != nil || holder.CustomerID == uuid.Nil {
				s.log.WarnContext(ctx, "contestation customer backfill: customer unknown", "account_id", account, "error", err)
				continue
			}
			n, err := s.store.SetContestationCustomer(ctx, account, holder.CustomerID, rowsPerBatch)
			filled += n
			if err != nil {
				s.log.ErrorContext(ctx, "contestation customer backfill update", "account_id", account, "error", err)
			}
		}
	}
}

// Contestation returns one contestation.
func (s *Service) Contestation(ctx context.Context, id uuid.UUID) (domain.Contestation, error) {
	return s.store.Contestation(ctx, id)
}

// Contestations lists a payer's contestations, or (receiver true) those that
// blocked money of the account.
func (s *Service) Contestations(ctx context.Context, account uuid.UUID, receiver bool, limit int) ([]domain.Contestation, error) {
	return s.store.ContestationsFor(ctx, account, receiver, pageSize(limit))
}

// pageSize keeps a missing or absurd limit from returning nothing or everything.
func pageSize(limit int) int {
	if limit <= 0 || limit > 100 {
		return 50
	}
	return limit
}

// ContestationQueue is the analysts' queue: the contestations in the given
// statuses (default: waiting for a decision), oldest first.
func (s *Service) ContestationQueue(ctx context.Context, statuses []domain.ContestationStatus, limit int) ([]domain.Contestation, error) {
	if len(statuses) == 0 {
		statuses = []domain.ContestationStatus{domain.ContestationBlocked}
	}
	return s.store.ContestationQueue(ctx, statuses, pageSize(limit))
}

// DecideContestation records an analyst's decision and finishes it. Above the
// four-eyes threshold the decision must come with an approval that a second,
// different analyst really granted: it is checked at the back office, never
// inferred from the names in the request. Repeating the same decision (a
// retry, or two analysts racing) is harmless: the money moves once. A decision
// at or after the deadline is refused and the block is released instead.
func (s *Service) DecideContestation(ctx context.Context, id uuid.UUID, d domain.Decision, reason, by, approvedBy string) (domain.Contestation, error) {
	// One decision at a time on this contestation, from the check of the
	// analysts to the last ledger call. The first to get here decides; the next
	// finds the outcome already recorded and gets the same answer (same
	// decision) or ErrContestationDecided (another one), never a ledger error
	// caused by two settlements racing.
	// An id that does not exist is refused before any lock or connection is held.
	if _, err := s.store.Contestation(ctx, id); err != nil {
		return domain.Contestation{}, err
	}
	release, err := s.lockContestation(ctx, id, decideLockWait)
	if err != nil {
		return domain.Contestation{}, err
	}
	defer release()
	by, approvedBy, err = s.verifiedAnalysts(ctx, id, d, by, approvedBy)
	if err != nil {
		return domain.Contestation{}, err
	}
	_, err = s.store.UpdateContestation(ctx, id, func(c *domain.Contestation) (ports.ContestationEffects, error) {
		// The clock is read under the row lock: the deadline is compared with
		// the moment the decision is really recorded, not the moment it arrived.
		return ports.ContestationEffects{}, c.Decide(d, reason, by, approvedBy, s.rules, s.now())
	})
	if errors.Is(err, domain.ErrContestationExpired) {
		if _, perr := s.processLocked(ctx, id); perr != nil && !errors.Is(perr, domain.ErrBusy) {
			s.log.WarnContext(ctx, "release expired contestation", "contestation_id", id, "error", perr)
		}
		return domain.Contestation{}, err
	}
	if err != nil {
		return domain.Contestation{}, err
	}
	return s.processLocked(ctx, id)
}

// verifiedAnalysts returns the two analysts a decision will be recorded with.
// Up to the threshold they are what the caller says. Above it, they are the
// ones of the approval the back office confirms for this very decision; a
// decision already recorded is not checked again (a retry may come after the
// approval was settled, and it moves nothing).
func (s *Service) verifiedAnalysts(ctx context.Context, id uuid.UUID, d domain.Decision, by, approvedBy string) (string, string, error) {
	c, err := s.store.Contestation(ctx, id)
	if err != nil {
		return "", "", err
	}
	if !c.NeedsSecondAnalyst(s.rules) || c.Decision != "" || c.Status != domain.ContestationBlocked ||
		(d != domain.DecisionAccept && d != domain.DecisionReject) {
		return by, approvedBy, nil
	}
	if by == "" || approvedBy == "" || by == approvedBy {
		return "", "", fmt.Errorf("%w: amounts above the threshold need two different analysts", domain.ErrSameAnalyst)
	}
	if s.approvals == nil {
		return "", "", fmt.Errorf("%w: approvals are not configured", domain.ErrApprovalRequired)
	}
	a, err := s.approvals.ContestationApproval(ctx, id, d)
	if err != nil {
		return "", "", err
	}
	if a.RequestedBy == "" || a.ApprovedBy == "" || a.RequestedBy == a.ApprovedBy {
		return "", "", fmt.Errorf("%w: the approval has no two different analysts", domain.ErrApprovalRequired)
	}
	if by != a.RequestedBy || approvedBy != a.ApprovedBy {
		return "", "", fmt.Errorf("%w: the analysts do not match the approval", domain.ErrApprovalRequired)
	}
	return a.RequestedBy, a.ApprovedBy, nil
}

// processContestation advances a contestation until it is finished, waits for
// an analyst, or a step fails (the recovery worker retries it).
func (s *Service) processContestation(ctx context.Context, id uuid.UUID) (domain.Contestation, error) {
	release, err := s.lockContestation(ctx, id, decideLockWait)
	if err != nil {
		return domain.Contestation{}, err
	}
	defer release()
	return s.processLocked(ctx, id)
}

// processLocked is processContestation for a caller that already holds the
// contestation's lock.
func (s *Service) processLocked(ctx context.Context, id uuid.UUID) (domain.Contestation, error) {
	for {
		c, err := s.store.Contestation(ctx, id)
		if err != nil {
			return domain.Contestation{}, err
		}
		before := c.Status
		switch c.Status {
		case domain.ContestationRequested:
			err = s.blockContestation(ctx, c)
		case domain.ContestationBlocked:
			var due bool
			if _, err = s.store.UpdateContestation(ctx, id, func(c *domain.Contestation) (ports.ContestationEffects, error) {
				var err error
				due, err = c.Expire(s.now())
				return ports.ContestationEffects{}, err
			}); err != nil || !due {
				return c, err
			}
		case domain.ContestationAccepting, domain.ContestationRejecting, domain.ContestationExpiring:
			err = s.settleContestation(ctx, c)
		default:
			return c, nil
		}
		if err != nil {
			return c, err
		}
		if latest, err := s.store.Contestation(ctx, id); err != nil || latest.Status == before && latest.Status != domain.ContestationBlocked {
			return latest, err
		}
	}
}

func (s *Service) contestationMetadata(c domain.Contestation) map[string]string {
	return map[string]string{
		"contestation_id": c.ID.String(), "pix_transfer_id": c.TransferID.String(),
		"end_to_end_id": c.EndToEndID, "requested_minor": fmt.Sprint(c.Amount),
	}
}

// blockContestation asks for the precautionary block and records its outcome.
func (s *Service) blockContestation(ctx context.Context, c domain.Contestation) error {
	var (
		held int64
		txID uuid.UUID
	)
	switch {
	case !c.Internal():
		blocked, err := s.med.Block(ctx, c.EndToEndID, mustBRL(c.Amount))
		if err != nil {
			return err
		}
		held = blocked.Minor()
	case c.ReservedAmount == 0:
		// The receiver already returned or is returning everything.
	default:
		res, err := s.txs.BlockForMED(ctx, "med:"+c.ID.String()+":block", c.ReceiverAccountID, c.PayerAccountID,
			mustBRL(c.ReservedAmount), "Devolução por contestação de Pix (MED)", s.contestationMetadata(c))
		if err != nil {
			if rej, ok := domain.AsRejected(err); ok {
				s.log.InfoContext(ctx, "med block refused", "contestation_id", c.ID, "reason", rej.Reason)
				break
			}
			return err
		}
		txID = res.ID
		switch res.Status {
		case "RESERVED":
			held = res.Amount.Minor()
		case "FAILED": // nothing available to block
		default:
			return fmt.Errorf("transaction %s still %s", res.ID, res.Status)
		}
	}
	now := s.now()
	_, err := s.store.UpdateContestation(ctx, c.ID, func(c *domain.Contestation) (ports.ContestationEffects, error) {
		if c.Status != domain.ContestationRequested {
			return ports.ContestationEffects{}, nil // someone else finished this step
		}
		if err := c.Blocked(held, s.rules, now); err != nil {
			return ports.ContestationEffects{}, err
		}
		c.BlockTransactionID = txID
		ev, err := s.event(ctx, "pix.contestation.blocked", c.ID.String(), contestationPayload(*c))
		if err != nil {
			return ports.ContestationEffects{}, err
		}
		// Give back the room that could not be blocked.
		return ports.ContestationEffects{Events: []outbox.Message{ev}, ReleaseReserved: c.ReservedAmount - held}, nil
	})
	return err
}

// settleContestation performs the money movement of a decision and closes it.
func (s *Service) settleContestation(ctx context.Context, c domain.Contestation) error {
	accept := c.Status == domain.ContestationAccepting
	var fx ports.ContestationEffects
	var returned *domain.Transfer // external receiver: the payer's incoming credit
	if c.BlockedAmount > 0 {
		switch {
		case accept && c.Internal():
			if _, err := s.txs.Complete(ctx, c.BlockTransactionID); err != nil {
				return err
			}
			refund, mirror, err := s.returnTransfers(ctx, c)
			if err != nil {
				return err
			}
			fx.Return, fx.ReturnMirror = &refund, &mirror
		case accept:
			t, err := s.creditExternalReturn(ctx, c)
			if err != nil {
				return err
			}
			returned = &t
		case c.Internal():
			if _, err := s.txs.Compensate(ctx, c.BlockTransactionID, "MED_"+string(c.Decision)); err != nil {
				return err
			}
			fx.ReleaseReserved = c.BlockedAmount
		}
	}
	_, err := s.store.UpdateContestation(ctx, c.ID, func(c *domain.Contestation) (ports.ContestationEffects, error) {
		if c.Status != domain.ContestationAccepting && c.Status != domain.ContestationRejecting && c.Status != domain.ContestationExpiring {
			return ports.ContestationEffects{}, nil // already settled by another worker
		}
		if err := c.Settled(); err != nil {
			return ports.ContestationEffects{}, err
		}
		switch {
		case fx.Return != nil:
			c.ReturnTransferID = fx.Return.ID
		case returned != nil:
			c.ReturnTransferID = returned.ID
		}
		ev, err := s.event(ctx, "pix.contestation.decided", c.ID.String(), contestationPayload(*c))
		if err != nil {
			return ports.ContestationEffects{}, err
		}
		out := fx
		out.Events = []outbox.Message{ev}
		if out.Return != nil {
			sent, err := s.event(ctx, "pix.transfer.completed", out.Return.ID.String(), transferPayload(*out.Return))
			if err != nil {
				return ports.ContestationEffects{}, err
			}
			received, err := s.event(ctx, "pix.transfer.received", out.ReturnMirror.ID.String(), transferPayload(*out.ReturnMirror))
			if err != nil {
				return ports.ContestationEffects{}, err
			}
			out.Events = append(out.Events, sent, received)
		}
		return out, nil
	})
	if err == nil {
		telemetry.BusinessEvents.WithLabelValues("pix.contestation.decided", string(c.Decision)).Inc()
	}
	return err
}

// returnTransfers builds the refund of the blocked money (receiver -> payer,
// already completed: the capture moved it) and the payer's incoming record.
// The room was reserved on the incoming Pix when the block was placed, so the
// database CHECK on refunded_amount already guarantees that what is returned,
// together with earlier refunds, never exceeds the original amount.
func (s *Service) returnTransfers(ctx context.Context, c domain.Contestation) (domain.Transfer, domain.Transfer, error) {
	receiver, err := s.accounts.Holder(ctx, c.ReceiverAccountID)
	if err != nil {
		return domain.Transfer{}, domain.Transfer{}, fmt.Errorf("read receiver: %w", err)
	}
	payer, err := s.accounts.Holder(ctx, c.PayerAccountID)
	if err != nil {
		return domain.Transfer{}, domain.Transfer{}, fmt.Errorf("read payer: %w", err)
	}
	amount := mustBRL(c.BlockedAmount)
	refund := domain.Transfer{
		// Deterministic ids: a retry after a crash builds the same rows.
		ID:             uuid.NewSHA1(uuid.NameSpaceOID, []byte("med-return:"+c.ID.String())),
		IdempotencyKey: "med-return:" + c.ID.String(),
		EndToEndID:     domain.NewEndToEndID(domain.OurISPB, s.now()),
		Direction:      domain.Outgoing, Status: domain.StatusCompleted,
		AccountID: c.ReceiverAccountID, InternalAccountID: c.PayerAccountID,
		Counterparty: domain.Party{
			Name: payer.Name, DocumentMasked: document.MaskCPF(payer.Document),
			ISPB: domain.OurISPB, BankName: domain.OurBankName,
		},
		Amount: amount, Description: "Devolução por contestação (MED)",
		TransactionID: c.BlockTransactionID, RefundOf: c.IncomingTransferID,
	}
	mirror := refund.IncomingMirror(domain.Party{
		Name: receiver.Name, DocumentMasked: document.MaskCPF(receiver.Document),
		ISPB: domain.OurISPB, BankName: domain.OurBankName,
	})
	mirror.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("med-return-in:"+c.ID.String()))
	return refund, mirror, nil
}

// creditExternalReturn credits the payer with what another bank returned.
func (s *Service) creditExternalReturn(ctx context.Context, c domain.Contestation) (domain.Transfer, error) {
	original, err := s.store.Transfer(ctx, c.TransferID)
	if err != nil {
		return domain.Transfer{}, err
	}
	in := domain.Transfer{
		ID:             uuid.NewSHA1(uuid.NameSpaceOID, []byte("med-return-ext:"+c.ID.String())),
		IdempotencyKey: "med-return:" + c.ID.String(),
		EndToEndID:     domain.NewEndToEndID(domain.OurISPB, s.now()),
		Direction:      domain.Incoming, Status: domain.StatusCreated,
		AccountID: c.PayerAccountID, Key: original.Key, Counterparty: original.Counterparty,
		Amount: mustBRL(c.BlockedAmount), Description: "Devolução por contestação (MED)",
	}
	existing, _, err := s.store.CreateTransfer(ctx, in)
	if err != nil {
		return domain.Transfer{}, err
	}
	if existing != nil {
		in = *existing
	}
	got, err := s.Process(ctx, in.ID)
	if err != nil {
		return domain.Transfer{}, err
	}
	if got.Status != domain.StatusCompleted {
		return domain.Transfer{}, fmt.Errorf("return credit %s is %s", got.ID, got.Status)
	}
	return got, nil
}

// Retry policy of the recovery scan: a contestation that fails is tried again
// after retryBase, then twice as long each time, at most retryCeiling. A step
// the transaction-service calls impossible (INVALID_STATE) is not a passing
// outage: after stuckAfter such answers it is parked for a person.
const (
	retryBase    = 10 * time.Second
	retryCeiling = 15 * time.Minute
	stuckAfter   = 3
)

// recoverContestations finishes what a crash or an outage interrupted and
// releases blocks whose analysis deadline has passed.
func (s *Service) recoverContestations(ctx context.Context, staleAfter time.Duration) int {
	ids, err := s.store.UnfinishedContestations(ctx, s.now().Add(-staleAfter), s.now(), retryBase, retryCeiling, 100)
	if err != nil {
		s.log.ErrorContext(ctx, "contestation recovery scan", "error", err)
		return 0
	}
	for _, id := range ids {
		// Do not queue behind a decision in flight: it is already doing this work.
		release, err := s.lockContestation(ctx, id, 0)
		if err != nil {
			if !errors.Is(err, domain.ErrBusy) {
				s.log.WarnContext(ctx, "contestation recovery lock", "contestation_id", id, "error", err)
			}
			continue
		}
		_, err = s.processLocked(ctx, id)
		release()
		if err == nil || errors.Is(err, domain.ErrBusy) {
			continue
		}
		s.log.WarnContext(ctx, "contestation recovery attempt failed", "contestation_id", id, "error", err)
		attempts, aerr := s.store.RecordContestationAttempt(ctx, id, s.now())
		if aerr != nil {
			s.log.ErrorContext(ctx, "record contestation attempt", "contestation_id", id, "error", aerr)
			continue
		}
		if rej, ok := domain.AsRejected(err); ok && rej.Reason == "INVALID_STATE" && attempts >= stuckAfter {
			// Complete or release refused for good: the hold is not in a state
			// this decision can use. Retrying cannot fix it, and pretending it
			// worked would report money that did not move.
			if perr := s.store.ParkContestation(ctx, id, s.now(), rej.Reason+": "+rej.Msg); perr != nil {
				s.log.ErrorContext(ctx, "park contestation", "contestation_id", id, "error", perr)
				continue
			}
			s.log.ErrorContext(ctx, "contestation needs manual review", "contestation_id", id, "reason", rej.Msg)
			telemetry.BusinessEvents.WithLabelValues("pix.contestation.manual_review", rej.Reason).Inc()
		}
	}
	return len(ids)
}

func mustBRL(minor int64) money.Money {
	m, err := money.New(minor, money.BRL)
	if err != nil {
		panic(err) // unreachable: BRL is always valid
	}
	return m
}

func contestationPayload(c domain.Contestation) map[string]any {
	receiver := ""
	if c.ReceiverAccountID != uuid.Nil {
		receiver = c.ReceiverAccountID.String()
	}
	return map[string]any{
		"contestation_id": c.ID.String(), "transfer_id": c.TransferID.String(), "end_to_end_id": c.EndToEndID,
		"status": string(c.Status), "reason": string(c.Reason),
		"payer_account_id": c.PayerAccountID.String(), "receiver_account_id": receiver,
		"amount_minor": c.Amount, "blocked_minor": c.BlockedAmount, "unrecoverable_minor": c.UnrecoverableAmount,
		"returned_minor": c.ReturnedAmount, "currency": string(money.BRL),
		"decision": string(c.Decision), "decision_reason": c.DecisionReason,
		"analyst_id": c.DecidedBy, "approved_by": c.ApprovedBy,
		"analysis_deadline_at": deadlineText(c.AnalysisDeadlineAt),
	}
}

func deadlineText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
