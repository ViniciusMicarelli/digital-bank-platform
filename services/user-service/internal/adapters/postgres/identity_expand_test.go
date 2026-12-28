package postgres

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/secretbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestIdentityExpandRollingWriterAndRotation(t *testing.T) {
	s, pool := keyStore(t)
	ctx := context.Background()
	p := piiFixture(uuid.NewString())
	if err := s.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	before := stateOf(t, pool, p.CustomerID)
	// Simulate the preceding binary's UPDATE: no identity_enc in its column list.
	p.FullName = "Changed Synthetic Customer"
	p.BirthDate = time.Date(1991, 3, 4, 0, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `UPDATE profiles SET full_name=$2,birth_date=$3 WHERE customer_id=$1`, p.CustomerID, p.FullName, p.BirthDate); err != nil {
		t.Fatal(err)
	}
	if stateOf(t, pool, p.CustomerID).identity != nil {
		t.Fatal("old writer left stale ciphertext")
	}
	got, err := s.Profile(ctx, p.CustomerID)
	if err != nil {
		t.Fatal(err)
	}
	assertPII(t, got, p)
	if err := s.BackfillCustomerEncryption(ctx); err != nil {
		t.Fatal(err)
	}
	migrated := stateOf(t, pool, p.CustomerID)
	if len(migrated.identity) == 0 || !bytes.Equal(migrated.wrapped, before.wrapped) || !bytes.Equal(migrated.cpf, before.cpf) || !migrated.updated.Equal(before.updated) {
		t.Fatal("identity-only backfill changed unrelated state")
	}
	// The old binary's key rotation updates its three known ciphertexts and key.
	// It must invalidate the identity encrypted under the discarded key version.
	err = pg.InTx(ctx, pool, func(tx pgx.Tx) error {
		wrapped, key, err := s.envelope.Generate(p.CustomerID, 2)
		if err != nil {
			return err
		}
		cpf, phone, address, err := encryptedFields(key, p)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE profiles SET cpf_enc=$2,phone_enc=$3,address_enc=$4 WHERE customer_id=$1`, p.CustomerID, cpf, phone, address); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE customer_data_keys SET version=2,wrapped_dek=$2 WHERE customer_id=$1`, p.CustomerID, wrapped)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if stateOf(t, pool, p.CustomerID).identity != nil {
		t.Fatal("old rotation retained old-key identity")
	}
	got, err = s.Profile(ctx, p.CustomerID)
	if err != nil {
		t.Fatal(err)
	}
	assertPII(t, got, p)
	if err := s.BackfillCustomerEncryption(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RotateCustomerKey(ctx, p.CustomerID); err != nil {
		t.Fatal(err)
	}
	got, err = s.Profile(ctx, p.CustomerID)
	if err != nil {
		t.Fatal(err)
	}
	assertPII(t, got, p)
	// Preceding readers still see identity in the unchanged legacy columns.
	var name string
	var birth time.Time
	if err := pool.QueryRow(ctx, `SELECT full_name,birth_date FROM profiles WHERE customer_id=$1`, p.CustomerID).Scan(&name, &birth); err != nil {
		t.Fatal(err)
	}
	if name != p.FullName || !birth.Equal(p.BirthDate) {
		t.Fatal("legacy reader lost identity")
	}
}

func TestIdentityExpandBackfillBatchesAndRetry(t *testing.T) {
	s, pool := keyStore(t)
	ctx := context.Background()
	// More than two batches, including both the DB-52 legacy state and its
	// already encrypted rows awaiting only the new identity field.
	for i := range 205 {
		p := piiFixture(uuid.NewString())
		if i%2 == 0 {
			insertLegacy(t, s, p)
		} else {
			if err := s.Save(ctx, p); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE profiles SET identity_enc=NULL WHERE customer_id=$1`, p.CustomerID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.BackfillCustomerEncryption(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT customer_id FROM profiles ORDER BY customer_id`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	before := make([]piiState, len(ids))
	for i, id := range ids {
		got, err := s.Profile(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		assertPII(t, got, piiFixture(id))
		before[i] = stateOf(t, pool, id)
		if len(before[i].identity) == 0 {
			t.Fatal("batch skipped identity")
		}
	}
	if err := s.BackfillCustomerEncryption(ctx); err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		if !reflect.DeepEqual(before[i], stateOf(t, pool, id)) {
			t.Fatal("retry rewrote completed customer")
		}
	}
}

func TestIdentityExpandCorruptionNeverFallsBack(t *testing.T) {
	s, pool := keyStore(t)
	ctx := context.Background()
	a, b := piiFixture(uuid.NewString()), piiFixture(uuid.NewString())
	if err := s.Save(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, b); err != nil {
		t.Fatal(err)
	}
	own, other := stateOf(t, pool, a.CustomerID), stateOf(t, pool, b.CustomerID)
	for _, enc := range [][]byte{other.identity, own.address, []byte("broken")} {
		if _, err := pool.Exec(ctx, `UPDATE profiles SET identity_enc=$2 WHERE customer_id=$1`, a.CustomerID, enc); err != nil {
			t.Fatal(err)
		}
		got, err := s.Profile(ctx, a.CustomerID)
		if !errors.Is(err, secretbox.ErrDecrypt) || got != (domain.Profile{}) {
			t.Fatal("corrupt identity fell back to plaintext")
		}
		if err := s.RotateCustomerKey(ctx, a.CustomerID); !errors.Is(err, secretbox.ErrDecrypt) {
			t.Fatal("rotation accepted corrupt identity")
		}
	}
}
