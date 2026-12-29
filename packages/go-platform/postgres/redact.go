package postgres

import (
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
)

// RedactedError is a database error stripped of everything the server wrote
// about the data: Postgres puts column values in Detail ("Key (email)=(..)",
// "Failing row contains (..)"), which must never reach a log or a client. Only
// the SQLSTATE code and the constraint name (schema, not data) are kept.
type RedactedError struct{ Code, Constraint string }

func (e *RedactedError) Error() string {
	if e.Constraint != "" {
		return fmt.Sprintf("database error (SQLSTATE %s, constraint %s)", e.Code, e.Constraint)
	}
	return fmt.Sprintf("database error (SQLSTATE %s)", e.Code)
}

// Redact replaces any Postgres server error in err's chain with a
// RedactedError, so Detail, Message, Where and the rest of the server text are
// unreachable from the result (also through errors.As). Other errors, such as
// domain sentinels, pass through unchanged. IsUniqueViolation keeps working.
func Redact(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return &RedactedError{Code: pgErr.Code, Constraint: pgErr.ConstraintName}
	}
	return err
}
