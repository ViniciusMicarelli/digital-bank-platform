package postgres_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/ports"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/migrations"
)

var kek = bytes.Repeat([]byte{7}, 32)

func newStore(t *testing.T) (*pgstore.Store, *pgxpool.Pool) {
	t.Helper()
	// pgtest fails (never skips) when PGTEST_REQUIRED=1, as in `make test`.
	pool := pgtest.NewDB(t, migrations.FS, ".")
	s, err := pgstore.NewStore(pool, kek)
	if err != nil {
		t.Fatal(err)
	}
	return s, pool
}

func event(t *testing.T) outbox.Message {
	t.Helper()
	ev, err := outbox.NewEvent(context.Background(), "identity-service", "identity.customer.registered", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	return outbox.Message{Topic: "t", Key: "k", Event: ev}
}

func newCreds(email, name string) domain.Credentials {
	return domain.Credentials{CustomerID: uuid.New(), Email: email, FullName: name, PasswordHash: "x"}
}

// insertLegacy writes a row the way the preceding binary does: plaintext only.
func insertLegacy(t *testing.T, pool *pgxpool.Pool, c domain.Credentials) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO credentials (customer_id, email, full_name, password_hash) VALUES ($1,$2,$3,'x')`,
		c.CustomerID, c.Email, c.FullName); err != nil {
		t.Fatal(err)
	}
}

type piiRow struct {
	email, name            string
	emailEnc, idx, nameEnc []byte
}

func rowOf(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) piiRow {
	t.Helper()
	var r piiRow
	if err := pool.QueryRow(context.Background(),
		`SELECT email, full_name, email_enc, email_index, full_name_enc FROM credentials WHERE customer_id=$1`, id).
		Scan(&r.email, &r.name, &r.emailEnc, &r.idx, &r.nameEnc); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPIIRoundTrip(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	c := newCreds("ana@example.com", "Ana Souza")
	if err := s.InsertCredentials(ctx, c, event(t)); err != nil {
		t.Fatal(err)
	}
	r := rowOf(t, pool, c.CustomerID)
	if len(r.emailEnc) == 0 || len(r.idx) == 0 || len(r.nameEnc) == 0 {
		t.Fatal("encrypted copies were not written")
	}
	if bytes.Contains(r.emailEnc, []byte(c.Email)) || bytes.Contains(r.nameEnc, []byte(c.FullName)) {
		t.Fatal("plaintext inside ciphertext")
	}
	// Expand phase: plaintext is retained for the preceding binary.
	if r.email != c.Email || r.name != c.FullName {
		t.Fatal("expand phase must keep the plaintext columns")
	}
	for name, get := range map[string]func() (domain.Credentials, error){
		"by id":    func() (domain.Credentials, error) { return s.Credentials(ctx, c.CustomerID) },
		"by email": func() (domain.Credentials, error) { return s.CredentialsByEmail(ctx, c.Email) },
	} {
		got, err := get()
		if err != nil || got.Email != c.Email || got.FullName != c.FullName || got.CustomerID != c.CustomerID {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
	}
	if err := s.InTx(ctx, func(tx ports.Tx) error {
		got, err := tx.CredentialsByEmailForUpdate(ctx, c.Email)
		if err != nil || got.FullName != c.FullName {
			t.Fatalf("for update: %+v %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CredentialsByEmail(ctx, "nobody@example.com"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown email: %v", err)
	}

	// The ciphertext is bound to customer and field: it must not open elsewhere.
	other := newCreds("bruno@example.com", "Bruno Lima")
	if err := s.InsertCredentials(ctx, other, event(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE credentials SET email_enc=$2 WHERE customer_id=$1`, other.CustomerID, r.emailEnc); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Credentials(ctx, other.CustomerID); err == nil {
		t.Fatal("ciphertext copied to another customer was accepted")
	}
	// A corrupt ciphertext fails closed and never falls back to the plaintext.
	if _, err := pool.Exec(ctx, `UPDATE credentials SET email_enc='\x0102', full_name_enc=NULL WHERE customer_id=$1`, c.CustomerID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Credentials(ctx, c.CustomerID); err == nil || got.Email != "" {
		t.Fatalf("corrupt ciphertext fell back or returned data: %+v %v", got, err)
	}
}

func TestPIIBackfillMixedAndRepeated(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()

	legacy := newCreds("legacy@example.com", "Lena Legacy")
	insertLegacy(t, pool, legacy)
	current := newCreds("current@example.com", "Caio Current")
	if err := s.InsertCredentials(ctx, current, event(t)); err != nil {
		t.Fatal(err)
	}
	// Half converted: the name is encrypted, the e-mail is not.
	half := newCreds("half@example.com", "Hugo Half")
	if err := s.InsertCredentials(ctx, half, event(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE credentials SET email_enc=NULL, email_index=NULL WHERE customer_id=$1`, half.CustomerID); err != nil {
		t.Fatal(err)
	}

	// Dual read before the backfill: legacy rows still resolve from plaintext.
	got, err := s.CredentialsByEmail(ctx, legacy.Email)
	if err != nil || got.CustomerID != legacy.CustomerID || got.FullName != legacy.FullName {
		t.Fatalf("legacy fallback: %+v %v", got, err)
	}
	if got, err = s.CredentialsByEmail(ctx, half.Email); err != nil || got.FullName != half.FullName {
		t.Fatalf("half fallback: %+v %v", got, err)
	}

	untouched := rowOf(t, pool, current.CustomerID)
	halfName := rowOf(t, pool, half.CustomerID).nameEnc
	if err := s.BackfillPII(ctx); err != nil {
		t.Fatal(err)
	}
	after := map[uuid.UUID]piiRow{}
	for _, c := range []domain.Credentials{legacy, current, half} {
		r := rowOf(t, pool, c.CustomerID)
		if len(r.emailEnc) == 0 || len(r.idx) == 0 || len(r.nameEnc) == 0 {
			t.Fatalf("%s not converted", c.Email)
		}
		after[c.CustomerID] = r
		got, err := s.CredentialsByEmail(ctx, c.Email)
		if err != nil || got.CustomerID != c.CustomerID || got.Email != c.Email || got.FullName != c.FullName {
			t.Fatalf("read after backfill %s: %+v %v", c.Email, got, err)
		}
	}
	// Rows that already had a ciphertext keep exactly that ciphertext.
	if !bytes.Equal(after[current.CustomerID].emailEnc, untouched.emailEnc) || !bytes.Equal(after[current.CustomerID].nameEnc, untouched.nameEnc) {
		t.Fatal("backfill rewrote an up-to-date row")
	}
	if !bytes.Equal(after[half.CustomerID].nameEnc, halfName) {
		t.Fatal("backfill rewrote an existing name ciphertext")
	}
	// A second and third run change nothing.
	for range 2 {
		if err := s.BackfillPII(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for id, was := range after {
		now := rowOf(t, pool, id)
		if !bytes.Equal(now.emailEnc, was.emailEnc) || !bytes.Equal(now.idx, was.idx) || !bytes.Equal(now.nameEnc, was.nameEnc) {
			t.Fatal("repeated backfill changed ciphertext")
		}
		if now.email != was.email || now.name != was.name {
			t.Fatal("backfill touched plaintext")
		}
	}
	// Rows written by a still-running old replica are picked up by a rerun.
	late := newCreds("late@example.com", "Lia Late")
	insertLegacy(t, pool, late)
	if err := s.BackfillPII(ctx); err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, pool, late.CustomerID); len(r.emailEnc) == 0 || len(r.nameEnc) == 0 {
		t.Fatal("late legacy row not converted")
	}
}

func TestPIIEmailUniqueness(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	a := newCreds("same@example.com", "Ana")
	if err := s.InsertCredentials(ctx, a, event(t)); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertCredentials(ctx, newCreds("same@example.com", "Impostor"), event(t)); !errors.Is(err, domain.ErrEmailTaken) {
		t.Fatalf("duplicate e-mail: %v", err)
	}
	// A legacy (plaintext-only) row also blocks a new registration, before and after the backfill.
	l := newCreds("old@example.com", "Old")
	insertLegacy(t, pool, l)
	if err := s.InsertCredentials(ctx, newCreds("old@example.com", "Impostor"), event(t)); !errors.Is(err, domain.ErrEmailTaken) {
		t.Fatalf("duplicate of legacy e-mail: %v", err)
	}
	if err := s.BackfillPII(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertCredentials(ctx, newCreds("old@example.com", "Impostor"), event(t)); !errors.Is(err, domain.ErrEmailTaken) {
		t.Fatalf("duplicate of converted e-mail: %v", err)
	}
	// The blind index alone enforces uniqueness, independent of the plaintext
	// column the contract phase will clear. This service has no data-key
	// rotation (the index derives from the service KEK), so there is no
	// rotation path to re-check.
	r := rowOf(t, pool, a.CustomerID)
	_, err := pool.Exec(ctx, `INSERT INTO credentials (customer_id,email,full_name,password_hash,email_index) VALUES ($1,'other@example.com','x','x',$2)`,
		uuid.New(), r.idx)
	if err == nil {
		t.Fatal("two rows share one e-mail index")
	}
	var count int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM credentials`).Scan(&count)
	if count != 2 {
		t.Fatalf("rows = %d, want 2", count)
	}
}

func TestPIIFailuresLeaveNoPartialWrite(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	count := func(table string) (n int) {
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n)
		return n
	}

	// An insert whose outbox event cannot be stored leaves no credentials row.
	bad := event(t)
	bad.Event.Payload = json.RawMessage("{not json")
	if err := s.InsertCredentials(ctx, newCreds("fail@example.com", "Fail"), bad); err == nil {
		t.Fatal("insert with a broken event succeeded")
	}
	if count("credentials") != 0 || count("outbox") != 0 {
		t.Fatal("partial insert left rows behind")
	}

	// A backfill that fails on one row rolls that row back whole: neither the
	// e-mail copy nor the name copy is written, and the error is returned.
	victim := newCreds("victim@example.com", "Vic Tim")
	insertLegacy(t, pool, victim)
	holder := newCreds("holder@example.com", "Holder")
	if err := s.InsertCredentials(ctx, holder, event(t)); err != nil {
		t.Fatal(err)
	}
	// Plant the victim's blind index on another row, so converting it collides.
	// The index is read from a scratch database that holds the same e-mail.
	scratch, scratchPool := newStore(t)
	sc := newCreds("victim@example.com", "scratch")
	if err := scratch.InsertCredentials(ctx, sc, event(t)); err != nil {
		t.Fatal(err)
	}
	victimIdx := rowOf(t, scratchPool, sc.CustomerID).idx
	if _, err := pool.Exec(ctx, `UPDATE credentials SET email_index=$2 WHERE customer_id=$1`, holder.CustomerID, victimIdx); err != nil {
		t.Fatal(err)
	}
	err := s.BackfillPII(ctx)
	if err == nil {
		t.Fatal("backfill ignored a unique violation")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) || strings.Contains(err.Error(), "victim@example.com") || strings.Contains(err.Error(), "Vic Tim") {
		t.Fatalf("backfill error leaks the row: %v", err)
	}
	r := rowOf(t, pool, victim.CustomerID)
	if r.emailEnc != nil || r.idx != nil || r.nameEnc != nil {
		t.Fatal("failed backfill left a partial conversion")
	}
	if r.email != victim.Email || r.name != victim.FullName {
		t.Fatal("failed backfill touched the plaintext")
	}
}

func TestPIIBackfillNormalizesLegacyEmail(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	legacy := newCreds("  Ana.Legacy@Example.COM ", "Ana Legacy")
	insertLegacy(t, pool, legacy)
	if err := s.BackfillPII(ctx); err != nil {
		t.Fatal(err)
	}
	// Login looks up the normalized e-mail: it must find the converted row, and
	// the stored e-mail keeps the form it was written in.
	got, err := s.CredentialsByEmail(ctx, "ana.legacy@example.com")
	if err != nil || got.CustomerID != legacy.CustomerID || got.Email != legacy.Email {
		t.Fatalf("normalized lookup: %+v %v", got, err)
	}
	// And the same address cannot be registered again in any spelling.
	if err := s.InsertCredentials(ctx, newCreds("ana.legacy@example.com", "Impostor"), event(t)); !errors.Is(err, domain.ErrEmailTaken) {
		t.Fatalf("re-registration: %v", err)
	}
	// New rows index the same way whatever spelling reaches the store.
	n := newCreds("  BRUNO@Example.com", "Bruno")
	if err := s.InsertCredentials(ctx, n, event(t)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.CredentialsByEmail(ctx, "bruno@example.com"); err != nil || got.CustomerID != n.CustomerID {
		t.Fatalf("new row lookup: %+v %v", got, err)
	}
}

// The backfill decrypts every ciphertext already on the row and aborts without
// writing when one is corrupt (fail closed, no self-heal).
func TestPIIBackfillRefusesCorruptExistingCiphertext(t *testing.T) {
	good := func(t *testing.T, s *pgstore.Store, pool *pgxpool.Pool, id uuid.UUID) piiRow {
		t.Helper()
		_ = s
		return rowOf(t, pool, id)
	}
	for name, setup := range map[string]string{
		// corrupt e-mail ciphertext, no index, no name copy
		"corrupt email, no index": `UPDATE credentials SET email_enc='\x0102', email_index=NULL, full_name_enc=NULL WHERE customer_id=$1`,
		// corrupt e-mail ciphertext, index present, name copy missing
		"corrupt email, index present": `UPDATE credentials SET email_enc='\x0102', full_name_enc=NULL WHERE customer_id=$1`,
		// corrupt name ciphertext, e-mail copy missing
		"corrupt name": `UPDATE credentials SET email_enc=NULL, email_index=NULL, full_name_enc='\x0102' WHERE customer_id=$1`,
	} {
		t.Run(name, func(t *testing.T) {
			s, pool := newStore(t)
			ctx := context.Background()
			c := newCreds("corrupt@example.com", "Cora Rupt")
			if err := s.InsertCredentials(ctx, c, event(t)); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, setup, c.CustomerID); err != nil {
				t.Fatal(err)
			}
			before := good(t, s, pool, c.CustomerID)
			err := s.BackfillPII(ctx)
			if err == nil {
				t.Fatal("backfill accepted a corrupt ciphertext")
			}
			if strings.Contains(err.Error(), c.Email) || strings.Contains(err.Error(), c.FullName) {
				t.Fatalf("error leaks PII: %v", err)
			}
			after := good(t, s, pool, c.CustomerID)
			if !bytes.Equal(before.emailEnc, after.emailEnc) || !bytes.Equal(before.idx, after.idx) || !bytes.Equal(before.nameEnc, after.nameEnc) {
				t.Fatal("backfill wrote to a row with a corrupt ciphertext")
			}
		})
	}
}

// Raw Postgres errors carry column values in Detail ("Failing row contains").
// The store must never hand them out.
func TestStoreErrorsAreRedacted(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	c := newCreds("ana.secret@example.com", "Ana Secreta")
	c.Role = "NOT_A_ROLE" // violates the role CHECK
	// Prove the premise: the raw error does expose the row.
	_, rawErr := pool.Exec(ctx, `INSERT INTO credentials (customer_id,email,full_name,password_hash,role) VALUES ($1,$2,$3,'x','NOT_A_ROLE')`, c.CustomerID, c.Email, c.FullName)
	var pgErr *pgconn.PgError
	if !errors.As(rawErr, &pgErr) || !strings.Contains(pgErr.Detail, "ana.secret@example.com") {
		t.Fatalf("premise: raw error should carry the row, got %+v", rawErr)
	}
	for name, err := range map[string]error{
		"insert": s.InsertCredentials(ctx, c, event(t)),
	} {
		if err == nil {
			t.Fatalf("%s: expected an error", name)
		}
		if errors.As(err, &pgErr) {
			t.Fatalf("%s: raw pgx error escaped the store", name)
		}
		for _, secret := range []string{"ana.secret", "Ana Secreta", "Failing row"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("%s: error leaks %q: %v", name, secret, err)
			}
		}
	}
}
