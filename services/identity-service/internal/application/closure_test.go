package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/domain"
)

func TestCloseCustomerRevokesSessionsAndBlocksAuth(t *testing.T) {
	svc, pool, _ := setup(t)
	ctx := context.Background()

	id, err := svc.Register(ctx, "closure@example.com", password, "Ana Souza")
	if err != nil {
		t.Fatal(err)
	}
	_, s1, err := svc.Login(ctx, "closure@example.com", password, "", domain.Device{UserAgent: "Phone", IP: "10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	_, s2, err := svc.Login(ctx, "closure@example.com", password, "", domain.Device{UserAgent: "Laptop", IP: "10.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.CloseCustomer(ctx, id); err != nil {
		t.Fatal(err)
	}
	// Idempotent second call succeeds.
	if err := svc.CloseCustomer(ctx, id); err != nil {
		t.Fatalf("second CloseCustomer failed: %v", err)
	}

	var endedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE payload->>'type' = 'identity.session.ended'`).Scan(&endedCount); err != nil {
		t.Fatal(err)
	}
	if endedCount != 2 {
		t.Fatalf("expected 2 identity.session.ended events, got %d", endedCount)
	}
	if list, err := svc.Sessions(ctx, id); err != nil || len(list) != 0 {
		t.Fatalf("expected 0 active sessions, got %+v, err=%v", list, err)
	}
	if _, err := svc.Refresh(ctx, s1.RefreshToken, ""); !errors.Is(err, domain.ErrRefreshReused) {
		t.Fatalf("refresh 1 after closure: got %v, want ErrAccountClosed", err)
	}
	if _, err := svc.Refresh(ctx, s2.RefreshToken, ""); !errors.Is(err, domain.ErrRefreshReused) {
		t.Fatalf("refresh 2 after closure: got %v, want ErrAccountClosed", err)
	}
	if _, _, err := svc.Login(ctx, "closure@example.com", password, "", domain.Device{UserAgent: "Web", IP: "10.0.0.3"}); !errors.Is(err, domain.ErrAccountClosed) {
		t.Fatalf("login after closure: got %v, want ErrAccountClosed", err)
	}
	if _, _, err := svc.StepUp(ctx, id, password, ""); !errors.Is(err, domain.ErrAccountClosed) {
		t.Fatalf("step-up after closure: got %v, want ErrAccountClosed", err)
	}

}

func TestHandleAccountClosedEventIdempotent(t *testing.T) {
	svc, pool, _ := setup(t)
	ctx := context.Background()

	id, err := svc.Register(ctx, "event-closure@example.com", password, "Bruno Lima")
	if err != nil {
		t.Fatal(err)
	}
	_, pair, err := svc.Login(ctx, "event-closure@example.com", password, "", domain.Device{UserAgent: "Phone", IP: "10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}

	payload, _ := json.Marshal(map[string]string{"customer_id": id.String()})
	ev := outbox.Event{
		ID:      "evt-close-1",
		Type:    "account.closed",
		Payload: payload,
	}
	store, err := pgstore.NewStore(pool, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.HandleAccountEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	// Duplicate delivery must be ignored by inbox and not fail.
	if err := store.HandleAccountEvent(ctx, ev); err != nil {
		t.Fatalf("duplicate event failed: %v", err)
	}

	if _, err := svc.Refresh(ctx, pair.RefreshToken, ""); !errors.Is(err, domain.ErrRefreshReused) {
		t.Fatalf("refresh after account.closed event: got %v, want ErrAccountClosed", err)
	}
	if _, _, err := svc.Login(ctx, "event-closure@example.com", password, "", domain.Device{UserAgent: "Phone", IP: "10.0.0.1"}); !errors.Is(err, domain.ErrAccountClosed) {
		t.Fatalf("login after account.closed event: got %v, want ErrAccountClosed", err)
	}
}
