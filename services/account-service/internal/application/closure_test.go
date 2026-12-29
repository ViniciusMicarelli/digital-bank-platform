package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/ports"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/migrations"
)

type fakeClosureProducts struct {
	blockers []ports.ClosureBlocker
	err      error
	calls    int
}

func (f *fakeClosureProducts) Blockers(_ context.Context, _ uuid.UUID) ([]ports.ClosureBlocker, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.blockers, nil
}

func TestClosureEligibilityAndBlockers(t *testing.T) {
	svc, ledger, _ := setup(t)
	ctx := context.Background()
	a := open(t, svc, "elig-1")

	products := &fakeClosureProducts{}
	svc.RequireClosureProducts(products)

	// Active account with zero balance and no product blockers is eligible.
	got, blockers, err := svc.ClosureEligibility(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != a.ID || len(blockers) != 0 {
		t.Fatalf("expected eligible account, got blockers=%+v", blockers)
	}

	// Non-zero balance + product blockers are all reported.
	ledger.balances[a.ID] = 1500
	products.blockers = []ports.ClosureBlocker{
		{Code: "SAVINGS", Count: 1, Minor: 2000, IDs: []string{"box-1"}},
		{Code: "UNPAID_INVOICE", Count: 1, Minor: 5000, IDs: []string{"inv-1"}, Reason: "OVERDUE"},
	}
	_, blockers, err = svc.ClosureEligibility(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(blockers) != 3 {
		t.Fatalf("expected 3 blockers, got %+v", blockers)
	}

	// Blocked account reports ACCOUNT_BLOCKED.
	ledger.balances[a.ID] = 0
	products.blockers = nil
	if _, err := svc.Block(ctx, a.ID, "judicial order"); err != nil {
		t.Fatal(err)
	}
	_, blockers, err = svc.ClosureEligibility(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(blockers) != 1 || blockers[0].Code != "ACCOUNT_BLOCKED" || blockers[0].Reason != "judicial order" {
		t.Fatalf("expected ACCOUNT_BLOCKED, got %+v", blockers)
	}
}

func TestCloseWithKeyIdempotencyAndBlockers(t *testing.T) {
	pool := pgtest.NewDB(t, migrations.FS, ".")
	ledger := &fakeLedger{created: map[uuid.UUID]int{}, balances: map[uuid.UUID]int64{}}
	c := &clock{}
	c.set("2026-03-10 10:00")
	store, err := pgstore.NewStore(pool, testKEK)
	if err != nil {
		t.Fatal(err)
	}
	svc := application.New(store, ledger, c.now)
	products := &fakeClosureProducts{}
	svc.RequireClosureProducts(products)

	ctx := context.Background()
	a := open(t, svc, "close-1")

	// Blocked by balance.
	ledger.balances[a.ID] = 500
	if _, err := svc.CloseWithKey(ctx, a.ID, "Pedido do cliente", "key-1"); !errors.Is(err, domain.ErrBalanceNotZero) {
		t.Fatalf("expected ErrBalanceNotZero, got %v", err)
	}

	// Blocked by products.
	ledger.balances[a.ID] = 0
	products.blockers = []ports.ClosureBlocker{{Code: "UNPAID_INVOICE", Count: 1, Minor: 1000}}
	if _, err := svc.CloseWithKey(ctx, a.ID, "Pedido do cliente", "key-1"); !errors.Is(err, domain.ErrClosureBlocked) {
		t.Fatalf("expected ErrClosureBlocked, got %v", err)
	}

	// Clear blockers and close with idempotency key.
	products.blockers = nil
	callsBefore := products.calls
	closed, err := svc.CloseWithKey(ctx, a.ID, "Pedido do cliente", "key-1")
	if err != nil {
		t.Fatal(err)
	}
	if closed.Status != domain.StatusClosed || closed.ClosureKey != "key-1" {
		t.Fatalf("unexpected closed account: %+v", closed)
	}

	// Outbox has exactly 2 events: account.opened and account.closed.
	var outboxCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE payload->>'type' = 'account.closed'`).Scan(&outboxCount); err != nil {
		t.Fatal(err)
	}
	if outboxCount != 1 {
		t.Fatalf("expected 1 account.closed event, got %d", outboxCount)
	}

	// Idempotent retry with same key and reason does not recheck products or emit a second event.
	retried, err := svc.CloseWithKey(ctx, a.ID, "Pedido do cliente", "key-1")
	if err != nil {
		t.Fatalf("idempotent retry failed: %v", err)
	}
	if retried.Status != domain.StatusClosed || products.calls != callsBefore+1 {
		t.Fatalf("unexpected retry result: %+v (calls=%d, before=%d)", retried, products.calls, callsBefore)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE payload->>'type' = 'account.closed'`).Scan(&outboxCount); err != nil {
		t.Fatal(err)
	}
	if outboxCount != 1 {
		t.Fatalf("expected still 1 account.closed event, got %d", outboxCount)
	}

	// Retry with different key or different reason returns ErrIdempotencyConflict.
	if _, err := svc.CloseWithKey(ctx, a.ID, "Pedido do cliente", "key-2"); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict for different key, got %v", err)
	}
	if _, err := svc.CloseWithKey(ctx, a.ID, "Outro motivo", "key-1"); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict for different reason, got %v", err)
	}

	// Close without key on already closed account returns ErrNotActive.
	if _, err := svc.Close(ctx, a.ID, "Pedido do cliente"); !errors.Is(err, domain.ErrNotActive) {
		t.Fatalf("expected ErrNotActive without key, got %v", err)
	}
}
