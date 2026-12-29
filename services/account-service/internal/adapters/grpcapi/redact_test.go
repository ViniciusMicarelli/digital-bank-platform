package grpcapi

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A raw Postgres error carries column values in Detail. Whatever the store or
// application wraps it in, the client gets only a generic internal error.
func TestToStatusHidesRawDatabaseErrors(t *testing.T) {
	raw := &pgconn.PgError{
		Severity: "ERROR", Code: "23514", Message: "new row for relation violates check constraint",
		Detail: "Failing row contains (ana.secret@example.com, Ana Secreta, 52998224725).",
	}
	for name, err := range map[string]error{
		"raw":     raw,
		"wrapped": fmt.Errorf("insert: %w", raw),
	} {
		st := status.Convert(toStatus(err))
		if st.Code() != codes.Internal {
			t.Fatalf("%s: code = %v", name, st.Code())
		}
		for _, secret := range []string{"ana.secret", "Ana Secreta", "52998224725", "Failing row", "check constraint"} {
			if strings.Contains(st.Message(), secret) || strings.Contains(fmt.Sprint(st.Details()), secret) {
				t.Fatalf("%s: client message leaks %q: %q", name, secret, st.Message())
			}
		}
	}
}
