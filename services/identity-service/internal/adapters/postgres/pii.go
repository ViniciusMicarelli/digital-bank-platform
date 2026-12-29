package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/secretbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/domain"
)

// crypt holds the DB-58 expand-phase encryption of the e-mail and the name.
// These are service-wide keys derived from the service KEK, not per-customer
// keys: key ownership across services is a pending decision, so this does not
// make the data crypto-shreddable.
type crypt struct {
	box      *secretbox.Box
	indexKey []byte
}

func newCrypt(kek []byte) (crypt, error) {
	box, err := secretbox.New(secretbox.DeriveKey(kek, "identity-credential-pii-v1"))
	if err != nil {
		return crypt{}, err
	}
	return crypt{box: box, indexKey: secretbox.DeriveKey(kek, "identity-email-index-v1")}, nil
}

// The associated data binds each ciphertext to its customer and field.
func emailAAD(id uuid.UUID) []byte { return []byte("credential-email:" + id.String()) }
func nameAAD(id uuid.UUID) []byte  { return []byte("credential-name:" + id.String()) }

// canonicalEmail is the form login looks up: domain.NormalizeEmail. A legacy
// value that does not validate (it can never log in) falls back to trim and
// lower-case, so the index is still deterministic. The ciphertext keeps the
// stored e-mail as written; only the index is canonical.
func canonicalEmail(email string) string {
	if n, err := domain.NormalizeEmail(email); err == nil {
		return n
	}
	return strings.ToLower(strings.TrimSpace(email))
}

func (c crypt) sealEmail(id uuid.UUID, email string) (enc, index []byte) {
	return c.box.Seal([]byte(email), emailAAD(id)), c.emailIndex(email)
}

func (c crypt) sealName(id uuid.UUID, name string) []byte {
	return c.box.Seal([]byte(name), nameAAD(id))
}

func (c crypt) emailIndex(email string) []byte {
	return secretbox.BlindIndex(c.indexKey, canonicalEmail(email))
}

// resolve prefers the ciphertext. A row not backfilled yet (NULL) falls back to
// the legacy plaintext; a present ciphertext that cannot be decrypted fails
// closed and never falls back to plaintext.
func (c crypt) resolve(cr *domain.Credentials, emailEnc, nameEnc []byte) error {
	if emailEnc != nil {
		raw, err := c.box.Open(emailEnc, emailAAD(cr.CustomerID))
		if err != nil {
			return fmt.Errorf("decrypt credential email of %s: %w", cr.CustomerID, err)
		}
		cr.Email = string(raw)
	}
	if nameEnc != nil {
		raw, err := c.box.Open(nameEnc, nameAAD(cr.CustomerID))
		if err != nil {
			return fmt.Errorf("decrypt credential name of %s: %w", cr.CustomerID, err)
		}
		cr.FullName = string(raw)
	}
	return nil
}

// emailWhere finds a row by blind index, or by plaintext while the row has no
// index yet (legacy or written by the preceding binary). $1 is the index, $2 the e-mail.
const emailWhere = `(email_index = $1 OR (email_index IS NULL AND email = $2))`

// BackfillPII encrypts the e-mail and the name of rows that lack the encrypted
// copies. It is idempotent and safe while old and new replicas run together:
// each row is handled in its own transaction under a row lock, only missing
// copies are written, and existing ciphertexts, business columns and the
// outbox stay untouched. A row that fails is rolled back whole and stops the
// run. Rerun it after the last old binary drained to cover its final inserts.
func (s *Store) BackfillPII(ctx context.Context) error {
	var after uuid.UUID
	for {
		rows, err := s.pool.Query(ctx, `SELECT customer_id FROM credentials
			WHERE customer_id > $1 AND (email_enc IS NULL OR email_index IS NULL OR full_name_enc IS NULL)
			ORDER BY customer_id LIMIT 100`, after)
		if err != nil {
			return pg.Redact(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return pg.Redact(err)
		}
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			if err := s.backfillOne(ctx, id); err != nil {
				return err
			}
			after = id
		}
	}
}

func (s *Store) backfillOne(ctx context.Context, id uuid.UUID) error {
	return pg.Redact(pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var email, name string
		var emailEnc, emailIdx, nameEnc []byte
		err := tx.QueryRow(ctx, `SELECT email, full_name, email_enc, email_index, full_name_enc FROM credentials
			WHERE customer_id = $1 FOR UPDATE`, id).Scan(&email, &name, &emailEnc, &emailIdx, &nameEnc)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Fail closed: every ciphertext already on the row must decrypt before
		// anything is written. A corrupt one aborts the run untouched (no self-heal).
		if emailEnc != nil {
			raw, err := s.box.Open(emailEnc, emailAAD(id))
			if err != nil {
				return fmt.Errorf("backfill credential %s: existing email ciphertext: %w", id, err)
			}
			if emailIdx == nil {
				emailIdx = s.emailIndex(string(raw))
			} else if !bytes.Equal(emailIdx, s.emailIndex(string(raw))) {
				return fmt.Errorf("backfill credential %s: email index does not match its ciphertext", id)
			}
		}
		if nameEnc != nil {
			if _, err := s.box.Open(nameEnc, nameAAD(id)); err != nil {
				return fmt.Errorf("backfill credential %s: existing name ciphertext: %w", id, err)
			}
		}
		if emailEnc == nil {
			// Write both together: the index must always match the ciphertext.
			emailEnc, emailIdx = s.sealEmail(id, email)
		}
		if nameEnc == nil {
			nameEnc = s.sealName(id, name)
		}
		_, err = tx.Exec(ctx, `UPDATE credentials SET email_enc = $2, email_index = $3, full_name_enc = $4 WHERE customer_id = $1`,
			id, emailEnc, emailIdx, nameEnc)
		return err
	}))
}
