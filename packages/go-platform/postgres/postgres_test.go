package postgres_test

import (
	"context"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
)

func TestMigrateIsIdempotentAndConcurrent(t *testing.T) {
	fs := fstest.MapFS{
		"0001_a.up.sql": {Data: []byte(`CREATE TABLE a (id INT)`)},
		"0002_b.up.sql": {Data: []byte(`CREATE TABLE b (id INT)`)},
		"README.md":     {Data: []byte(`ignored`)},
	}
	pool := pgtest.NewDB(t, fs, ".")
	ctx := context.Background()

	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if err := postgres.Migrate(ctx, pool, fs, "."); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	fs["0003_c.up.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE c (id INT)`)}
	if err := postgres.Migrate(ctx, pool, fs, "."); err != nil {
		t.Fatal(err)
	}
	var versions int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&versions)
	if versions != 3 {
		t.Fatalf("versions = %d", versions)
	}

	bad := fstest.MapFS{"0004_bad.up.sql": {Data: []byte(`CREATE TABLE d (; nonsense`)}}
	if err := postgres.Migrate(ctx, pool, bad, "."); err == nil {
		t.Fatal("expected failure")
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&versions)
	if versions != 3 {
		t.Fatal("a failed migration must not be recorded")
	}
}

func TestMigrateNoTransaction(t *testing.T) {
	fs := fstest.MapFS{
		"0001_a.up.sql": {Data: []byte(`CREATE TABLE a (id INT); INSERT INTO a VALUES (1), (1);`)},
		"0002_idx.up.sql": {Data: []byte(postgres.NoTransactionMarker +
			"\nCREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS a_id ON a (id);\n")},
	}
	pool := pgtest.NewDB(t, fstest.MapFS{}, ".")
	ctx := context.Background()

	// Duplicates make the unique build fail half way: it leaves an INVALID index
	// and the migration is not recorded.
	if err := postgres.Migrate(ctx, pool, fs, "."); err == nil {
		t.Fatal("expected the unique index build to fail")
	}
	var invalid, recorded int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'a_id' AND NOT i.indisvalid`).Scan(&invalid)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version = '0002'`).Scan(&recorded)
	if invalid != 1 || recorded != 0 {
		t.Fatalf("invalid indexes = %d, recorded = %d", invalid, recorded)
	}

	// Fix the data: the retry drops the invalid index and builds it for real.
	if _, err := pool.Exec(ctx, `DELETE FROM a WHERE ctid IN (SELECT ctid FROM a LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pool, fs, "."); err != nil {
		t.Fatal(err)
	}
	var valid bool
	if err := pool.QueryRow(ctx, `SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'a_id'`).Scan(&valid); err != nil || !valid {
		t.Fatalf("index valid = %v, %v", valid, err)
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version = '0002'`).Scan(&recorded)
	if recorded != 1 {
		t.Fatalf("recorded = %d", recorded)
	}
	// And a second run does nothing.
	if err := postgres.Migrate(ctx, pool, fs, "."); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateRefusesBadNoTransactionFile(t *testing.T) {
	pool := pgtest.NewDB(t, fstest.MapFS{}, ".")
	ctx := context.Background()
	for name, sql := range map[string]string{
		"missing marker": `CREATE TABLE a (id INT);` + "\n" + `CREATE INDEX CONCURRENTLY a_id ON a (id);`,
		"two statements": postgres.NoTransactionMarker + "\nCREATE TABLE b (id INT); CREATE INDEX CONCURRENTLY b_id ON b (id);",
	} {
		fs := fstest.MapFS{"0001_x.up.sql": {Data: []byte(sql)}}
		if err := postgres.Migrate(ctx, pool, fs, "."); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&n)
	if n != 0 {
		t.Fatalf("nothing may be applied, got %d versions", n)
	}
}
