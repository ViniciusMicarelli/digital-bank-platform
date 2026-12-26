// Package postgres stores customer profiles with per-customer encrypted PII.
package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/secretbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/ports"
)

type Store struct {
	pool     *pgxpool.Pool
	box      *secretbox.Box
	indexKey []byte
	envelope *secretbox.Envelope
}

func NewStore(pool *pgxpool.Pool, key []byte) (*Store, error) {
	box, err := secretbox.New(key)
	if err != nil {
		return nil, err
	}
	envelope, err := secretbox.NewEnvelope(secretbox.DeriveKey(key, "user-customer-kek-v1"))
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool, box: box, indexKey: secretbox.DeriveKey(key, "user-cpf-index-v1"), envelope: envelope}, nil
}

var _ ports.Store = (*Store)(nil)

func aad(customer string) []byte { return []byte("user-cpf:" + customer) }

func (s *Store) Pending(ctx context.Context, before time.Time, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT customer_id FROM profiles WHERE kyc_status = 'PENDING' AND updated_at < $1
		ORDER BY updated_at LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *Store) InReview(ctx context.Context, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT customer_id FROM profiles WHERE kyc_status = 'MANUAL_REVIEW' ORDER BY updated_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
