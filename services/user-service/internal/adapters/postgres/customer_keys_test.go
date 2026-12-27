package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/secretbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func keyStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool := pgtest.NewDB(t, migrations.FS, ".")
	s, err := NewStore(pool, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s, pool
}
func piiFixture(id string) domain.Profile {
	return domain.Profile{CustomerID: id, FullName: "Synthetic Customer", CPF: "52998224725", BirthDate: time.Date(1990, 1, 2, 0, 0, 0, 0, time.UTC), Phone: "+5511999990000",
		Address: domain.Address{PostalCode: "01001000", Street: "Rua Sintética", Number: "321", Complement: "bloco α", District: "Centro", City: "São Paulo", State: "SP"}, KYCStatus: domain.KYCNotStarted}
}
func assertPII(t *testing.T, got, want domain.Profile) {
	t.Helper()
	if got.CustomerID != want.CustomerID || got.CPF != want.CPF || got.Phone != want.Phone || got.Address != want.Address || got.FullName != want.FullName || !got.BirthDate.Equal(want.BirthDate) || got.KYCStatus != want.KYCStatus {
		t.Fatal("profile fields changed")
	}
}

type piiState struct {
	version                                       int64
	wrapped, cpf, phone, address, identity, index []byte
	updated                                       time.Time
}

func stateOf(t *testing.T, pool *pgxpool.Pool, id string) piiState {
	t.Helper()
	var s piiState
	if err := pool.QueryRow(context.Background(), `SELECT k.version,k.wrapped_dek,p.cpf_enc,p.phone_enc,p.address_enc,p.identity_enc,p.cpf_index,p.updated_at FROM profiles p JOIN customer_data_keys k USING(customer_id) WHERE customer_id=$1`, id).Scan(&s.version, &s.wrapped, &s.cpf, &s.phone, &s.address, &s.identity, &s.index, &s.updated); err != nil {
		t.Fatal(err)
	}
	return s
}
func TestCustomerEncryptionRoundTripRotationAndNoPlaintext(t *testing.T) {
	s, pool := keyStore(t)
	ctx := context.Background()
	a, b := piiFixture(uuid.NewString()), piiFixture(uuid.NewString())
	b.Phone = ""
	b.Address.Complement = ""
	b.CPF = "11144477735"
	for _, p := range []domain.Profile{a, b} {
		if err := s.Save(ctx, p); err != nil {
			t.Fatal(err)
		}
		got, err := s.Profile(ctx, p.CustomerID)
		if err != nil {
			t.Fatal(err)
		}
		assertPII(t, got, p)
	}
	first, other := stateOf(t, pool, a.CustomerID), stateOf(t, pool, b.CustomerID)
	if bytes.Equal(first.wrapped, other.wrapped) {
		t.Fatal("customers share wrapped DEK")
	}
	// No original phone/address is left in the legacy columns, and ciphertexts
	// contain none of our complete synthetic fixture values.
	var plainCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM profiles WHERE phone<>'' OR btrim(postal_code)<>'' OR street<>'' OR number<>'' OR complement<>'' OR district<>'' OR city<>'' OR btrim(state)<>''`).Scan(&plainCount); err != nil || plainCount != 0 {
		t.Fatal("legacy plaintext remains")
	}
	for _, enc := range [][]byte{first.cpf, first.phone, first.address, first.identity, first.wrapped} {
		for _, pt := range []string{a.CPF, a.Phone, a.Address.Street, a.Address.Complement, a.FullName, a.BirthDate.Format("2006-01-02")} {
			if bytes.Contains(enc, []byte(pt)) {
				t.Fatal("plaintext remains in encrypted storage")
			}
		}
	}
	if err := s.RotateCustomerKey(ctx, a.CustomerID); err != nil {
		t.Fatal(err)
	}
	rotated := stateOf(t, pool, a.CustomerID)
	if rotated.version != 2 || bytes.Equal(first.wrapped, rotated.wrapped) || bytes.Equal(first.cpf, rotated.cpf) || bytes.Equal(first.phone, rotated.phone) || bytes.Equal(first.address, rotated.address) || bytes.Equal(first.identity, rotated.identity) {
		t.Fatal("rotation did not replace all encryption state")
	}
	if !bytes.Equal(first.index, rotated.index) || !first.updated.Equal(rotated.updated) {
		t.Fatal("rotation changed business state")
	}
	if !reflect.DeepEqual(other, stateOf(t, pool, b.CustomerID)) {
		t.Fatal("rotation touched another customer")
	}
	got, err := s.Profile(ctx, a.CustomerID)
	if err != nil {
		t.Fatal(err)
	}
	assertPII(t, got, a)
	// A fresh process can read only persisted wrapped-key state, no DEK cache.
	fresh, err := NewStore(pool, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	got, err = fresh.Profile(ctx, a.CustomerID)
	if err != nil {
		t.Fatal(err)
	}
	assertPII(t, got, a)
	a.Phone = "+5521999990000"
	a.Address.Street = "Rua Atualizada"
	if err := fresh.Save(ctx, a); err != nil {
		t.Fatal(err)
	}
	saved := stateOf(t, pool, a.CustomerID)
	if saved.version != 2 || !bytes.Equal(rotated.wrapped, saved.wrapped) {
		t.Fatal("save replaced active DEK")
	}
	got, err = s.Profile(ctx, a.CustomerID)
	if err != nil {
		t.Fatal(err)
	}
	assertPII(t, got, a)
	wrong, _ := NewStore(pool, bytes.Repeat([]byte{8}, 32))
	got, err = wrong.Profile(ctx, a.CustomerID)
	if !errors.Is(err, secretbox.ErrDecrypt) || got != (domain.Profile{}) {
		t.Fatal("wrong KEK returned data")
	}
	if err := s.RotateCustomerKey(ctx, uuid.NewString()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("missing rotation target")
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", s, s), "indexKey") {
		t.Fatal("unsafe store formatting")
	}
	// Old writers cannot restore plaintext alongside the encrypted fields.
	if _, err := pool.Exec(ctx, `UPDATE profiles SET phone='legacy-plaintext' WHERE customer_id=$1`, a.CustomerID); err == nil {
		t.Fatal("legacy writer restored plaintext")
	}
}

func TestCustomerRotationRollbackAndDuplicateIndex(t *testing.T) {
	s, pool := keyStore(t)
	ctx := context.Background()
	a := piiFixture(uuid.NewString())
	a.KYCStatus = domain.KYCApproved
	if err := s.Save(ctx, a); err != nil {
		t.Fatal(err)
	}
	before := stateOf(t, pool, a.CustomerID)
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_test_rotation() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic-secret-marker'; END $$;
  CREATE TRIGGER reject_test_rotation BEFORE UPDATE ON customer_data_keys FOR EACH ROW EXECUTE FUNCTION reject_test_rotation()`); err != nil {
		t.Fatal(err)
	}
	err := s.RotateCustomerKey(ctx, a.CustomerID)
	if err == nil || strings.Contains(err.Error(), "synthetic-secret-marker") {
		t.Fatal("unsafe rotation failure")
	}
	if !reflect.DeepEqual(before, stateOf(t, pool, a.CustomerID)) {
		t.Fatal("failed rotation partially committed")
	}
	got, err := s.Profile(ctx, a.CustomerID)
	if err != nil {
		t.Fatal(err)
	}
	assertPII(t, got, a)
	if _, err := pool.Exec(ctx, `DROP TRIGGER reject_test_rotation ON customer_data_keys`); err != nil {
		t.Fatal(err)
	}
	if err := s.RotateCustomerKey(ctx, a.CustomerID); err != nil {
		t.Fatal(err)
	}
	b := a
	b.CustomerID = uuid.NewString()
	err = s.Save(ctx, b)
	var refused *domain.RefusedError
	if !errors.As(err, &refused) || refused.Reason != "DOCUMENT_IN_USE" {
		t.Fatal("rotation lost duplicate-document protection")
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM customer_data_keys WHERE customer_id=$1`, b.CustomerID).Scan(&count); err != nil || count != 0 {
		t.Fatal("failed save left orphan key")
	}
	// Outbox errors also roll back first profile/key creation atomically.
	c := piiFixture(uuid.NewString())
	err = s.Save(ctx, c, outbox.Message{})
	if err == nil {
		t.Fatal("invalid outbox message accepted")
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM customer_data_keys WHERE customer_id=$1`, c.CustomerID).Scan(&count); err != nil || count != 0 {
		t.Fatal("outbox rollback left key")
	}
}

func TestCustomerConcurrentSaveReadAndRotation(t *testing.T) {
	s, pool := keyStore(t)
	ctx := context.Background()
	p := piiFixture(uuid.NewString())
	other, _ := NewStore(pool, bytes.Repeat([]byte{7}, 32))
	var wg sync.WaitGroup
	for _, store := range []*Store{s, other} {
		wg.Go(func() {
			if err := store.Save(ctx, p); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for range 4 {
		wg.Go(func() {
			for range 3 {
				if err := s.RotateCustomerKey(ctx, p.CustomerID); err != nil {
					t.Error(err)
				}
			}
		})
		wg.Go(func() {
			for range 6 {
				if err := other.Save(ctx, p); err != nil {
					t.Error(err)
				}
			}
		})
		wg.Go(func() {
			for range 20 {
				got, err := other.Profile(ctx, p.CustomerID)
				if err != nil {
					t.Error(err)
					return
				}
				if got.CPF != p.CPF || got.Phone != p.Phone || got.Address != p.Address {
					t.Error("concurrent read changed PII")
					return
				}
			}
		})
	}
	wg.Wait()
	if stateOf(t, pool, p.CustomerID).version != 13 {
		t.Fatal("concurrent rotations lost an update")
	}
}

func insertLegacy(t *testing.T, s *Store, p domain.Profile) {
	t.Helper()
	a := p.Address
	_, err := s.pool.Exec(context.Background(), `INSERT INTO profiles(customer_id,full_name,cpf_enc,cpf_index,birth_date,phone,postal_code,street,number,complement,district,city,state,kyc_status)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, p.CustomerID, p.FullName, s.box.Seal([]byte(p.CPF), aad(p.CustomerID)), secretbox.BlindIndex(s.indexKey, p.CPF), p.BirthDate, p.Phone, a.PostalCode, a.Street, a.Number, a.Complement, a.District, a.City, a.State, p.KYCStatus)
	if err != nil {
		t.Fatal(err)
	}
}
func TestCustomerLegacyBackfillIsResumableAndAtomic(t *testing.T) {
	s, pool := keyStore(t)
	ctx := context.Background()
	p := piiFixture(uuid.NewString())
	insertLegacy(t, s, p)
	// Reads fail closed until legacy conversion is complete.
	if got, err := s.Profile(ctx, p.CustomerID); !errors.Is(err, secretbox.ErrDecrypt) || got != (domain.Profile{}) {
		t.Fatal("legacy read bypassed migration")
	}
	other, _ := NewStore(pool, bytes.Repeat([]byte{7}, 32))
	var wg sync.WaitGroup
	for _, store := range []*Store{s, other} {
		wg.Go(func() {
			if err := store.BackfillCustomerEncryption(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := s.Profile(ctx, p.CustomerID)
	if err != nil {
		t.Fatal(err)
	}
	assertPII(t, got, p)
	before := stateOf(t, pool, p.CustomerID)
	if err := s.BackfillCustomerEncryption(ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, stateOf(t, pool, p.CustomerID)) {
		t.Fatal("resumed migration rewrote completed row")
	}
	// Corrupt legacy CPF must leave the entire original row and no DEK behind.
	bad := piiFixture(uuid.NewString())
	insertLegacy(t, s, bad)
	if _, err := pool.Exec(ctx, `UPDATE profiles SET cpf_enc='broken'::bytea WHERE customer_id=$1`, bad.CustomerID); err != nil {
		t.Fatal(err)
	}
	if err := s.BackfillCustomerEncryption(ctx); !errors.Is(err, secretbox.ErrDecrypt) {
		t.Fatal("corrupt legacy row accepted")
	}
	var phone string
	var keys int
	var enc []byte
	if err := pool.QueryRow(ctx, `SELECT phone,phone_enc,(SELECT count(*) FROM customer_data_keys WHERE customer_id=$1) FROM profiles WHERE customer_id=$1`, bad.CustomerID).Scan(&phone, &enc, &keys); err != nil || phone != bad.Phone || enc != nil || keys != 0 {
		t.Fatal("failed backfill lost original data")
	}
}

func TestCustomerCiphertextContextFailsClosed(t *testing.T) {
	s, pool := keyStore(t)
	ctx := context.Background()
	a, b := piiFixture(uuid.NewString()), piiFixture(uuid.NewString())
	if err := s.Save(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, b); err != nil {
		t.Fatal(err)
	}
	orig, other := stateOf(t, pool, a.CustomerID), stateOf(t, pool, b.CustomerID)
	for _, replacement := range [][]byte{orig.address, other.phone, []byte("malformed")} {
		if _, err := pool.Exec(ctx, `UPDATE profiles SET phone_enc=$2 WHERE customer_id=$1`, a.CustomerID, replacement); err != nil {
			t.Fatal(err)
		}
		p, err := s.Profile(ctx, a.CustomerID)
		if !errors.Is(err, secretbox.ErrDecrypt) || p != (domain.Profile{}) {
			t.Fatal("invalid field returned partial profile")
		}
		if err := s.RotateCustomerKey(ctx, a.CustomerID); !errors.Is(err, secretbox.ErrDecrypt) {
			t.Fatal("rotation accepted unreadable profile")
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE profiles SET phone_enc=$2 WHERE customer_id=$1`, a.CustomerID, orig.phone); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE customer_data_keys SET wrapped_dek=$2 WHERE customer_id=$1`, a.CustomerID, other.wrapped); err != nil {
		t.Fatal(err)
	}
	p, err := s.Profile(ctx, a.CustomerID)
	if !errors.Is(err, secretbox.ErrDecrypt) || p != (domain.Profile{}) {
		t.Fatal("foreign wrapped key returned profile")
	}
}
