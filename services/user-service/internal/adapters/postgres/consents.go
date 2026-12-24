package postgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/ports"
)

const (
	eventSource = "user-service"
	eventTopic  = "bank.user.events"
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ConsentStore keeps the consents, their audit chain and idempotency keys.
type ConsentStore struct{ pool *pgxpool.Pool }

func NewConsentStore(pool *pgxpool.Pool) *ConsentStore { return &ConsentStore{pool: pool} }

var _ ports.ConsentStore = (*ConsentStore)(nil)

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const consentSelect = `SELECT c.id::text, c.customer_id, c.app_id, a.name, a.description, a.scopes, c.account_id, c.scopes,
	c.status, c.created_at, c.expires_at, c.revoked_at,
	c.last_access_at, c.access_count
	FROM consents c JOIN consent_apps a ON a.id = c.app_id`

func scanConsent(row pgx.Row) (domain.Consent, error) {
	var c domain.Consent
	err := row.Scan(&c.ID, &c.CustomerID, &c.App.ID, &c.App.Name, &c.App.Description, &c.App.Scopes, &c.AccountID, &c.Scopes,
		&c.Status, &c.CreatedAt, &c.ExpiresAt, &c.RevokedAt, &c.LastAccessAt, &c.AccessCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, fmt.Errorf("%w: consent", domain.ErrNotFound)
	}
	return c, err
}

func (s *ConsentStore) Apps(ctx context.Context) ([]domain.App, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, description, scopes FROM consent_apps WHERE active ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (a domain.App, err error) {
		err = r.Scan(&a.ID, &a.Name, &a.Description, &a.Scopes)
		return
	})
}

func lockCustomer(ctx context.Context, tx pgx.Tx, customer string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('consent:' || $1, 0))`, customer)
	return err
}

// replay returns the consent a key already produced, ErrIdempotencyConflict if
// the key belongs to another request, or ok=false if the key is new.
func replay(ctx context.Context, tx pgx.Tx, customer, key, fingerprint string) (domain.Consent, bool, error) {
	var fp, id string
	err := tx.QueryRow(ctx, `SELECT fingerprint, consent_id::text FROM consent_requests WHERE customer_id = $1 AND idempotency_key = $2`,
		customer, key).Scan(&fp, &id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Consent{}, false, nil
	}
	if err != nil {
		return domain.Consent{}, false, err
	}
	if fp != fingerprint {
		return domain.Consent{}, false, domain.ErrIdempotencyConflict
	}
	c, err := scanConsent(tx.QueryRow(ctx, consentSelect+` WHERE c.id = $1`, id))
	return c, true, err
}

// appendEvent adds an event to the consent's chain. The caller holds the
// consent row (FOR UPDATE, or it just inserted it), so the chain is never forked.
func appendEvent(ctx context.Context, tx pgx.Tx, consentID, action, scope string, at time.Time) error {
	var prev *domain.ConsentEvent
	var p domain.ConsentEvent
	err := tx.QueryRow(ctx, `SELECT seq, hash FROM consent_events WHERE consent_id = $1 ORDER BY seq DESC LIMIT 1`, consentID).Scan(&p.Seq, &p.Hash)
	switch {
	case err == nil:
		prev = &p
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	e := domain.ConsentEvent{ConsentID: consentID, Action: action, Scope: scope}
	e.Chain(prev, at)
	_, err = tx.Exec(ctx, `INSERT INTO consent_events (consent_id, seq, action, scope, at, prev_hash, hash) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		consentID, e.Seq, e.Action, e.Scope, e.At, e.PrevHash, e.Hash)
	return err
}

func emit(ctx context.Context, tx pgx.Tx, kind, customer string, payload map[string]any) error {
	ev, err := outbox.NewEvent(ctx, eventSource, "user.consent."+kind, payload)
	if err != nil {
		return err
	}
	return outbox.Insert(ctx, tx, outbox.Message{Topic: eventTopic, Key: customer, Event: ev})
}

func (s *ConsentStore) Create(ctx context.Context, customer, key string, req domain.NewConsentRequest, tokenOf func(id string) string, now time.Time) (domain.Consent, bool, error) {
	var out domain.Consent
	var replayed bool
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		replayed = false
		if err := lockCustomer(ctx, tx, customer); err != nil {
			return err
		}
		c, ok, err := replay(ctx, tx, customer, key, req.Fingerprint())
		if err != nil {
			return err
		}
		if ok {
			out, replayed = c, true
			return nil
		}
		var app domain.App
		err = tx.QueryRow(ctx, `SELECT id, name, description, scopes FROM consent_apps WHERE id = $1 AND active`, req.AppID).
			Scan(&app.ID, &app.Name, &app.Description, &app.Scopes)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Refuse("APP_NOT_FOUND", "unknown app")
		}
		if err != nil {
			return err
		}
		if err := req.Check(app); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM consents WHERE customer_id = $1 AND status = 'ACTIVE' AND expires_at > $2`,
			customer, now).Scan(&active); err != nil {
			return err
		}
		if active >= domain.MaxActiveConsents {
			return domain.Refuse("TOO_MANY_CONSENTS", fmt.Sprintf("at most %d active consents; revoke one first", domain.MaxActiveConsents))
		}
		var id string
		if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
			return err
		}
		created := now.UTC().Truncate(time.Microsecond)
		expires := created.AddDate(0, 0, req.ExpiresInDays)
		if _, err := tx.Exec(ctx, `INSERT INTO consents (id, customer_id, app_id, account_id, scopes, token_hash, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			id, customer, req.AppID, req.AccountID, req.Scopes, domain.TokenHash(tokenOf(id)), created, expires); err != nil {
			return err
		}
		if err := appendEvent(ctx, tx, id, domain.ActionGranted, "", created); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO consent_requests (customer_id, idempotency_key, fingerprint, consent_id, created_at) VALUES ($1, $2, $3, $4, $5)`,
			customer, key, req.Fingerprint(), id, created); err != nil {
			return err
		}
		out, err = scanConsent(tx.QueryRow(ctx, consentSelect+` WHERE c.id = $1`, id))
		if err != nil {
			return err
		}
		return emit(ctx, tx, "granted", customer, map[string]any{"customer_id": customer, "consent_id": id,
			"app_name": app.Name, "scopes": req.Scopes, "expires_at": expires})
	})
	return out, replayed, err
}

func (s *ConsentStore) List(ctx context.Context, customer, status string, now time.Time) ([]domain.Consent, error) {
	where := ` AND $2::timestamptz IS NOT NULL`
	switch status {
	case domain.ConsentActive:
		where = ` AND c.status = 'ACTIVE' AND c.expires_at > $2`
	case domain.ConsentExpired:
		where = ` AND (c.status = 'EXPIRED' OR (c.status = 'ACTIVE' AND c.expires_at <= $2))`
	case domain.ConsentRevoked:
		where = ` AND c.status = 'REVOKED' AND $2::timestamptz IS NOT NULL`
	}
	rows, err := s.pool.Query(ctx, consentSelect+` WHERE c.customer_id = $1`+where+` ORDER BY c.created_at DESC, c.id LIMIT 100`, customer, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Consent
	for rows.Next() {
		c, err := scanConsent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *ConsentStore) Get(ctx context.Context, customer, id string) (domain.Consent, error) {
	if !uuidRE.MatchString(id) {
		return domain.Consent{}, fmt.Errorf("%w: consent", domain.ErrNotFound)
	}
	return scanConsent(s.pool.QueryRow(ctx, consentSelect+` WHERE c.id = $1 AND c.customer_id = $2`, id, customer))
}

func (s *ConsentStore) Events(ctx context.Context, customer, id string) ([]domain.ConsentEvent, error) {
	if _, err := s.Get(ctx, customer, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT consent_id::text, seq, action, scope, at, prev_hash, hash FROM consent_events
		WHERE consent_id = $1 ORDER BY seq DESC LIMIT 50`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanEvent)
}

// Chain returns every event of a consent, oldest first (verification).
func (s *ConsentStore) Chain(ctx context.Context, id string) ([]domain.ConsentEvent, error) {
	rows, err := s.pool.Query(ctx, `SELECT consent_id::text, seq, action, scope, at, prev_hash, hash FROM consent_events
		WHERE consent_id = $1 ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanEvent)
}

func scanEvent(r pgx.CollectableRow) (e domain.ConsentEvent, err error) {
	err = r.Scan(&e.ConsentID, &e.Seq, &e.Action, &e.Scope, &e.At, &e.PrevHash, &e.Hash)
	return
}

// expire marks an ACTIVE consent past its term EXPIRED (row already locked).
func expire(ctx context.Context, tx pgx.Tx, id, customer, app string, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE consents SET status = 'EXPIRED' WHERE id = $1`, id); err != nil {
		return err
	}
	if err := appendEvent(ctx, tx, id, domain.ActionExpired, "", now); err != nil {
		return err
	}
	return emit(ctx, tx, "expired", customer, map[string]any{"customer_id": customer, "consent_id": id, "app_name": app})
}

func (s *ConsentStore) Revoke(ctx context.Context, customer, id, key string, now time.Time) (domain.Consent, error) {
	if !uuidRE.MatchString(id) {
		return domain.Consent{}, fmt.Errorf("%w: consent", domain.ErrNotFound)
	}
	var out domain.Consent
	var refusal error
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		refusal = nil
		if err := lockCustomer(ctx, tx, customer); err != nil {
			return err
		}
		fp := domain.RevokeFingerprint(id)
		c, ok, err := replay(ctx, tx, customer, key, fp)
		if err != nil || ok {
			out = c
			return err
		}
		var status, app string
		var expires time.Time
		err = tx.QueryRow(ctx, `SELECT c.status, c.expires_at, a.name FROM consents c JOIN consent_apps a ON a.id = c.app_id
			WHERE c.id = $1 AND c.customer_id = $2 FOR UPDATE OF c`, id, customer).Scan(&status, &expires, &app)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: consent", domain.ErrNotFound)
		}
		if err != nil {
			return err
		}
		if status == domain.ConsentActive && !expires.After(now) {
			if err := expire(ctx, tx, id, customer, app, now); err != nil {
				return err
			}
			status = domain.ConsentExpired
		}
		if status == domain.ConsentExpired {
			refusal = domain.Refuse("CONSENT_EXPIRED", "this consent has already expired")
			return nil // commit the expiry
		}
		if status == domain.ConsentActive {
			at := now.UTC().Truncate(time.Microsecond)
			if _, err := tx.Exec(ctx, `UPDATE consents SET status = 'REVOKED', revoked_at = $2 WHERE id = $1`, id, at); err != nil {
				return err
			}
			if err := appendEvent(ctx, tx, id, domain.ActionRevoked, "", at); err != nil {
				return err
			}
			if err := emit(ctx, tx, "revoked", customer, map[string]any{"customer_id": customer, "consent_id": id, "app_name": app}); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO consent_requests (customer_id, idempotency_key, fingerprint, consent_id, created_at) VALUES ($1, $2, $3, $4, $5)`,
			customer, key, fp, id, now); err != nil {
			return err
		}
		out, err = scanConsent(tx.QueryRow(ctx, consentSelect+` WHERE c.id = $1`, id))
		return err
	})
	if err == nil && refusal != nil {
		return domain.Consent{}, refusal
	}
	return out, err
}

// Authorize decides whether the token may read scope. It locks the consent
// row, so it is serialised with Revoke: a read that starts after a revoke
// commits sees REVOKED, and an allowed read is recorded (ACCESS) before the
// revoke's own event, never after.
func (s *ConsentStore) Authorize(ctx context.Context, token, scope string, now time.Time) (domain.Consent, error) {
	if !domain.WellFormedToken(token) {
		return domain.Consent{}, domain.Refuse("INVALID_CONSENT_TOKEN", "unknown consent token")
	}
	var out domain.Consent
	var refusal error
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		refusal = nil
		var id, customer, account, status, app string
		var scopes []string
		var expires time.Time
		err := tx.QueryRow(ctx, `SELECT c.id::text, c.customer_id, c.account_id, c.scopes, c.status, c.expires_at, a.name
			FROM consents c JOIN consent_apps a ON a.id = c.app_id WHERE c.token_hash = $1 FOR UPDATE OF c`, domain.TokenHash(token)).
			Scan(&id, &customer, &account, &scopes, &status, &expires, &app)
		if errors.Is(err, pgx.ErrNoRows) {
			refusal = domain.Refuse("INVALID_CONSENT_TOKEN", "unknown consent token")
			return nil
		}
		if err != nil {
			return err
		}
		if status == domain.ConsentActive && !expires.After(now) {
			if err := expire(ctx, tx, id, customer, app, now); err != nil {
				return err
			}
			status = domain.ConsentExpired
		}
		switch status {
		case domain.ConsentRevoked:
			refusal = domain.Refuse("CONSENT_REVOKED", "this consent was revoked")
			return nil
		case domain.ConsentExpired:
			refusal = domain.Refuse("CONSENT_EXPIRED", "this consent has expired")
			return nil
		}
		c := domain.Consent{ID: id, CustomerID: customer, AccountID: account, Scopes: scopes}
		if !c.Has(scope) {
			refusal = domain.Refuse("INSUFFICIENT_SCOPE", "this consent does not cover "+scope)
			return nil
		}
		if err := appendEvent(ctx, tx, id, domain.ActionAccess, scope, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE consents SET last_access_at = GREATEST(last_access_at, $2), access_count = access_count + 1 WHERE id = $1`, id, now); err != nil {
			return err
		}
		out = c
		return nil
	})
	if err == nil && refusal != nil {
		return domain.Consent{}, refusal
	}
	return out, err
}

// ExpireDue records the expiry of consents whose term ended.
func (s *ConsentStore) ExpireDue(ctx context.Context, now time.Time, limit int) (int, error) {
	n := 0
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		n = 0
		rows, err := tx.Query(ctx, `SELECT c.id::text, c.customer_id, a.name FROM consents c JOIN consent_apps a ON a.id = c.app_id
			WHERE c.status = 'ACTIVE' AND c.expires_at <= $1 ORDER BY c.expires_at LIMIT $2 FOR UPDATE OF c SKIP LOCKED`, now, limit)
		if err != nil {
			return err
		}
		type due struct{ id, customer, app string }
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (d due, err error) {
			err = r.Scan(&d.id, &d.customer, &d.app)
			return
		})
		if err != nil {
			return err
		}
		for _, d := range list {
			if err := expire(ctx, tx, d.id, d.customer, d.app, now); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// NotifyAccesses emits one aggregated event per consent that was read since
// the last summary, then moves the consent's marker, in the same transaction.
func (s *ConsentStore) NotifyAccesses(ctx context.Context, limit int) (int, error) {
	n := 0
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		n = 0
		rows, err := tx.Query(ctx, `SELECT c.id::text FROM consents c WHERE EXISTS (
			SELECT 1 FROM consent_events e WHERE e.consent_id = c.id AND e.action = 'ACCESS' AND e.seq > c.notified_seq)
			ORDER BY c.id LIMIT $1 FOR UPDATE OF c SKIP LOCKED`, limit)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range ids {
			var customer, app string
			var count, last int64
			var read []string
			err := tx.QueryRow(ctx, `SELECT c.customer_id, a.name, count(*), max(e.seq), array_agg(DISTINCT e.scope ORDER BY e.scope)
				FROM consents c JOIN consent_apps a ON a.id = c.app_id
				JOIN consent_events e ON e.consent_id = c.id AND e.action = 'ACCESS' AND e.seq > c.notified_seq
				WHERE c.id = $1 GROUP BY c.customer_id, a.name`, id).Scan(&customer, &app, &count, &last, &read)
			if err != nil {
				return err
			}
			if err := emit(ctx, tx, "access_summary", customer, map[string]any{"customer_id": customer, "consent_id": id,
				"app_name": app, "scopes": read, "count": count}); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE consents SET notified_seq = $2 WHERE id = $1`, id, last); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}
