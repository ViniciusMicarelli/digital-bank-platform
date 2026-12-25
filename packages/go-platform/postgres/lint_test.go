package postgres_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
)

func TestLintMigration(t *testing.T) {
	const marker = postgres.NoTransactionMarker + "\n"
	cases := []struct {
		name, sql string
		structure int // expected problems from LintMigration
		newIndex  int // expected problems from LintNewIndexRule
	}{
		{"plain table and index", `CREATE TABLE t (id INT); CREATE INDEX t_id ON t (id);`, 0, 0},
		{"index on existing table", `CREATE INDEX t_id ON t (id);`, 0, 1},
		{"unique index on existing table", `CREATE UNIQUE INDEX IF NOT EXISTS t_id ON public.t (id);`, 0, 1},
		{"index on table created in the same file, schema-qualified", `CREATE TABLE public.t (id INT); CREATE INDEX t_id ON t (id);`, 0, 0},
		{"concurrent index with marker", marker + `CREATE INDEX CONCURRENTLY IF NOT EXISTS t_id ON t (id);`, 0, 0},
		{"concurrent index without marker", `CREATE INDEX CONCURRENTLY IF NOT EXISTS t_id ON t (id);`, 1, 0},
		{"marker with two statements", marker + `CREATE INDEX CONCURRENTLY IF NOT EXISTS a ON t (a); CREATE INDEX CONCURRENTLY IF NOT EXISTS b ON t (b);`, 1, 0},
		{"comments do not count", marker + "-- CREATE INDEX x ON t (a);\n/* CREATE INDEX y ON t (b); */\nCREATE INDEX CONCURRENTLY IF NOT EXISTS z ON t (c);", 0, 0},
		{"index in a comment only", "-- CREATE INDEX x ON t (a);\nALTER TABLE t ADD COLUMN c INT;", 0, 0},
		{"drop index concurrently needs marker", `DROP INDEX CONCURRENTLY IF EXISTS t_id;`, 1, 0},
		{"drop index concurrently with marker", marker + `DROP INDEX CONCURRENTLY IF EXISTS t_id;`, 0, 0},
		{"one concurrent and one plain", marker + `CREATE INDEX CONCURRENTLY IF NOT EXISTS a ON t (a);`, 0, 0},
		{"concurrent index without IF NOT EXISTS", marker + `CREATE INDEX CONCURRENTLY a ON t (a);`, 1, 0},
		{"concurrent index named if_foo without IF NOT EXISTS", marker + `CREATE INDEX CONCURRENTLY if_foo ON t (a);`, 1, 0},
		{"concurrent index with IF EXISTS instead of IF NOT EXISTS", marker + `CREATE INDEX CONCURRENTLY IF EXISTS a ON t (a);`, 1, 0},
		{"unique concurrent index without IF NOT EXISTS", marker + `CREATE UNIQUE INDEX CONCURRENTLY a ON t (a);`, 1, 0},
		{"drop concurrently without IF EXISTS", marker + `DROP INDEX CONCURRENTLY a;`, 1, 0},
		{"drop concurrently named if_foo without IF EXISTS", marker + `DROP INDEX CONCURRENTLY if_foo;`, 1, 0},
		{"quoted name with IF NOT EXISTS", marker + `CREATE INDEX CONCURRENTLY IF NOT EXISTS "A" ON t (a);`, 0, 0},
		{"if_foo name with IF NOT EXISTS", marker + `CREATE INDEX CONCURRENTLY IF NOT EXISTS if_foo ON t (a);`, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := postgres.LintMigration("0001_x.up.sql", c.sql); len(got) != c.structure {
				t.Errorf("LintMigration = %v, want %d problem(s)", got, c.structure)
			}
			if got := postgres.LintNewIndexRule("0001_x.up.sql", c.sql); len(got) != c.newIndex {
				t.Errorf("LintNewIndexRule = %v, want %d problem(s)", got, c.newIndex)
			}
		})
	}
}

// legacyMigrations is the last migration of each service that existed before
// the concurrent-index rule. Migrations up to this version are grandfathered
// (their plain CREATE INDEX already ran everywhere); every later one, and every
// migration of a service not listed, must follow the rule. Do not raise a value
// to make this test pass: write the migration the way docs/database says.
var legacyMigrations = map[string]string{
	"account-service":      "0003",
	"backoffice-service":   "0004",
	"card-service":         "0008",
	"credit-service":       "0007",
	"identity-service":     "0003",
	"kms-service":          "0001",
	"ledger-service":       "0006",
	"notification-service": "0001",
	"payment-service":      "0001",
	"pix-service":          "0008",
	"savings-service":      "0004",
	"statement-service":    "0004",
	"transaction-service":  "0008",
	"user-service":         "0002",
}

// TestRepositoryMigrationsFollowTheRules lints every service migration: the
// structural rules for all, and "no blocking CREATE INDEX on an existing table"
// for the ones after the baseline.
func TestRepositoryMigrationsFollowTheRules(t *testing.T) {
	files, err := filepath.Glob("../../../services/*/migrations/*.up.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found (%v): is the test running from packages/go-platform/postgres?", err)
	}
	seen := map[string]bool{}
	for _, f := range files {
		service := filepath.Base(filepath.Dir(filepath.Dir(f)))
		name := filepath.Base(f)
		version, _, _ := strings.Cut(name, "_")
		seen[service] = true
		sqlBytes, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sql := string(sqlBytes)
		for _, p := range postgres.LintMigration(name, sql) {
			t.Errorf("%s/%s: %s", service, name, p)
		}
		if base, ok := legacyMigrations[service]; ok && version <= base {
			continue
		}
		for _, p := range postgres.LintNewIndexRule(name, sql) {
			t.Errorf("%s/%s: %s", service, name, p)
		}
	}
	// A new service must not be silently grandfathered: it is simply absent
	// from legacyMigrations, so all of its migrations are checked. A legacy
	// entry for a service that no longer exists is stale.
	for service := range legacyMigrations {
		if !seen[service] {
			t.Errorf("legacyMigrations lists %s, which has no migrations: remove it", service)
		}
	}
}
