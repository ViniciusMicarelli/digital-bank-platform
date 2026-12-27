package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/secretbox"
)

// keyOwner binds the data keys to this use: a wrapped key copied from another
// service's table does not unwrap here.
const keyOwner = "notification-service/push-tokens"

// TokenCrypto encrypts device tokens (envelope encryption) and hashes them for
// lookup (blind index). The key-encryption key (KEK) comes from kms-service or
// the environment and is never stored; the data keys are stored wrapped by it.
type TokenCrypto struct {
	keys    map[int64]*secretbox.DataKey
	current int64
	index   []byte
}

func (*TokenCrypto) String() string { return "[redacted token crypto]" }

// NewTokenCrypto loads the wrapped data keys, creating version 1 on first use.
// Replicas starting together agree on one key: the first insert wins.
func NewTokenCrypto(ctx context.Context, pool *pgxpool.Pool, kek []byte) (*TokenCrypto, error) {
	env, err := secretbox.NewEnvelope(kek)
	if err != nil {
		return nil, err
	}
	load := func() (map[int64][]byte, error) {
		rows, err := pool.Query(ctx, `SELECT version, wrapped FROM push_data_keys ORDER BY version`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[int64][]byte{}
		for rows.Next() {
			var (
				v int64
				w []byte
			)
			if err := rows.Scan(&v, &w); err != nil {
				return nil, err
			}
			out[v] = w
		}
		return out, rows.Err()
	}
	wrapped, err := load()
	if err != nil {
		return nil, err
	}
	if len(wrapped) == 0 {
		w, _, err := env.Generate(keyOwner, 1)
		if err != nil {
			return nil, err
		}
		if _, err := pool.Exec(ctx, `INSERT INTO push_data_keys (version, wrapped) VALUES (1, $1) ON CONFLICT DO NOTHING`, w); err != nil {
			return nil, err
		}
		if wrapped, err = load(); err != nil {
			return nil, err
		}
	}
	tc := &TokenCrypto{keys: map[int64]*secretbox.DataKey{}, index: secretbox.DeriveKey(kek, "push-token-index-v1")}
	for v, w := range wrapped {
		k, err := env.Unwrap(keyOwner, v, w)
		if err != nil {
			return nil, fmt.Errorf("push data key v%d: %w", v, err)
		}
		tc.keys[v] = k
		tc.current = max(tc.current, v)
	}
	return tc, nil
}

func tokenField(device uuid.UUID) string { return "token:" + device.String() }

// seal returns what is stored for a token. The device id is authenticated, so
// a ciphertext copied to another row does not open.
func (c *TokenCrypto) seal(device uuid.UUID, token string) (enc, idx []byte, version int64) {
	return c.keys[c.current].Seal(tokenField(device), []byte(token)), c.lookup(token), c.current
}

// lookup is the blind index of a token.
func (c *TokenCrypto) lookup(token string) []byte { return secretbox.BlindIndex(c.index, token) }

func (c *TokenCrypto) open(device uuid.UUID, version int64, enc []byte) (string, error) {
	k, ok := c.keys[version]
	if !ok {
		return "", fmt.Errorf("push token of device %s: unknown key version %d", device, version)
	}
	pt, err := k.Open(tokenField(device), enc)
	if err != nil {
		return "", fmt.Errorf("push token of device %s: %w", device, err)
	}
	return string(pt), nil
}

// EncryptExistingTokens encrypts the tokens that were stored in clear before
// the encryption existed (or that an old replica wrote during a rolling
// deploy), and erases the clear text. It is safe to run on every start and from
// several replicas at once, and returns how many it converted.
//
// When the same token already has an encrypted row (an old replica registered
// it in clear next to the new one), exactly one row keeps it, so the conversion
// never aborts on the unique index: the active one over a revoked one; between
// two active rows (possibly of different customers) the one registered most
// recently, because it is the customer who holds the phone now; with the same
// owner or a tie, the encrypted one. The other row is revoked, its queued
// pushes are cancelled, and it loses its index entry.
func (s *Store) EncryptExistingTokens(ctx context.Context, batch int) (int, error) {
	total := 0
	for {
		var (
			n   int
			err error
		)
		for range 3 { // a concurrent registration of the same token can still race: re-read and decide again
			n, err = s.encryptBatch(ctx, batch)
			var pg *pgconn.PgError
			if !errors.As(err, &pg) || pg.Code != "23505" {
				break
			}
		}
		if err != nil {
			return total, err
		}
		total += n
		if n < batch {
			return total, nil
		}
	}
}

func (s *Store) encryptBatch(ctx context.Context, batch int) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, user_id, token, revoked_at IS NOT NULL, updated_at FROM push_devices WHERE token IS NOT NULL ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED`, batch)
		if err != nil {
			return err
		}
		type row struct {
			id       uuid.UUID
			customer string
			token    string
			revoked  bool
			updated  time.Time
		}
		todo, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			return x, r.Scan(&x.id, &x.customer, &x.token, &x.revoked, &x.updated)
		})
		if err != nil {
			return err
		}
		for _, x := range todo {
			enc, idx, ver := s.crypt.seal(x.id, x.token)
			var (
				otherID       uuid.UUID
				otherCustomer string
				otherRevoked  bool
				otherUpdated  time.Time
			)
			err := tx.QueryRow(ctx, `SELECT id, user_id, revoked_at IS NOT NULL, updated_at FROM push_devices WHERE token_idx = $1 AND id <> $2 FOR UPDATE`, idx, x.id).
				Scan(&otherID, &otherCustomer, &otherRevoked, &otherUpdated)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				// No conflict.
			case err != nil:
				return err
			case keepEncrypted(x.revoked, otherRevoked, x.customer == otherCustomer, x.updated, otherUpdated):
				s.logger().Warn("duplicate push token found while encrypting: retiring the clear-token row",
					"retired_device_id", x.id, "kept_device_id", otherID)
				if _, err := tx.Exec(ctx, `UPDATE push_devices SET token_enc = $2, key_version = $3, token = NULL, token_idx = NULL,
					revoked_at = coalesce(revoked_at, now()), updated_at = now() WHERE id = $1`, x.id, enc, ver); err != nil {
					return fmt.Errorf("retire duplicate push device %s: %w", x.id, err)
				}
				if err := cancelJobs(ctx, tx, x.id); err != nil {
					return err
				}
				continue
			default:
				s.logger().Warn("duplicate push token found while encrypting: retiring the encrypted row",
					"retired_device_id", otherID, "kept_device_id", x.id)
				if _, err := tx.Exec(ctx, `UPDATE push_devices SET token_idx = NULL, revoked_at = coalesce(revoked_at, now()), updated_at = now() WHERE id = $1`, otherID); err != nil {
					return err
				}
				if err := cancelJobs(ctx, tx, otherID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE push_devices SET token_enc = $2, token_idx = $3, key_version = $4, token = NULL WHERE id = $1`, x.id, enc, idx, ver); err != nil {
				return fmt.Errorf("encrypt token of device %s: %w", x.id, err)
			}
		}
		n = len(todo)
		return nil
	})
	return n, err
}

// keepEncrypted says whether the already encrypted row wins over the clear-token
// row that is being converted.
func keepEncrypted(clearRevoked, encRevoked, sameOwner bool, clearUpdated, encUpdated time.Time) bool {
	switch {
	case clearRevoked != encRevoked:
		return clearRevoked // the active one wins
	case clearRevoked || sameOwner:
		return true // both revoked, or the same customer: any, so the encrypted one
	}
	return !clearUpdated.After(encUpdated) // two live customers: the most recent registration
}

var errNoToken = errors.New("push device has no token")

// token returns the clear token of a stored device: from the ciphertext, or
// from the legacy column of a row not converted yet.
func (s *Store) token(id uuid.UUID, enc []byte, version *int32, legacy *string) (string, error) {
	if enc != nil && version != nil {
		return s.crypt.open(id, int64(*version), enc)
	}
	if legacy != nil {
		return *legacy, nil
	}
	return "", errNoToken
}

// TokenLookup is the blind index of a token (tests and tools that search by token).
func (s *Store) TokenLookup(token string) []byte { return s.crypt.lookup(token) }
