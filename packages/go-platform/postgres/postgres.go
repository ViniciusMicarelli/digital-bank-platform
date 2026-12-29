// Package postgres holds the Postgres plumbing shared by services:
// connection pools, transactions with retry, and embedded SQL migrations.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MinMaxConns is the smallest pool a service can run with. Code that holds one
// connection (a transaction, an advisory lock) while it needs another one
// (a lookup, the outbox) deadlocks with a pool of one.
const MinMaxConns = 2

// ValidateMaxConns checks a pool size: 0 means "driver default"; anything else
// must be at least MinMaxConns.
func ValidateMaxConns(n int) error {
	if n != 0 && n < MinMaxConns {
		return fmt.Errorf("postgres: DB_MAX_CONNS=%d is too small: use at least %d (a pool of one deadlocks when a request needs a second connection)", n, MinMaxConns)
	}
	return nil
}

// MaxConnsFromEnv reads DB_MAX_CONNS. Unset or empty means the driver default
// (0). A value that is not a whole number, or is below MinMaxConns, is an
// error: the service must refuse to start instead of guessing.
func MaxConnsFromEnv() (int, error) {
	v := strings.TrimSpace(os.Getenv("DB_MAX_CONNS"))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("postgres: DB_MAX_CONNS=%q is not a whole number", v)
	}
	if n == 0 {
		return 0, fmt.Errorf("postgres: DB_MAX_CONNS=0 is invalid: unset it for the default, or use at least %d", MinMaxConns)
	}
	if err := ValidateMaxConns(n); err != nil {
		return 0, err
	}
	return n, nil
}

// Connect opens a pool and verifies the connection. The pool size comes from
// DB_MAX_CONNS (see MaxConnsFromEnv); an invalid value is a startup error.
func Connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	n, err := MaxConnsFromEnv()
	if err != nil {
		return nil, err
	}
	return ConnectMax(ctx, url, n)
}

// ConnectMax is Connect with an explicit pool size (maxConns == 0 keeps the
// driver default, which depends on the number of CPUs). A size of one or less
// (but not zero) is refused, see ValidateMaxConns.
func ConnectMax(ctx context.Context, url string, maxConns int) (*pgxpool.Pool, error) {
	if maxConns < 0 {
		maxConns = 1 // negative is never valid; reported below
	}
	if err := ValidateMaxConns(maxConns); err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse url: %w", err)
	}
	if maxConns > 0 {
		cfg.MaxConns = int32(maxConns)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: open pool: %w", err)
	}
	// Wait up to 30 s for the database (starting up, failing over).
	deadline := time.Now().Add(30 * time.Second)
	for {
		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = pool.Ping(pingCtx)
		cancel()
		if err == nil {
			return pool, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			pool.Close()
			return nil, fmt.Errorf("postgres: ping: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// SQLSTATE codes that are safe to retry: the whole transaction is replayed.
const (
	codeSerializationFailure = "40001"
	codeDeadlockDetected     = "40P01"
	codeUniqueViolation      = "23505"
)

// InTx runs fn in a transaction and commits it, retrying a few times on
// serialization failures and deadlocks. fn must be safe to re-run.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	const attempts = 5
	var err error
	for i := range attempts {
		err = pgx.BeginFunc(ctx, pool, fn)
		if !isRetryable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(i+1) * 10 * time.Millisecond):
		}
	}
	return err
}

func isRetryable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) &&
		(pgErr.Code == codeSerializationFailure || pgErr.Code == codeDeadlockDetected)
}

// IsUniqueViolation reports whether err is a unique constraint violation,
// optionally on a specific constraint.
func IsUniqueViolation(err error, constraint string) bool {
	var red *RedactedError
	if errors.As(err, &red) {
		return red.Code == codeUniqueViolation && (constraint == "" || red.Constraint == constraint)
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == codeUniqueViolation &&
		(constraint == "" || pgErr.ConstraintName == constraint)
}

// Migrate applies every "*.up.sql" file in dir of fsys that has not been
// applied yet, in lexical order, each in its own transaction. A file whose
// first line is "-- migrate:no-transaction" runs outside a transaction instead
// (it must hold one statement, see LintMigration): that is how
// CREATE INDEX CONCURRENTLY runs, so an index on a big, busy table never
// blocks its writes. Versions are the
// file name prefix before the first "_" (e.g. "0001_init.up.sql" -> "0001").
// A Postgres advisory lock makes concurrent runs (several replicas booting) safe.
func Migrate(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, dir string) error {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return fmt.Errorf("migrate: read %s: %w", dir, err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".up.sql") {
			files = append(files, e.Name())
		}
	}
	slices.Sort(files)

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("migrate: acquire: %w", err)
	}
	defer conn.Release()

	const lockID = 7_365_221 // arbitrary, shared by all services' migrators
	if err := acquireLock(ctx, conn, lockID); err != nil {
		return fmt.Errorf("migrate: lock: %w", err)
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockID) //nolint:errcheck

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("migrate: create table: %w", err)
	}

	for _, name := range files {
		version, _, _ := strings.Cut(name, "_")
		var exists bool
		if err := conn.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version,
		).Scan(&exists); err != nil {
			return fmt.Errorf("migrate: check %s: %w", name, err)
		}
		if exists {
			continue
		}
		sql, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return fmt.Errorf("migrate: read %s: %w", name, err)
		}
		if problems := LintMigration(name, string(sql)); len(problems) > 0 {
			return fmt.Errorf("migrate: %s: %s", name, strings.Join(problems, "; "))
		}
		if isNoTx(string(sql)) {
			err = applyNoTx(ctx, conn, string(sql), version)
		} else {
			err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, string(sql)); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version)
				return err
			})
		}
		if err != nil {
			return fmt.Errorf("migrate: apply %s: %w", name, err)
		}
	}
	return nil
}

// acquireLock polls pg_try_advisory_lock instead of blocking in
// pg_advisory_lock. A blocked waiter has a statement running, and the lock
// holder's CREATE INDEX CONCURRENTLY waits for every such session to finish, so
// two booting replicas would deadlock (40P01). Between polls the connection is
// idle, outside any transaction, so the holder never waits for it.
func acquireLock(ctx context.Context, conn *pgxpool.Conn, id int64) error {
	for {
		var ok bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, id).Scan(&ok); err != nil {
			return err
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

const lockPoll = 100 * time.Millisecond

// indexName returns the name a CREATE INDEX statement creates, folded the way
// Postgres folds it: lower case unless it was quoted.
func indexName(sql string) (string, bool) {
	m := createIndexName.FindStringSubmatch(sql)
	if m == nil {
		return "", false
	}
	if m[1] != "" {
		return m[1], true
	}
	return strings.ToLower(m[2]), true
}

// applyNoTx runs a single-statement migration outside a transaction and then
// records it. A CREATE INDEX CONCURRENTLY that failed half way leaves an INVALID
// index with the same name; it is dropped first, so a retry (the next boot)
// builds it again instead of skipping it through IF NOT EXISTS.
func applyNoTx(ctx context.Context, conn *pgxpool.Conn, sql, version string) error {
	if name, ok := indexName(sql); ok {
		var invalid bool
		err := conn.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
			WHERE c.relname = $1 AND c.relnamespace = current_schema()::regnamespace AND NOT i.indisvalid)`, name).Scan(&invalid)
		if err != nil {
			return err
		}
		if invalid {
			if _, err := conn.Exec(ctx, `DROP INDEX CONCURRENTLY `+pgx.Identifier{name}.Sanitize()); err != nil {
				return err
			}
		}
	}
	if _, err := conn.Exec(ctx, sql); err != nil {
		return err
	}
	_, err := conn.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1) ON CONFLICT DO NOTHING`, version)
	return err
}
