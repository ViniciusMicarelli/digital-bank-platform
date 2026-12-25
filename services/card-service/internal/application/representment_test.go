package application_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/card-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/card-service/internal/domain"
)

type fakeLedger struct {
	mu      sync.Mutex
	failErr error
	entries map[string]int64
	calls   int
}

func newFakeLedger() *fakeLedger {
	return &fakeLedger{entries: map[string]int64{}}
}

func (l *fakeLedger) PostDisputeLoss(_ context.Context, key string, amount money.Money, _ string, _ map[string]string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.failErr != nil {
		return "", l.failErr
	}
	if _, ok := l.entries[key]; !ok {
		l.entries[key] = amount.Minor()
	}
	return "entry-" + key, nil
}

func (l *fakeLedger) totalEntries() (int, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var sum int64
	for _, v := range l.entries {
		sum += v
	}
	return len(l.entries), sum
}

func TestDB49RepresentmentArbitrationPolicy2AndRecovery(t *testing.T) {
	e := setup(t)
	ledger := newFakeLedger()
	e.svc.SetLedger(ledger)

	_, d := e.issue(t)
	a, err := e.svc.Authorize(e.ctx, d.PAN, purchase(d, "100"))
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if _, err := e.svc.Clear(e.ctx, a.ID, nil); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	dp, err := e.svc.OpenDispute(e.ctx, uuid.Nil, a.ID, domain.DisputeNotReceived, 60_00, "nao recebi")
	if err != nil {
		t.Fatalf("OpenDispute: %v", err)
	}
	// Initial chargeback WON refunds 60_00 immediately.
	won, err := e.svc.DecideDispute(e.ctx, dp.ID, "analyst-1", true, "aceito")
	if err != nil || won.CaseStage != domain.StageChargebackDecided {
		t.Fatalf("DecideDispute: %+v %v", won, err)
	}
	if e.txs.balance[account] != 60_00 {
		t.Fatalf("balance after initial WON = %d, want 6000", e.txs.balance[account])
	}

	// Partial dispute leaves 40_00 refundable, and competing dispute is blocked.
	if _, err := e.svc.OpenDispute(e.ctx, uuid.Nil, a.ID, domain.DisputeDuplicate, 10_00, ""); reasonOf(err) != "DISPUTE_ALREADY_OPEN" {
		t.Fatalf("competing dispute during CHARGEBACK_DECIDED: %v", err)
	}

	// Representment with valid PDF + PNG evidence and idempotency checks.
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n")
	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	if _, _, err := e.svc.SubmitRepresentment(e.ctx, "api-gateway:analyst-2", "short", dp.ID, "analyst-2", "evidencia", nil); !errors.Is(err, application.ErrIdempotencyKeyRequired) {
		t.Fatalf("expected ErrIdempotencyKeyRequired, got %v", err)
	}

	rep, evs, err := e.svc.SubmitRepresentment(e.ctx, "api-gateway:analyst-2", "rep-key-0001", dp.ID, "analyst-2", "comprovante entregue", []domain.DisputeEvidenceInput{
		{Filename: "nota.pdf", MimeType: "application/pdf", Content: pdf},
		{Filename: "assinatura.png", Content: png},
	})
	if err != nil || rep.CaseStage != domain.StageRepresentment || len(evs) != 2 {
		t.Fatalf("SubmitRepresentment: %+v len(evs)=%d err=%v", rep, len(evs), err)
	}

	// Replay with identical key and body succeeds even after stage advanced; changed body conflicts.
	repReplay, evsReplay, err := e.svc.SubmitRepresentment(e.ctx, "api-gateway:analyst-2", "rep-key-0001", dp.ID, "analyst-2", "comprovante entregue", []domain.DisputeEvidenceInput{
		{Filename: "nota.pdf", Content: pdf},
		{Filename: "assinatura.png", Content: png},
	})
	if err != nil || repReplay.Version != rep.Version || len(evsReplay) != 2 {
		t.Fatalf("replay failed: %+v %v", repReplay, err)
	}
	if _, _, err := e.svc.SubmitRepresentment(e.ctx, "api-gateway:analyst-2", "rep-key-0001", dp.ID, "analyst-2", "motivo diferente", nil); !errors.Is(err, application.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	// Evidence listing pagination & cross-dispute isolation.
	page1, cursor, err := e.svc.ListDisputeEvidence(e.ctx, dp.ID, 1, "")
	if err != nil || len(page1) != 1 || cursor == "" {
		t.Fatalf("ListDisputeEvidence page1: len=%d cursor=%q err=%v", len(page1), cursor, err)
	}
	page2, cursor2, err := e.svc.ListDisputeEvidence(e.ctx, dp.ID, 1, cursor)
	if err != nil || len(page2) != 1 || cursor2 != "" {
		t.Fatalf("ListDisputeEvidence page2: len=%d cursor2=%q err=%v", len(page2), cursor2, err)
	}
	if _, _, err := e.svc.ListDisputeEvidence(e.ctx, uuid.New(), 10, cursor); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown dispute, got %v", err)
	}
	if _, err := e.svc.GetDisputeEvidence(e.ctx, uuid.New(), page1[0].ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for foreign dispute evidence, got %v", err)
	}

	// Escalate to arbitration.
	arb, err := e.svc.StartArbitration(e.ctx, "api-gateway:analyst-2", "arb-key-0001", dp.ID, "analyst-2", "escalado para bandeira")
	if err != nil || arb.CaseStage != domain.StageArbitration {
		t.Fatalf("StartArbitration: %+v %v", arb, err)
	}

	// SoD refusal must NOT consume the idempotency key.
	if _, err := e.svc.DecideArbitration(e.ctx, "api-gateway:analyst-1", "dec-key-0001", dp.ID, "analyst-1", false, "tentativa"); reasonOf(err) != "SEGREGATION_OF_DUTIES" {
		t.Fatalf("expected SEGREGATION_OF_DUTIES, got %v", err)
	}

	// Inject ledger outage on final LOST; decision commits with PENDING settlement, then RecoverOnce completes it.
	ledger.failErr = errors.New("ledger temporarily unavailable")
	fin, err := e.svc.DecideArbitration(e.ctx, "api-gateway:analyst-3", "dec-key-0001", dp.ID, "analyst-3", false, "bandeira negou")
	if err != nil || fin.CaseStage != domain.StageFinal || fin.FinalOutcome != domain.OutcomeLost {
		t.Fatalf("DecideArbitration: %+v %v", fin, err)
	}
	// Customer keeps their initial 60_00 refund under Policy 2.
	if e.txs.balance[account] != 60_00 {
		t.Fatalf("customer balance changed under Policy 2: %d", e.txs.balance[account])
	}
	if n, _ := ledger.totalEntries(); n != 0 {
		t.Fatalf("expected 0 ledger entries during outage, got %d", n)
	}

	// Recover after outage clears.
	ledger.failErr = nil
	now := time.Now().Add(time.Minute)
	e.svc.SetClock(func() time.Time { return now })
	e.svc.RecoverOnce(e.ctx, 10*time.Second)

	n, totalLoss := ledger.totalEntries()
	if n != 1 || totalLoss != 60_00 {
		t.Fatalf("after recovery: entries=%d totalLoss=%d, want 1 and 6000", n, totalLoss)
	}
	// Second recovery is a no-op.
	e.svc.RecoverOnce(e.ctx, 10*time.Second)
	if n2, _ := ledger.totalEntries(); n2 != 1 {
		t.Fatalf("expected idempotent recovery, got %d entries", n2)
	}
}

func TestDB49FinalWonNoSecondRefundAndConcurrency(t *testing.T) {
	e := setup(t)
	ledger := newFakeLedger()
	e.svc.SetLedger(ledger)

	_, d := e.issue(t)
	p := purchase(d, "80")
	p.Function = domain.Credit
	e.credit.balance[account] = 500_00
	a, _ := e.svc.Authorize(e.ctx, d.PAN, p)
	_, _ = e.svc.Clear(e.ctx, a.ID, nil)
	dp, _ := e.svc.OpenDispute(e.ctx, uuid.Nil, a.ID, domain.DisputeCancelled, 50_00, "cancelei")
	_, _ = e.svc.DecideDispute(e.ctx, dp.ID, "analyst-1", true, "aceito")
	if e.credit.refunds != 1 {
		t.Fatalf("credit refunds = %d, want 1", e.credit.refunds)
	}
	_, _, err := e.svc.SubmitRepresentment(e.ctx, "api-gateway:analyst-2", "rep-cred-0001", dp.ID, "analyst-2", "lojista contestou", nil)
	if err != nil {
		t.Fatalf("SubmitRepresentment: %v", err)
	}
	if _, err := e.svc.StartArbitration(e.ctx, "api-gateway:analyst-2", "arb-cred-0001", dp.ID, "analyst-2", "arbitragem"); err != nil {
		t.Fatalf("StartArbitration: %v", err)
	}

	// Concurrent identical DecideArbitration (final WON) with same idempotency key.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	outs := make([]domain.Dispute, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			outs[idx], errs[idx] = e.svc.DecideArbitration(e.ctx, "api-gateway:analyst-3", "dec-cred-0001", dp.ID, "analyst-3", true, "cliente venceu")
		}(i)
	}
	wg.Wait()
	for i := 0; i < 2; i++ {
		if errs[i] != nil || outs[i].FinalOutcome != domain.OutcomeWon {
			t.Fatalf("concurrent[%d]: %+v %v", i, outs[i], errs[i])
		}
	}
	// Never produces a second refund or bank loss entry.
	if e.credit.refunds != 1 {
		t.Fatalf("expected 1 credit refund after final WON, got %d", e.credit.refunds)
	}
	if n, _ := ledger.totalEntries(); n != 0 {
		t.Fatalf("expected 0 bank loss entries on final WON, got %d", n)
	}
}
