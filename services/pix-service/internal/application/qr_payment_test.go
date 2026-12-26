package application_test

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/adapters/qrfetch"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
)

func dynamicCharge(t *testing.T, e env, amount money.Money) (domain.QRCode, string) {
	t.Helper()
	if _, err := e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com"); err != nil {
		t.Fatal(err)
	}
	e.qrSigner = application.NewQRSigner(bytes.Repeat([]byte{8}, 32), "")
	e.qrSigner.Location = serveQR(t, e, false) + "/pix/qr/v2"
	e.svc.SetQRSigner(e.qrSigner)
	e.svc.SetQRFetcher(qrfetch.New("http"))
	q, p, err := e.svc.CreateQRCode(e.ctx, e.bruno, "bruno@example.com", &amount, "Pedido DB55", true, true, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return q, p
}

func TestQRPaymentRequestBoundReplay(t *testing.T) {
	e := setup(t)
	q, p := dynamicCharge(t, e, brl("12.50"))
	paid, err := e.svc.PayQRCode(e.ctx, "db55-replay", e.ana, p, nil, "")
	if err != nil || paid.Status != domain.StatusCompleted {
		t.Fatalf("pay: %+v %v", paid, err)
	}
	// Exact retries do not need the dynamic endpoint, even after expiry.
	e.svc.SetQRFetcher(nil)
	if _, err := e.pool.Exec(e.ctx, `UPDATE qr_codes SET expires_at = now() - interval '1 second' WHERE txid=$1`, q.TxID); err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.PayQRCode(e.ctx, "db55-replay", e.ana, p, nil, "")
	if err != nil || again.ID != paid.ID {
		t.Fatalf("retry: %+v %v", again, err)
	}
	a := brl("1")
	for _, tc := range []struct {
		name        string
		from        uuid.UUID
		payload     string
		amount      *money.Money
		description string
	}{
		{"payer", e.bruno, p, nil, ""},
		{"payload", e.ana, p + "changed", nil, ""},
		{"amount", e.ana, p, &a, ""},
		{"description", e.ana, p, nil, "changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := e.svc.PayQRCode(e.ctx, "db55-replay", tc.from, tc.payload, tc.amount, tc.description); !errors.Is(err, domain.ErrIdempotencyConflict) {
				t.Fatalf("conflicting retry: %v", err)
			}
		})
	}
	if e.txs.balance[e.ana] != 8750 || e.txs.balance[e.bruno] != 1250 {
		t.Fatal("retry changed balances")
	}
	var events int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM outbox WHERE payload->>'type'='pix.transfer.completed' AND payload->'payload'->>'qr_txid'=$1`, q.TxID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("audit events=%d err=%v", events, err)
	}
}

func TestDynamicQRInsufficientFundsAndExpiry(t *testing.T) {
	e := setup(t)
	q, p := dynamicCharge(t, e, brl("150"))
	rejected, err := e.svc.PayQRCode(e.ctx, "db55-poor", e.ana, p, nil, "")
	if err != nil || rejected.FailureReason != "INSUFFICIENT_FUNDS" {
		t.Fatalf("insufficient funds: %+v %v", rejected, err)
	}
	stored, err := e.store.QRCode(e.ctx, q.TxID)
	if err != nil || stored.PaidTransferID != uuid.Nil {
		t.Fatalf("failed claim not released: %+v %v", stored, err)
	}
	if e.txs.balance[e.ana] != 10000 || e.txs.balance[e.bruno] != 0 {
		t.Fatal("failed payment moved money")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE qr_codes SET expires_at=now()-interval '1 second' WHERE txid=$1`, q.TxID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PayQRCode(e.ctx, "db55-expired", e.ana, p, nil, ""); !errors.Is(err, domain.ErrQRUnavailable) {
		t.Fatalf("expired payment: %v", err)
	}
	again, err := e.svc.PayQRCode(e.ctx, "db55-poor", e.ana, p, nil, "")
	if err != nil || again.ID != rejected.ID {
		t.Fatalf("failed retry: %+v %v", again, err)
	}
}

func TestDynamicQRConcurrentPayment(t *testing.T) {
	for _, sameKey := range []bool{false, true} {
		t.Run(fmt.Sprintf("same_key_%t", sameKey), func(t *testing.T) {
			e := setup(t)
			q, p := dynamicCharge(t, e, brl("10"))
			const n = 24
			type result struct {
				transfer domain.Transfer
				err      error
			}
			results := make(chan result, n)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range n {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					key := fmt.Sprintf("db55-race-%d", i)
					if sameKey {
						key = "db55-race-shared"
					}
					tr, err := e.svc.PayQRCode(e.ctx, key, e.ana, p, nil, "")
					results <- result{tr, err}
				}(i)
			}
			close(start)
			wg.Wait()
			close(results)
			completed := map[uuid.UUID]bool{}
			for r := range results {
				if r.err != nil && !errors.Is(r.err, domain.ErrQRUnavailable) && !(sameKey && errors.Is(r.err, domain.ErrBusy)) {
					t.Fatalf("unexpected: %+v %v", r.transfer, r.err)
				}
				if r.err == nil && r.transfer.Status == domain.StatusCompleted {
					completed[r.transfer.ID] = true
				}
				if r.err == nil && r.transfer.Status != domain.StatusCompleted && r.transfer.FailureReason != "QR_CODE_UNAVAILABLE" {
					t.Fatalf("unexpected result: %+v", r.transfer)
				}
			}
			if len(completed) != 1 || e.txs.balance[e.ana] != 9000 || e.txs.balance[e.bruno] != 1000 {
				t.Fatalf("completed=%v balances=%v", completed, e.txs.balance)
			}
			stored, err := e.store.QRCode(e.ctx, q.TxID)
			if err != nil || !completed[stored.PaidTransferID] {
				t.Fatalf("claim: %+v %v", stored, err)
			}
			if _, err := e.svc.PayQRCode(e.ctx, "db55-new-payment", e.ana, p, nil, ""); !errors.Is(err, domain.ErrQRUnavailable) {
				t.Fatalf("paid code: %v", err)
			}
		})
	}
}

func TestQRRecoveryClaimsBeforeMoneyMoves(t *testing.T) {
	for _, mode := range []string{"unclaimed", "claimed_before_expiry", "already_paid", "expired"} {
		t.Run(mode, func(t *testing.T) {
			e := setup(t)
			amount := brl("10")
			q, _ := dynamicCharge(t, e, amount)
			tr, err := domain.NewOutgoing("db55-recover", e.ana, q.Key, domain.Party{Name: "Bruno"}, e.bruno, amount, "", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			tr.QRTxID = q.TxID
			if _, _, err := e.store.CreateTransfer(e.ctx, tr); err != nil {
				t.Fatal(err)
			}
			if mode == "claimed_before_expiry" {
				if err := e.store.ClaimQRCode(e.ctx, q.TxID, tr.ID); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "already_paid" {
				if err := e.store.ClaimQRCode(e.ctx, q.TxID, uuid.New()); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "expired" || mode == "claimed_before_expiry" {
				if _, err := e.pool.Exec(e.ctx, `UPDATE qr_codes SET expires_at=now()-interval '1 second' WHERE txid=$1`, q.TxID); err != nil {
					t.Fatal(err)
				}
			}
			if n := e.svc.RecoverOnce(e.ctx, 0); n != 1 {
				t.Fatalf("recovered %d", n)
			}
			got, err := e.store.Transfer(e.ctx, tr.ID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "already_paid" || mode == "expired" {
				if got.Status != domain.StatusRejected || got.FailureReason != "QR_CODE_UNAVAILABLE" || e.txs.balance[e.ana] != 10000 {
					t.Fatalf("recovery paid unavailable charge: %+v balances=%v", got, e.txs.balance)
				}
			} else {
				if got.Status != domain.StatusCompleted || e.txs.balance[e.ana] != 9000 || e.txs.balance[e.bruno] != 1000 {
					t.Fatalf("recovery: %+v balances=%v", got, e.txs.balance)
				}
				stored, err := e.store.QRCode(e.ctx, q.TxID)
				if err != nil || stored.PaidTransferID != tr.ID {
					t.Fatalf("recovery claim: %+v %v", stored, err)
				}
			}
		})
	}
}

func TestDynamicQRRejectsInvalidAmount(t *testing.T) {
	e := setup(t)
	dynamicCharge(t, e, brl("1"))
	for _, m := range []money.Money{brl("0"), brl("-1"), money.MustParse("1", money.USD)} {
		if _, _, err := e.svc.CreateQRCode(e.ctx, e.bruno, "bruno@example.com", &m, "", true, true, time.Minute); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Fatalf("amount %v: %v", m, err)
		}
	}
}

func TestQRLegacyReplayFailsClosed(t *testing.T) {
	e := setup(t)
	amount := brl("10")
	q, p := dynamicCharge(t, e, amount)
	tr, err := domain.NewOutgoing("db55-legacy", e.ana, q.Key, domain.Party{Name: "Bruno"}, e.bruno, amount, "Pedido DB55", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tr.QRTxID = q.TxID // Pre-migration rows have no saved request digest.
	if _, _, err := e.store.CreateTransfer(e.ctx, tr); err != nil {
		t.Fatal(err)
	}
	paid, err := e.svc.Process(e.ctx, tr.ID)
	if err != nil || paid.Status != domain.StatusCompleted {
		t.Fatalf("legacy recovery: %+v %v", paid, err)
	}
	if _, err := e.svc.PayQRCode(e.ctx, tr.IdempotencyKey, e.ana, p, nil, ""); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("unverifiable legacy replay: %v", err)
	}
	if e.txs.balance[e.ana] != 9000 || e.txs.balance[e.bruno] != 1000 {
		t.Fatal("legacy replay moved money")
	}
}
