package application_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/payment-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/payment-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/payment-service/internal/ports"
	"github.com/google/uuid"
)

type unavailableRegistry struct{ calls atomic.Int32 }

func (r *unavailableRegistry) Lookup(context.Context, domain.Boleto) (domain.Payee, error) {
	r.calls.Add(1)
	return domain.Payee{}, errors.New("registry unavailable")
}

func TestDurableReplayWithoutRegistry(t *testing.T) {
	for _, state := range []string{"paid", "scheduled", "cancelled", "inflight", "rejected", "failed"} {
		t.Run(state, func(t *testing.T) {
			e := setup(t)
			behavior := ""
			if state == "failed" {
				behavior = "REJECT"
			}
			if state == "rejected" {
				e.txs.balance[e.account] = 0
			}
			line := e.boleto(t, 10000, date(2026, 11, 25), behavior)
			schedule := time.Time{}
			if state == "scheduled" || state == "cancelled" {
				schedule = date(2026, 11, 20)
			}
			if state == "inflight" {
				e.txs.down = true
			}
			original, err := e.svc.Pay(e.ctx, "durable", e.account, line, 0, schedule)
			if state != "inflight" && err != nil {
				t.Fatal(err)
			}
			if state == "inflight" && err == nil {
				t.Fatal("expected downstream outage")
			}
			if state == "cancelled" {
				original, err = e.svc.Cancel(e.ctx, original.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
			beforeBalance := e.txs.balance[e.account]
			beforeTxs := len(e.txs.byKey)
			registry := &unavailableRegistry{}
			svc := application.New(e.store, registry, nil, e.txs, slog.New(slog.NewTextHandler(io.Discard, nil)))
			// Retry well after both creation and schedule dates, including São Paulo midnight.
			svc.SetClock(func() time.Time { return date(2026, 11, 23).Add(2 * time.Hour) })
			var wg sync.WaitGroup
			for range 20 {
				wg.Go(func() {
					replay, err := svc.Pay(e.ctx, "durable", e.account, line, 10000, schedule)
					if err != nil || replay.ID != original.ID || replay.Status != original.Status || replay.TransactionID != original.TransactionID || replay.Nominal != original.Nominal {
						t.Errorf("replay: %+v, %v; original %+v", replay, err, original)
					}
				})
			}
			wg.Wait()
			if registry.calls.Load() != 0 || e.txs.balance[e.account] != beforeBalance || len(e.txs.byKey) != beforeTxs {
				t.Fatal("replay invoked dependencies or moved money")
			}
			// Account, barcode and explicit date are all part of request identity.
			otherLine := e.boleto(t, 10000, date(2026, 11, 26), "")
			for _, c := range []struct {
				account uuid.UUID
				line    string
				when    time.Time
			}{
				{uuid.New(), line, schedule}, {e.account, otherLine, schedule}, {e.account, line, date(2026, 11, 24)},
			} {
				if _, err := svc.Pay(e.ctx, "durable", c.account, c.line, 0, c.when); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("conflict: %v", err)
				}
			}
			if !schedule.IsZero() {
				if _, err := svc.Pay(e.ctx, "durable", e.account, line, 0, time.Time{}); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("omitted schedule: %v", err)
				}
			}
			if registry.calls.Load() != 0 {
				t.Fatal("conflicts consulted registry")
			}
			payments, err := e.store.Payments(e.ctx, e.account, 100)
			if err != nil || len(payments) != 1 {
				t.Fatalf("payments=%v error=%v", payments, err)
			}
		})
	}
}

type lookupFailureStore struct{ ports.Store }

func (lookupFailureStore) PaymentByKey(context.Context, string) (domain.Payment, error) {
	return domain.Payment{}, errors.New("database unavailable")
}

func TestReplayLookupFailureDoesNotCallRegistry(t *testing.T) {
	e := setup(t)
	line := e.boleto(t, 10000, date(2026, 11, 25), "")
	registry := &unavailableRegistry{}
	svc := application.New(lookupFailureStore{e.store}, registry, nil, e.txs, slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.SetClock(func() time.Time { return e.now })
	if _, err := svc.Pay(e.ctx, "new", e.account, line, 0, time.Time{}); err == nil {
		t.Fatal("expected database error")
	}
	if registry.calls.Load() != 0 {
		t.Fatal("lookup failure must fail closed")
	}
}

func TestOpenAmountReplayAndNewRequestOutage(t *testing.T) {
	e := setup(t)
	line := e.boleto(t, 0, time.Time{}, "")
	original, err := e.svc.Pay(e.ctx, "open", e.account, line, 5000, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	registry := &unavailableRegistry{}
	svc := application.New(e.store, registry, nil, e.txs, slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.SetClock(func() time.Time { return e.now.Add(48 * time.Hour) })
	if p, err := svc.Pay(e.ctx, "open", e.account, line, 5000, time.Time{}); err != nil || p.ID != original.ID {
		t.Fatalf("replay: %v %v", p, err)
	}
	if _, err := svc.Pay(e.ctx, "open", e.account, line, 5001, time.Time{}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("changed amount: %v", err)
	}
	if registry.calls.Load() != 0 {
		t.Fatal("replays called registry")
	}
	fresh := e.boleto(t, 1000, date(2026, 11, 25), "")
	if _, err := svc.Pay(e.ctx, "fresh", e.account, fresh, 0, time.Time{}); err == nil {
		t.Fatal("expected outage")
	}
	if registry.calls.Load() != 1 {
		t.Fatal("fresh request must quote")
	}
	if _, err := e.store.PaymentByKey(e.ctx, "fresh"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("failed quote persisted: %v", err)
	}
	if _, err := e.svc.Pay(e.ctx, "fresh", e.account, fresh, 0, time.Time{}); err != nil {
		t.Fatalf("key should be reusable after failed quote: %v", err)
	}
}
