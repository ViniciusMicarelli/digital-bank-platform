package postgres_test

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
)

func TestRetention(t *testing.T) {
	fs := fstest.MapFS{"0001_t.up.sql": {Data: []byte(`
		CREATE TABLE outbox (id INT, published_at TIMESTAMPTZ);
		INSERT INTO outbox SELECT g, now() - interval '10 days' FROM generate_series(1, 2500) g;
		INSERT INTO outbox SELECT g, now() FROM generate_series(1, 5) g;
		INSERT INTO outbox SELECT g, NULL FROM generate_series(1, 3) g;`)}}
	pool := pgtest.NewDB(t, fs, ".")
	ctx := context.Background()
	n, err := postgres.ApplyRetention(ctx, pool, []postgres.RetentionRule{postgres.OutboxRetention(7 * 24 * time.Hour)})
	if err != nil || n["outbox"] != 2500 {
		t.Fatalf("deleted = %v, %v", n, err)
	}
	var left int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM outbox`).Scan(&left)
	if left != 8 {
		t.Fatalf("left %d rows: recent and unpublished rows must stay", left)
	}
}

// A fake clock decides the cutoff, so the test needs no sleeping and no
// dependence on the wall clock.
func TestApplyRetentionAtUsesTheGivenNow(t *testing.T) {
	fs := fstest.MapFS{"0001_t.up.sql": {Data: []byte(`
		CREATE TABLE outbox (id INT, published_at TIMESTAMPTZ);
		INSERT INTO outbox VALUES (1, '2030-01-01T00:00:00Z'), (2, '2030-01-10T00:00:00Z');`)}}
	pool := pgtest.NewDB(t, fs, ".")
	ctx := context.Background()
	rules := []postgres.RetentionRule{postgres.OutboxRetention(5 * 24 * time.Hour)}

	// 2030-01-05: nothing is older than 5 days yet.
	n, err := postgres.ApplyRetentionAt(ctx, pool, rules, time.Date(2030, 1, 5, 0, 0, 0, 0, time.UTC))
	if err != nil || n["outbox"] != 0 {
		t.Fatalf("early: %v, %v", n, err)
	}
	// 2030-01-08: row 1 is 7 days old, row 2 is in the future.
	n, err = postgres.ApplyRetentionAt(ctx, pool, rules, time.Date(2030, 1, 8, 0, 0, 0, 0, time.UTC))
	if err != nil || n["outbox"] != 1 {
		t.Fatalf("later: %v, %v", n, err)
	}
}
