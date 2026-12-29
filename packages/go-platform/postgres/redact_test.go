package postgres

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRedactDropsServerTextAndKeepsUniqueCheck(t *testing.T) {
	raw := fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505", ConstraintName: "k", Message: "duplicate key", Detail: "Key (email)=(ana@example.com) already exists."})
	got := Redact(raw)
	if strings.Contains(got.Error(), "ana@example.com") || strings.Contains(got.Error(), "duplicate key") {
		t.Fatalf("leaks: %v", got)
	}
	var pgErr *pgconn.PgError
	if errors.As(got, &pgErr) {
		t.Fatal("server error still reachable")
	}
	if !IsUniqueViolation(got, "k") || IsUniqueViolation(got, "other") {
		t.Fatal("unique check broken by redaction")
	}
	plain := errors.New("plain")
	if Redact(plain) != plain || Redact(nil) != nil {
		t.Fatal("non-database errors must pass through")
	}
}
