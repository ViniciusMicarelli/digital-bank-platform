package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A downstream error that slipped raw database text through must not reach the
// HTTP client: server errors get the fixed message.
func TestWriteGRPCErrorHidesDatabaseText(t *testing.T) {
	for _, code := range []codes.Code{codes.Unknown, codes.Internal} {
		w := httptest.NewRecorder()
		writeGRPCError(w, context.Background(), status.Error(code, `ERROR: Failing row contains (ana.secret@example.com, Ana Secreta) (SQLSTATE 23514)`))
		body := w.Body.String()
		if w.Code != 500 {
			t.Fatalf("%v: status = %d", code, w.Code)
		}
		for _, secret := range []string{"ana.secret", "Ana Secreta", "Failing row", "SQLSTATE"} {
			if strings.Contains(body, secret) {
				t.Fatalf("%v: response leaks %q: %s", code, secret, body)
			}
		}
	}
}
