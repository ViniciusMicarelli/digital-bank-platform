package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/ports"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PasskeyStore struct{ pool *pgxpool.Pool }

func NewPasskeyStore(pool *pgxpool.Pool) *PasskeyStore { return &PasskeyStore{pool: pool} }

var _ ports.PasskeyStore = (*PasskeyStore)(nil)

func (s *PasskeyStore) PutChallenge(ctx context.Context, ch ports.PasskeyChallenge) error {
	b, err := json.Marshal(ch.Session)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO staff_passkey_challenges(id,analyst_id,kind,session,expires_at) VALUES($1,$2,$3,$4,$5)`, ch.ID, ch.Analyst, ch.Kind, b, ch.ExpiresAt)
	return err
}
func (s *PasskeyStore) TakeChallenge(ctx context.Context, id string) (ports.PasskeyChallenge, error) {
	var ch ports.PasskeyChallenge
	var b []byte
	err := s.pool.QueryRow(ctx, `DELETE FROM staff_passkey_challenges WHERE id=$1 RETURNING id,analyst_id,kind,session,expires_at`, id).Scan(&ch.ID, &ch.Analyst, &ch.Kind, &b, &ch.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ch, ports.ErrPasskey
	}
	if err != nil {
		return ch, err
	}
	err = json.Unmarshal(b, &ch.Session)
	return ch, err
}
func (s *PasskeyStore) Passkeys(ctx context.Context, actor string) ([]ports.Passkey, error) {
	rows, err := s.pool.Query(ctx, `SELECT credential,created_at FROM staff_passkeys WHERE analyst_id=$1 ORDER BY created_at,id`, actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.Passkey{}
	for rows.Next() {
		var b []byte
		var key ports.Passkey
		if err = rows.Scan(&b, &key.CreatedAt); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &key.Credential); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}
func passkeyAudit(ctx context.Context, tx pgx.Tx, actor, id, action string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO staff_passkey_audit(analyst_id,credential_id,action,at) VALUES($1,$2,$3,$4)`, actor, id, action, now)
	return err
}
func (s *PasskeyStore) RegisterPasskey(ctx context.Context, actor string, c webauthn.Credential, now time.Time) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	id := base64.RawURLEncoding.EncodeToString(c.ID)
	return pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize enrollments for an analyst, including concurrent first enrollments.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,51))`, actor); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM staff_passkeys WHERE analyst_id=$1`, actor).Scan(&n); err != nil {
			return err
		}
		if n >= 10 {
			return ports.ErrPasskey
		}
		tag, err := tx.Exec(ctx, `INSERT INTO staff_passkeys(id,analyst_id,credential,created_at) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, id, actor, b, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ports.ErrPasskey
		}
		return passkeyAudit(ctx, tx, actor, id, "REGISTERED", now)
	})
}
func (s *PasskeyStore) UsePasskey(ctx context.Context, actor string, old, c webauthn.Credential, now time.Time) error {
	before, err := json.Marshal(old)
	if err != nil {
		return err
	}
	after, err := json.Marshal(c)
	if err != nil {
		return err
	}
	id := base64.RawURLEncoding.EncodeToString(c.ID)
	return pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE staff_passkeys SET credential=$4 WHERE id=$1 AND analyst_id=$2 AND credential=$3::jsonb`, id, actor, before, after)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ports.ErrPasskey
		}
		return passkeyAudit(ctx, tx, actor, id, "LOGIN_VERIFIED", now)
	})
}
func (s *PasskeyStore) DeletePasskey(ctx context.Context, actor, id string, now time.Time) error {
	return pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM staff_passkeys WHERE id=$1 AND analyst_id=$2`, id, actor)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ports.ErrPasskey
		}
		return passkeyAudit(ctx, tx, actor, id, "REMOVED", now)
	})
}
