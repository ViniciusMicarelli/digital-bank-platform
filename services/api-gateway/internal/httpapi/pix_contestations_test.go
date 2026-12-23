package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The monthly contestation limit is a rate limit, not a server failure.
func TestResourceExhaustedIs429(t *testing.T) {
	w := httptest.NewRecorder()
	writeGRPCError(w, context.Background(), status.Error(codes.ResourceExhausted, "limit"))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestContestationTextIsBounded(t *testing.T) {
	a := &API{}
	long := strings.Repeat("ã", maxContestationText+1)

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"reason":"scam","description":"`+long+`"}`))
	r.Header.Set("Idempotency-Key", "key-12345678")
	w := httptest.NewRecorder()
	a.openContestation(w, r, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "DESCRIPTION_TOO_LONG") {
		t.Fatalf("open: %d %s", w.Code, w.Body)
	}
}

// Setting a monthly deposit needs an Idempotency-Key (ADR-0016); removing it does not need one.
func TestSetScheduleNeedsAnIdempotencyKey(t *testing.T) {
	a := &API{}
	r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"amount":"150.00","day":5}`))
	w := httptest.NewRecorder()
	a.setSchedule(w, r, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "IDEMPOTENCY_KEY_REQUIRED") {
		t.Fatalf("put without a key: %d %s", w.Code, w.Body)
	}
	r = httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"amount":"150.00","day":5}`))
	r.Header.Set("Idempotency-Key", "short")
	w = httptest.NewRecorder()
	a.setSchedule(w, r, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("put with a bad key: %d", w.Code)
	}
}
