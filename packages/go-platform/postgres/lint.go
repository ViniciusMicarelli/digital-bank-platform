package postgres

import (
	"regexp"
	"strings"
)

// NoTransactionMarker, as the first line of a migration, makes Migrate run the
// file outside a transaction.
const NoTransactionMarker = "-- migrate:no-transaction"

var (
	lineComment       = regexp.MustCompile(`--[^\n]*`)
	blockComment      = regexp.MustCompile(`(?s)/\*.*?\*/`)
	createIndexAny    = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\b`)
	concurrently      = regexp.MustCompile(`(?i)\bCONCURRENTLY\b`)
	createIndexConc   = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\b`)
	createIndexConcIf = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+IF\s+NOT\s+EXISTS\b`)
	createIndexName   = regexp.MustCompile(`(?i)CREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"([^"]+)"|([a-z_][a-z0-9_]*))`)
	createIndexTable  = regexp.MustCompile(`(?is)\bCREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF\s+NOT\s+EXISTS\s+)?[^\s]+\s+ON\s+(?:ONLY\s+)?("?[a-z_][a-z0-9_.]*"?)`)
	dropIndexConc     = regexp.MustCompile(`(?i)\bDROP\s+INDEX\s+CONCURRENTLY\b`)
	dropIndexConcIf   = regexp.MustCompile(`(?i)\bDROP\s+INDEX\s+CONCURRENTLY\s+IF\s+EXISTS\b`)
	createTable       = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNLOGGED\s+|TEMP(?:ORARY)?\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?("?[a-z_][a-z0-9_.]*"?)`)
)

// stripComments removes SQL comments, so the rules look at code only.
func stripComments(sql string) string {
	return lineComment.ReplaceAllString(blockComment.ReplaceAllString(sql, " "), "")
}

func isNoTx(sql string) bool {
	first, _, _ := strings.Cut(strings.TrimLeft(sql, " \t\r\n\ufeff"), "\n")
	return strings.TrimSpace(first) == NoTransactionMarker
}

// LintMigration returns the structural problems of one migration file (none
// means it is fine). Migrate refuses a file with problems. The rules:
//
//   - CONCURRENTLY cannot run inside a transaction, so a file that uses it must
//     start with the "-- migrate:no-transaction" line.
//   - A no-transaction file holds exactly one statement, so a failure leaves
//     nothing half applied but its own invalid index (the runner drops it on
//     retry).
//
// LintNewIndexRule is the separate, stricter rule about when an index must be
// concurrent.
func LintMigration(name, sql string) []string {
	var out []string
	code := stripComments(sql)
	noTx := isNoTx(sql)
	if concurrently.MatchString(code) && !noTx {
		out = append(out, "uses CONCURRENTLY, so the first line must be \""+NoTransactionMarker+"\"")
	}
	if createIndexConc.MatchString(code) && !createIndexConcIf.MatchString(code) {
		out = append(out, "CREATE INDEX CONCURRENTLY must use IF NOT EXISTS (a retry after a failure must not fail)")
	}
	if dropIndexConc.MatchString(code) && !dropIndexConcIf.MatchString(code) {
		out = append(out, "DROP INDEX CONCURRENTLY must use IF EXISTS")
	}
	if noTx {
		stmts := 0
		for s := range strings.SplitSeq(code, ";") {
			if strings.TrimSpace(s) != "" {
				stmts++
			}
		}
		if stmts != 1 {
			out = append(out, "a no-transaction migration must hold exactly one statement")
		}
	}
	return out
}

// LintNewIndexRule is the stricter rule for migrations written after the
// baseline: every CREATE INDEX on a table the same file did not create must be
// CREATE INDEX CONCURRENTLY.
func LintNewIndexRule(name, sql string) []string {
	code := stripComments(sql)
	created := map[string]bool{}
	for _, m := range createTable.FindAllStringSubmatch(code, -1) {
		created[normIdent(m[1])] = true
	}
	var out []string
	for _, loc := range createIndexAny.FindAllStringIndex(code, -1) {
		stmt := code[loc[0]:]
		if end := strings.Index(stmt, ";"); end >= 0 {
			stmt = stmt[:end]
		}
		if createIndexConc.MatchString(stmt) {
			continue
		}
		m := createIndexTable.FindStringSubmatch(stmt)
		if m != nil && created[normIdent(m[1])] {
			continue
		}
		out = append(out, "CREATE INDEX on an existing table must be CREATE INDEX CONCURRENTLY (in a no-transaction migration): "+strings.Join(strings.Fields(stmt), " "))
	}
	return out
}

func normIdent(s string) string {
	s = strings.ToLower(strings.Trim(s, `"`))
	if _, after, ok := strings.Cut(s, "."); ok {
		return after
	}
	return s
}
