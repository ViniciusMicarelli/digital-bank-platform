package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/ports"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/migrations"
)

func holderStore(t *testing.T) (*pgstore.Store, *pgxpool.Pool) {
	t.Helper()
	// pgtest fails (never skips) when PGTEST_REQUIRED=1, as in `make test`.
	pool := pgtest.NewDB(t, migrations.FS, ".")
	s, err := pgstore.NewStore(pool, bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s, pool
}

func open(t *testing.T, s *pgstore.Store, key, holder, document string) domain.Account {
	t.Helper()
	a, err := domain.NewAccount(key, "cust-"+key, holder, document, "")
	if err != nil {
		t.Fatal(err)
	}
	var stored domain.Account
	err = s.InTx(context.Background(), func(tx ports.Tx) error {
		var err error
		stored, _, err = tx.InsertAccount(context.Background(), a, domain.DefaultLimits)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

// insertLegacy writes a row the way the preceding binary does: no holder ciphertext.
func insertLegacy(t *testing.T, s *pgstore.Store, pool *pgxpool.Pool, key, holder string) uuid.UUID {
	t.Helper()
	a := open(t, s, key, holder, cpf)
	if _, err := pool.Exec(context.Background(), `UPDATE accounts SET holder_name_enc = NULL WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	return a.ID
}

func holderRow(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) (plain string, enc []byte) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT holder_name, holder_name_enc FROM accounts WHERE id = $1`, id).Scan(&plain, &enc); err != nil {
		t.Fatal(err)
	}
	return plain, enc
}

func TestHolderRoundTrip(t *testing.T) {
	s, pool := holderStore(t)
	ctx := context.Background()
	a := open(t, s, "k1", "Ana Souza", cpf)
	plain, enc := holderRow(t, pool, a.ID)
	if len(enc) == 0 || bytes.Contains(enc, []byte("Ana Souza")) {
		t.Fatal("holder ciphertext missing or contains the plaintext")
	}
	if plain != "Ana Souza" {
		t.Fatal("expand phase must keep the plaintext column")
	}
	got, err := s.Account(ctx, a.ID)
	if err != nil || got.HolderName != "Ana Souza" || got.Document != cpf {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	list, err := s.AccountsByCustomer(ctx, a.CustomerID)
	if err != nil || len(list) != 1 || list[0].HolderName != "Ana Souza" || list[0].Document != cpf {
		t.Fatalf("list: %+v %v", list, err)
	}
	// The row is a stored replay of the same idempotency key: still decrypts.
	again := open(t, s, "k1", "Ana Souza", cpf)
	if again.ID != a.ID || again.HolderName != "Ana Souza" {
		t.Fatalf("replay: %+v", again)
	}

	// The ciphertext is bound to the account and to the field.
	b := open(t, s, "k2", "Bruno Lima", cpf)
	if _, err := pool.Exec(ctx, `UPDATE accounts SET holder_name_enc = $2 WHERE id = $1`, b.ID, enc); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Account(ctx, b.ID); err == nil {
		t.Fatal("holder ciphertext copied to another account was accepted")
	}
	// The document ciphertext does not open as a holder either.
	if _, err := pool.Exec(ctx, `UPDATE accounts SET holder_name_enc = document_enc WHERE id = $1`, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Account(ctx, b.ID); err == nil {
		t.Fatal("document ciphertext accepted as holder")
	}
	// A corrupt ciphertext fails closed, never falling back to the plaintext.
	if _, err := pool.Exec(ctx, `UPDATE accounts SET holder_name_enc = '\x0102' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Account(ctx, a.ID); err == nil || got.HolderName != "" {
		t.Fatalf("corrupt ciphertext fell back: %+v %v", got, err)
	}
}

func TestHolderBackfillMixedAndRepeated(t *testing.T) {
	s, pool := holderStore(t)
	ctx := context.Background()
	legacy := insertLegacy(t, s, pool, "legacy", "Lena Legacy")
	current := open(t, s, "current", "Caio Current", cpf)

	// Dual read before the backfill: the legacy row resolves from plaintext.
	got, err := s.Account(ctx, legacy)
	if err != nil || got.HolderName != "Lena Legacy" || got.Document != cpf {
		t.Fatalf("legacy fallback: %+v %v", got, err)
	}
	var updatedBefore string
	_ = pool.QueryRow(ctx, `SELECT updated_at::text FROM accounts WHERE id = $1`, legacy).Scan(&updatedBefore)
	_, currentEnc := holderRow(t, pool, current.ID)

	if err := s.BackfillHolderNames(ctx); err != nil {
		t.Fatal(err)
	}
	_, legacyEnc := holderRow(t, pool, legacy)
	if len(legacyEnc) == 0 {
		t.Fatal("legacy row not converted")
	}
	if _, enc := holderRow(t, pool, current.ID); !bytes.Equal(enc, currentEnc) {
		t.Fatal("backfill rewrote an up-to-date row")
	}
	if got, err = s.Account(ctx, legacy); err != nil || got.HolderName != "Lena Legacy" {
		t.Fatalf("after backfill: %+v %v", got, err)
	}
	var updatedAfter string
	_ = pool.QueryRow(ctx, `SELECT updated_at::text FROM accounts WHERE id = $1`, legacy).Scan(&updatedAfter)
	if updatedAfter != updatedBefore {
		t.Fatal("backfill changed updated_at")
	}
	for range 2 {
		if err := s.BackfillHolderNames(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, enc := holderRow(t, pool, legacy); !bytes.Equal(enc, legacyEnc) {
		t.Fatal("repeated backfill changed the ciphertext")
	}
	// A row inserted by a still-running old replica is picked up by a rerun.
	late := insertLegacy(t, s, pool, "late", "Lia Late")
	if err := s.BackfillHolderNames(ctx); err != nil {
		t.Fatal(err)
	}
	if _, enc := holderRow(t, pool, late); len(enc) == 0 {
		t.Fatal("late legacy row not converted")
	}
}

// Uniqueness: the document is deliberately not unique (a customer may hold
// several accounts); what stays unique is the idempotency key, which the
// encrypted columns must not disturb. There is no key rotation in this service.
func TestHolderUniquenessUnchanged(t *testing.T) {
	s, pool := holderStore(t)
	ctx := context.Background()
	a := open(t, s, "same", "Ana Souza", cpf)
	b := open(t, s, "other", "Ana Souza", cpf)
	again := open(t, s, "same", "Ana Souza", cpf)
	if again.ID != a.ID || a.ID == b.ID || again.Number != a.Number {
		t.Fatalf("idempotency or numbering broken: %v %v %v", a.ID, b.ID, again.ID)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM accounts`).Scan(&n)
	if n != 2 {
		t.Fatalf("accounts = %d, want 2", n)
	}
}

func TestHolderFailuresLeaveNoPartialWrite(t *testing.T) {
	s, pool := holderStore(t)
	ctx := context.Background()

	// An insert that fails after the account row (invalid limits) leaves nothing.
	a, _ := domain.NewAccount("bad", "cust", "Ana Souza", cpf, "")
	err := s.InTx(ctx, func(tx ports.Tx) error {
		_, _, err := tx.InsertAccount(ctx, a, domain.Limits{})
		return err
	})
	if err == nil {
		t.Fatal("insert with invalid limits succeeded")
	}
	// No raw pgx error (whose Detail holds the failing row) leaves the store.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) || strings.Contains(err.Error(), "Failing row") {
		t.Fatalf("raw database error escaped the store: %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM accounts`).Scan(&n)
	if n != 0 {
		t.Fatal("failed insert left an account behind")
	}

	// A backfill that fails on one row rolls that row back whole and reports it.
	ok := insertLegacy(t, s, pool, "ok", "Aaa Good")
	poison := insertLegacy(t, s, pool, "poison", "Poison Row")
	if _, err := pool.Exec(ctx, `ALTER TABLE accounts ADD CONSTRAINT no_poison CHECK (holder_name <> 'Poison Row' OR holder_name_enc IS NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := s.BackfillHolderNames(ctx); err == nil {
		t.Fatal("backfill ignored a failing row")
	} else if errors.As(err, &pgErr) || strings.Contains(err.Error(), "Poison Row") {
		t.Fatalf("backfill error leaks the row: %v", err)
	}
	if plain, enc := holderRow(t, pool, poison); enc != nil || plain != "Poison Row" {
		t.Fatal("failed backfill left a partial conversion")
	}
	// Rows committed before the failure stay valid and readable; a rerun after
	// the cause is fixed completes the rest.
	if _, err := pool.Exec(ctx, `ALTER TABLE accounts DROP CONSTRAINT no_poison`); err != nil {
		t.Fatal(err)
	}
	if err := s.BackfillHolderNames(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{ok, poison} {
		got, err := s.Account(ctx, id)
		if err != nil || got.HolderName == "" {
			t.Fatalf("read after recovery: %+v %v", got, err)
		}
	}
}
