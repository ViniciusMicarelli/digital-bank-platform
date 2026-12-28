package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/secretbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var errProfileStorage = errors.New("user profile storage failed")

func (Store) String() string         { return "[redacted profile store]" }
func (s Store) GoString() string     { return s.String() }
func (s Store) LogValue() slog.Value { return slog.StringValue(s.String()) }

// Never propagate driver details (which may include failed row contents) into
// the retry worker's logs. Business refusals and crypto errors contain no data.
func profileError(err error) error {
	if err == nil {
		return nil
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.ConstraintName == "profiles_cpf_in_use" {
		return domain.Refuse("DOCUMENT_IN_USE", "this CPF belongs to another customer")
	}
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, secretbox.ErrDecrypt) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errProfileStorage
}

func lockPIICustomer(ctx context.Context, tx pgx.Tx, customer string) error {
	if customer == "" {
		return errProfileStorage
	}
	// Serializes new inserts, backfill and rotations across all replicas. Reads
	// join the profile/key rows in a single MVCC snapshot and need no lock.
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('user-customer-pii'),hashtext($1))`, customer)
	return err
}

const encryptedProfileSQL = `SELECT p.customer_id,p.full_name,p.cpf_enc,p.birth_date,p.phone_enc,p.address_enc,
 p.kyc_status,p.kyc_reason,p.decided_at,p.updated_at,p.reviewed_by,k.version,k.wrapped_dek,p.identity_enc
 FROM profiles p LEFT JOIN customer_data_keys k USING(customer_id) WHERE p.customer_id=$1`

func (s *Store) readProfile(row pgx.Row) (domain.Profile, int64, error) {
	var p domain.Profile
	var cpf, phone, address, wrapped, identity []byte
	var version *int64
	var state string
	err := row.Scan(&p.CustomerID, &p.FullName, &cpf, &p.BirthDate, &phone, &address, &state, &p.KYCReason, &p.DecidedAt, &p.UpdatedAt, &p.ReviewedBy, &version, &wrapped, &identity)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Profile{}, 0, domain.ErrNotFound
	}
	if err != nil {
		return domain.Profile{}, 0, err
	}
	if version == nil || phone == nil || address == nil {
		return domain.Profile{}, 0, secretbox.ErrDecrypt
	}
	key, err := s.envelope.Unwrap(p.CustomerID, *version, wrapped)
	if err != nil {
		return domain.Profile{}, 0, err
	}
	doc, err := key.Open("document", cpf)
	if err != nil {
		return domain.Profile{}, 0, err
	}
	defer clear(doc)
	tel, err := key.Open("phone", phone)
	if err != nil {
		return domain.Profile{}, 0, err
	}
	defer clear(tel)
	addr, err := key.Open("address", address)
	if err != nil {
		return domain.Profile{}, 0, err
	}
	defer clear(addr)
	if err := json.Unmarshal(addr, &p.Address); err != nil {
		return domain.Profile{}, 0, secretbox.ErrDecrypt
	}
	// Expand phase: absence means an old writer or a row not backfilled yet.
	// Present but corrupt ciphertext must never fall back to plaintext.
	if identity != nil {
		raw, err := key.Open("identity", identity)
		if err != nil {
			return domain.Profile{}, 0, err
		}
		defer clear(raw)
		var fields profileIdentity
		if err := json.Unmarshal(raw, &fields); err != nil {
			return domain.Profile{}, 0, secretbox.ErrDecrypt
		}
		p.FullName, p.BirthDate = fields.FullName, fields.BirthDate
	}
	p.CPF, p.Phone, p.KYCStatus = string(doc), string(tel), domain.KYCStatus(state)
	return p, *version, nil
}

func (s *Store) Profile(ctx context.Context, customer string) (domain.Profile, error) {
	p, _, err := s.readProfile(s.pool.QueryRow(ctx, encryptedProfileSQL, customer))
	return p, profileError(err)
}

func (s *Store) customerKey(ctx context.Context, tx pgx.Tx, customer string) (*secretbox.DataKey, error) {
	var version int64
	var wrapped []byte
	err := tx.QueryRow(ctx, `SELECT version,wrapped_dek FROM customer_data_keys WHERE customer_id=$1`, customer).Scan(&version, &wrapped)
	if err == nil {
		return s.envelope.Unwrap(customer, version, wrapped)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	wrapped, key, err := s.envelope.Generate(customer, 1)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO customer_data_keys(customer_id,version,wrapped_dek) VALUES($1,1,$2)`, customer, wrapped)
	return key, err
}

type profileIdentity struct {
	FullName  string    `json:"full_name"`
	BirthDate time.Time `json:"birth_date"`
}

func encryptedIdentity(key *secretbox.DataKey, p domain.Profile) ([]byte, error) {
	raw, err := json.Marshal(profileIdentity{FullName: p.FullName, BirthDate: p.BirthDate})
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	return key.Seal("identity", raw), nil
}

func encryptedFields(key *secretbox.DataKey, p domain.Profile) (cpf, phone, address []byte, err error) {
	raw, err := json.Marshal(p.Address)
	if err != nil {
		return nil, nil, nil, err
	}
	defer clear(raw)
	return key.Seal("document", []byte(p.CPF)), key.Seal("phone", []byte(p.Phone)), key.Seal("address", raw), nil
}

func (s *Store) Save(ctx context.Context, p domain.Profile, events ...outbox.Message) error {
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockPIICustomer(ctx, tx, p.CustomerID); err != nil {
			return err
		}
		key, err := s.customerKey(ctx, tx, p.CustomerID)
		if err != nil {
			return err
		}
		cpf, phone, address, err := encryptedFields(key, p)
		if err != nil {
			return err
		}
		identity, err := encryptedIdentity(key, p)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO profiles(customer_id,full_name,cpf_enc,cpf_index,birth_date,phone,postal_code,street,number,complement,district,city,state,
   kyc_status,kyc_reason,decided_at,reviewed_by,phone_enc,address_enc,identity_enc)
   VALUES($1,$2,$3,$4,$5,'','','','','','','','',$6,$7,$8,$9,$10,$11,$12)
   ON CONFLICT(customer_id) DO UPDATE SET full_name=$2,cpf_enc=$3,cpf_index=$4,birth_date=$5,
    phone='',postal_code='',street='',number='',complement='',district='',city='',state='',
    kyc_status=$6,kyc_reason=$7,decided_at=$8,reviewed_by=$9,phone_enc=$10,address_enc=$11,identity_enc=$12,updated_at=now()`,
			p.CustomerID, p.FullName, cpf, secretbox.BlindIndex(s.indexKey, p.CPF), p.BirthDate, p.KYCStatus, p.KYCReason, p.DecidedAt, p.ReviewedBy, phone, address, identity)
		if err != nil {
			return err
		}
		for _, ev := range events {
			if err := outbox.Insert(ctx, tx, ev); err != nil {
				return err
			}
		}
		return nil
	})
	return profileError(err)
}

// writeEncrypted changes only encryption state, preserving business timestamps,
// the stable duplicate-document index, KYC and outbox state.
func writeEncrypted(ctx context.Context, tx pgx.Tx, key *secretbox.DataKey, p domain.Profile) error {
	cpf, phone, address, err := encryptedFields(key, p)
	if err != nil {
		return err
	}
	identity, err := encryptedIdentity(key, p)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE profiles SET cpf_enc=$2,phone_enc=$3,address_enc=$4,identity_enc=$5,
  phone='',postal_code='',street='',number='',complement='',district='',city='',state='' WHERE customer_id=$1`, p.CustomerID, cpf, phone, address, identity)
	return err
}

// RotateCustomerKey atomically replaces one customer's DEK and all four field
// ciphertexts. No plaintext key or ciphertext is returned or logged. The caller
// is an operator with database/KMS access, not a public/customer API.
func (s *Store) RotateCustomerKey(ctx context.Context, customer string) error {
	err := pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockPIICustomer(ctx, tx, customer); err != nil {
			return err
		}
		p, version, err := s.readProfile(tx.QueryRow(ctx, encryptedProfileSQL, customer))
		if err != nil {
			return err
		}
		if version == math.MaxInt64 {
			return errProfileStorage
		}
		wrapped, key, err := s.envelope.Generate(customer, version+1)
		if err != nil {
			return err
		}
		if err := writeEncrypted(ctx, tx, key, p); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE customer_data_keys SET version=$2,wrapped_dek=$3,rotated_at=now() WHERE customer_id=$1`, customer, version+1, wrapped)
		return err
	})
	return profileError(err)
}

// BackfillCustomerEncryption upgrades legacy CPFs, clears legacy phone/address
// columns and adds encrypted identity before the service starts. It is resumable and safe when two
// replicas start together. A corrupt row stops startup instead of losing data.
func (s *Store) BackfillCustomerEncryption(ctx context.Context) error {
	for {
		rows, err := s.pool.Query(ctx, `SELECT customer_id FROM profiles WHERE phone_enc IS NULL OR identity_enc IS NULL ORDER BY customer_id LIMIT 100`)
		if err != nil {
			return profileError(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return profileError(err)
		}
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			if err := s.backfillCustomer(ctx, id); err != nil {
				return profileError(err)
			}
		}
	}
}

func (s *Store) backfillCustomer(ctx context.Context, customer string) error {
	return pg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockPIICustomer(ctx, tx, customer); err != nil {
			return err
		}
		// The row lock also serializes with SQL writers that do not participate
		// in the advisory lock and may invalidate identity_enc.
		var legacy bool
		err := tx.QueryRow(ctx, `SELECT phone_enc IS NULL FROM profiles
   WHERE customer_id=$1 AND (phone_enc IS NULL OR identity_enc IS NULL) FOR UPDATE`, customer).Scan(&legacy)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !legacy {
			p, _, err := s.readProfile(tx.QueryRow(ctx, encryptedProfileSQL, customer))
			if err != nil {
				return err
			}
			key, err := s.customerKey(ctx, tx, customer)
			if err != nil {
				return err
			}
			enc, err := encryptedIdentity(key, p)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE profiles SET identity_enc=$2 WHERE customer_id=$1`, customer, enc)
			return err
		}
		var p domain.Profile
		var enc []byte
		a := &p.Address
		err = tx.QueryRow(ctx, `SELECT customer_id,full_name,birth_date,cpf_enc,phone,postal_code,street,number,complement,district,city,state
   FROM profiles WHERE customer_id=$1 AND phone_enc IS NULL FOR UPDATE`, customer).
			Scan(&p.CustomerID, &p.FullName, &p.BirthDate, &enc, &p.Phone, &a.PostalCode, &a.Street, &a.Number, &a.Complement, &a.District, &a.City, &a.State)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		raw, err := s.box.Open(enc, aad(customer))
		if err != nil {
			return err
		}
		defer clear(raw)
		p.CPF = string(raw)
		key, err := s.customerKey(ctx, tx, customer)
		if err != nil {
			return err
		}
		return writeEncrypted(ctx, tx, key, p)
	})
}
