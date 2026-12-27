package postgres

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	platformpg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/ports"
)

// deviceCols deliberately has no token: only a push send needs it (ClaimPushJobs),
// so a row whose ciphertext cannot be opened does not break registration or listing.
const deviceCols = `id, user_id, platform, coalesce(session_id, ''), created_at, updated_at, revoked_at`

func (s *Store) scanDevice(r pgx.Row) (domain.PushDevice, error) {
	var (
		d        domain.PushDevice
		platform string
	)
	err := r.Scan(&d.ID, &d.CustomerID, &platform, &d.SessionID, &d.CreatedAt, &d.UpdatedAt, &d.RevokedAt)
	d.Platform = domain.Platform(platform)
	return d, err
}

func (s *Store) RegisterDevice(ctx context.Context, in domain.PushDevice) (domain.PushDevice, bool, error) {
	// Two installs registering the same new token race on the UNIQUE index:
	// the loser retries and takes the existing row.
	for range 3 {
		dev, created, err := s.registerDevice(ctx, in)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			continue
		}
		return dev, created, err
	}
	return domain.PushDevice{}, false, errors.New("register device: too much contention")
}

func (s *Store) registerDevice(ctx context.Context, in domain.PushDevice) (domain.PushDevice, bool, error) {
	var (
		dev     domain.PushDevice
		created bool
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serializes registrations of one customer so the limit holds.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "push-devices:"+in.CustomerID); err != nil {
			return err
		}
		// Looked up by the blind index; a row not converted yet still has its clear token.
		existing, err := s.scanDevice(tx.QueryRow(ctx, `SELECT `+deviceCols+` FROM push_devices
			WHERE token_idx = $1 OR token = $2 ORDER BY token_idx NULLS LAST LIMIT 1 FOR UPDATE`, s.crypt.lookup(in.Token), in.Token))
		found := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if found && existing.CustomerID == in.CustomerID && existing.RevokedAt == nil {
			// Same customer, same token: the same device.
			// The token is sealed again: a row whose ciphertext was damaged repairs itself.
			enc, idx, ver := s.crypt.seal(existing.ID, in.Token)
			dev, err = s.scanDevice(tx.QueryRow(ctx, `UPDATE push_devices SET platform = $2, session_id = nullif($3, ''), updated_at = now(),
				token_enc = $4, token_idx = $5, key_version = $6, token = NULL
				WHERE id = $1 RETURNING `+deviceCols, existing.ID, string(in.Platform), in.SessionID, enc, idx, ver))
			return err
		}
		if found && existing.CustomerID != in.CustomerID && existing.RevokedAt == nil {
			// Another customer's live token: it is never taken over, and the
			// answer is the one of any token that cannot be used.
			return domain.ErrTokenNotAccepted
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM push_devices WHERE user_id = $1 AND revoked_at IS NULL`, in.CustomerID).Scan(&active); err != nil {
			return err
		}
		if active >= domain.MaxActiveDevices {
			return domain.ErrTooManyDevices
		}
		created = true
		if found {
			// A revoked token (the previous owner removed it or signed out): it
			// now belongs to this customer, and whatever was queued for the old
			// owner is dropped.
			if _, err := tx.Exec(ctx, `UPDATE push_jobs SET status = 'CANCELLED', updated_at = now() WHERE device_id = $1 AND status = 'PENDING'`, existing.ID); err != nil {
				return err
			}
			enc, idx, ver := s.crypt.seal(existing.ID, in.Token)
			dev, err = s.scanDevice(tx.QueryRow(ctx, `UPDATE push_devices SET user_id = $2, platform = $3, session_id = nullif($4, ''),
				token_enc = $5, token_idx = $6, key_version = $7, token = NULL,
				revoked_at = NULL, updated_at = now() WHERE id = $1 RETURNING `+deviceCols, existing.ID, in.CustomerID, string(in.Platform), in.SessionID, enc, idx, ver))
			return err
		}
		enc, idx, ver := s.crypt.seal(in.ID, in.Token)
		dev, err = s.scanDevice(tx.QueryRow(ctx, `INSERT INTO push_devices (id, user_id, platform, token_enc, token_idx, key_version, session_id)
			VALUES ($1, $2, $3, $4, $5, $6, nullif($7, '')) RETURNING `+deviceCols, in.ID, in.CustomerID, string(in.Platform), enc, idx, ver, in.SessionID))
		return err
	})
	dev.Token = in.Token // the caller already has it; it is not read back
	return dev, created, err
}

func (s *Store) ListDevices(ctx context.Context, customer string) ([]domain.PushDevice, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+deviceCols+` FROM push_devices WHERE user_id = $1 AND revoked_at IS NULL ORDER BY created_at, id`, customer)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.PushDevice, error) { return s.scanDevice(r) })
}

func (s *Store) RevokeDevice(ctx context.Context, customer string, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var owner string
		err := tx.QueryRow(ctx, `SELECT user_id FROM push_devices WHERE id = $1 FOR UPDATE`, id).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != customer) {
			return domain.ErrNotFound // somebody else's device looks like no device
		}
		if err != nil {
			return err
		}
		return revoke(ctx, tx, `id = $1`, id)
	})
}

func (s *Store) RevokeDeviceByID(ctx context.Context, id uuid.UUID, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE push_devices SET revoked_at = $2, updated_at = $2 WHERE id = $1 AND revoked_at IS NULL`, id, now); err != nil {
			return err
		}
		return cancelJobs(ctx, tx, id)
	})
}

func (s *Store) RevokeSessionDevices(ctx context.Context, customer, session string) (int, error) {
	if session == "" {
		return 0, nil
	}
	return s.revokeWhere(ctx, `user_id = $1 AND session_id = $2`, customer, session)
}

func (s *Store) RevokeCustomerDevices(ctx context.Context, customer string) (int, error) {
	return s.revokeWhere(ctx, `user_id = $1`, customer)
}

func (s *Store) revokeWhere(ctx context.Context, where string, args ...any) (int, error) {
	var n int
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE push_devices SET revoked_at = now(), updated_at = now()
			WHERE revoked_at IS NULL AND `+where+` RETURNING id`, args...)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		n = len(ids)
		for _, id := range ids {
			if err := cancelJobs(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

func revoke(ctx context.Context, tx pgx.Tx, where string, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE push_devices SET revoked_at = now(), updated_at = now() WHERE revoked_at IS NULL AND `+where, id); err != nil {
		return err
	}
	return cancelJobs(ctx, tx, id)
}

func cancelJobs(ctx context.Context, tx pgx.Tx, device uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE push_jobs SET status = 'CANCELLED', updated_at = now() WHERE device_id = $1 AND status = 'PENDING'`, device)
	return err
}

func (s *Store) PushPreferences(ctx context.Context, customer string) (domain.PushPreferences, error) {
	p := domain.DefaultPushPreferences
	err := s.pool.QueryRow(ctx, `SELECT transactions, true, billing FROM push_category_preferences WHERE customer_id = $1`, customer).
		Scan(&p.Transactions, &p.Security, &p.Billing)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DefaultPushPreferences, nil
	}
	return p, err
}

// UpdatePushPreferences changes only the groups that are not nil, in one
// statement, so two concurrent partial updates never overwrite each other.
// "security" is always on.
func (s *Store) UpdatePushPreferences(ctx context.Context, customer string, transactions, billing *bool) (domain.PushPreferences, error) {
	var p domain.PushPreferences
	err := s.pool.QueryRow(ctx, `INSERT INTO push_category_preferences (customer_id, transactions, security, billing)
		VALUES ($1, coalesce($2, true), true, coalesce($3, true))
		ON CONFLICT (customer_id) DO UPDATE SET
			transactions = coalesce($2, push_category_preferences.transactions),
			billing      = coalesce($3, push_category_preferences.billing),
			updated_at   = now()
		RETURNING transactions, security, billing`, customer, transactions, billing).Scan(&p.Transactions, &p.Security, &p.Billing)
	return p, err
}

// ClaimPushJobs leases the due jobs and counts the attempt right away, so a
// send that crashes the process still uses one of its attempts. A job that
// already used them all (it crashed on the last one) is closed as FAILED.
func (s *Store) ClaimPushJobs(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]ports.PushJob, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE push_jobs SET status = 'FAILED', last_error = coalesce(last_error, 'worker_stopped'), updated_at = now()
		WHERE status = 'PENDING' AND attempts >= $2 AND next_attempt_at <= $1`, now, domain.MaxPushAttempts); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `WITH claimed AS (
			UPDATE push_jobs SET attempts = attempts + 1, next_attempt_at = $2, updated_at = now() WHERE id IN (
				SELECT j.id FROM push_jobs j JOIN push_devices d ON d.id = j.device_id
				WHERE j.status = 'PENDING' AND j.next_attempt_at <= $1 AND d.revoked_at IS NULL
				ORDER BY j.next_attempt_at, j.id LIMIT $3 FOR UPDATE OF j SKIP LOCKED)
			RETURNING id, attempts, notification_id, device_id)
		SELECT c.id, c.attempts,
			n.id, n.customer_id, n.account_id, n.event_id, n.category, n.title, n.body, n.important, n.channels, n.occurred_at, n.created_at, n.read_at,
			d.id, d.user_id, d.platform, d.token_enc, d.key_version, d.token, coalesce(d.session_id, ''), d.created_at, d.updated_at, d.revoked_at
		FROM claimed c JOIN notifications n ON n.id = c.notification_id JOIN push_devices d ON d.id = c.device_id
		ORDER BY c.id`, now, now.Add(lease), limit)
	if err != nil {
		return nil, err
	}
	var broken []ports.PushJob
	jobs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ports.PushJob, error) {
		var (
			j        ports.PushJob
			category string
			channels []string
			platform string
			enc      []byte
			version  *int32
			legacy   *string
		)
		n, d := &j.Notification, &j.Device
		err := r.Scan(&j.ID, &j.Attempts,
			&n.ID, &n.CustomerID, &n.AccountID, &n.EventID, &category, &n.Title, &n.Body, &n.Important, &channels, &n.OccurredAt, &n.Created, &n.ReadAt,
			&d.ID, &d.CustomerID, &platform, &enc, &version, &legacy, &d.SessionID, &d.CreatedAt, &d.UpdatedAt, &d.RevokedAt)
		if err != nil {
			return j, err
		}
		n.Category, d.Platform = domain.Category(category), domain.Platform(platform)
		if d.Token, err = s.token(d.ID, enc, version, legacy); err != nil {
			// One row that cannot be opened must not stop everybody else's pushes.
			broken = append(broken, j)
			s.logger().Error("push token cannot be decrypted, failing its job", "job_id", j.ID, "device_id", d.ID, "error", err)
			return j, nil
		}
		return j, nil
	})
	if err != nil || len(broken) == 0 {
		return jobs, err
	}
	bad := map[uuid.UUID]bool{}
	for _, j := range broken {
		bad[j.ID] = true
		if _, err := s.pool.Exec(ctx, `UPDATE push_jobs SET status = 'FAILED', last_error = $2, updated_at = now() WHERE id = $1 AND status = 'PENDING'`, j.ID, domain.PushErrProvider); err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(jobs, func(j ports.PushJob) bool { return bad[j.ID] }), nil
}

func (s *Store) FinishPushJob(ctx context.Context, id uuid.UUID, status string, attempts int, next time.Time, lastError string) error {
	_, err := s.pool.Exec(ctx, `UPDATE push_jobs SET status = $2, attempts = $3, next_attempt_at = $4, last_error = nullif($5, ''), updated_at = now()
		WHERE id = $1 AND status = 'PENDING'`, id, status, attempts, next, domain.SafePushError(lastError))
	return err
}

// PushRetention deletes finished pushes, then devices that were revoked and no
// longer have any push, once they are older than keep.
func PushRetention(keep time.Duration) []platformpg.RetentionRule {
	return []platformpg.RetentionRule{
		{Name: "push_jobs", Table: "push_jobs", Where: "status <> 'PENDING' AND updated_at < $1", Keep: keep},
		{Name: "push_devices", Table: "push_devices", Keep: keep,
			Where: "revoked_at < $1 AND NOT EXISTS (SELECT 1 FROM push_jobs j WHERE j.device_id = push_devices.id)"},
	}
}
