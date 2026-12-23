package application_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/ports"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/migrations"
)

// Races on a real Postgres (pgtest): the guarantees live in the database
// (advisory locks, the partial unique index), so a fake store would prove
// nothing. Run them repeatedly to look for flakes:
//
//	go test -race -count=50 -run 'Race' ./internal/application/
const (
	racers = 20
	// anaAfterSend: Ana's balance once sentPix is done (setup's 100 + the amount it tops up - the Pix).
	anaAfterSend = 100_00
)

func openAll(e env, transfers []uuid.UUID, keyOf func(i int) string) []error {
	errs := make([]error, len(transfers))
	var wg sync.WaitGroup
	for i, tr := range transfers {
		wg.Go(func() {
			_, errs[i] = e.svc.OpenContestation(e.ctx, keyOf(i), e.ana, tr, domain.ReasonScam, "golpe")
		})
	}
	wg.Wait()
	return errs
}

func countContestations(t *testing.T, e env, where string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM pix_contestations WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRaceMonthlyLimitHoldsUnderConcurrentOpenings(t *testing.T) {
	e := setup(t)
	rules := e.svc.ContestationRules()
	rules.MonthlyLimit = 3
	e.svc.SetContestationRules(rules)
	e.txs.balance[e.bruno] = 1_000_00
	var transfers []uuid.UUID
	for i := range racers {
		transfers = append(transfers, sentPix(t, e, fmt.Sprint("s", i), "10").ID)
	}
	errs := openAll(e, transfers, func(i int) string { return fmt.Sprint("c", i) })
	created, limited := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			created++
		case errors.Is(err, domain.ErrContestationLimit):
			limited++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if created != 3 || limited != racers-3 || countContestations(t, e, "true") != 3 {
		t.Fatalf("created %d, limited %d, rows %d; want 3, %d, 3", created, limited, countContestations(t, e, "true"), racers-3)
	}
}

func TestRaceRejectCooldownHoldsUnderConcurrentOpenings(t *testing.T) {
	e := setup(t)
	clock := &testClock{t: time.Now()}
	e.svc.SetClock(clock.now)
	rules := e.svc.ContestationRules()
	rules.MonthlyLimit = 1000
	rules.RejectCooldown = time.Hour
	e.svc.SetContestationRules(rules)
	e.txs.balance[e.bruno] = 100_00
	sent := sentPix(t, e, "s1", "10")
	first, err := e.svc.OpenContestation(e.ctx, "first", e.ana, sent.ID, domain.ReasonScam, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DecideContestation(e.ctx, first.ID, domain.DecisionReject, "legítimo", "analyst-1", ""); err != nil {
		t.Fatal(err)
	}

	same := make([]uuid.UUID, racers)
	for i := range same {
		same[i] = sent.ID
	}
	// Inside the cooldown nobody gets through.
	for i, err := range openAll(e, same, func(i int) string { return fmt.Sprint("in", i) }) {
		if !errors.Is(err, domain.ErrContestationRejected) {
			t.Errorf("opening %d inside the cooldown: %v", i, err)
		}
	}
	if n := countContestations(t, e, "transfer_id = $1", sent.ID); n != 1 {
		t.Fatalf("rows for the Pix inside the cooldown = %d, want 1", n)
	}
	// After it, exactly one wins and the rest find it active.
	clock.advance(time.Hour + time.Minute)
	created, active := 0, 0
	for _, err := range openAll(e, same, func(i int) string { return fmt.Sprint("out", i) }) {
		switch {
		case err == nil:
			created++
		case errors.Is(err, domain.ErrContestationActive):
			active++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if created != 1 || active != racers-1 || countContestations(t, e, "transfer_id = $1 AND status NOT IN ('REJECTED','EXPIRED')", sent.ID) != 1 {
		t.Fatalf("created %d, active %d; want 1, %d", created, active, racers-1)
	}
}

// decideRace has `racers` analysts decide one blocked contestation at once
// (decisions[i%len] each) against a ledger that refuses a second settlement.
func decideRace(t *testing.T, decisions ...domain.Decision) (e env, c domain.Contestation, errs []error) {
	t.Helper()
	e = setup(t)
	e.txs.strict = true
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 60_00
	c, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "golpe")
	if err != nil || c.Status != domain.ContestationBlocked {
		t.Fatalf("open = %+v, %v", c, err)
	}
	errs = make([]error, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Go(func() {
			d := decisions[i%len(decisions)]
			reason := ""
			if d == domain.DecisionReject {
				reason = "sem indício"
			}
			_, errs[i] = e.svc.DecideContestation(e.ctx, c.ID, d, reason, fmt.Sprint("analyst-", i), "")
		})
	}
	wg.Wait()
	e.svc.RecoverOnce(e.ctx, 0) // nothing may be left for the worker
	return e, c, errs
}

// A decision either wins, repeats the winner (idempotent, no error) or loses to
// a different one (CONTESTATION_DECIDED). Anything else, above all a ledger
// error that reaches the caller as RETRY_LATER, is a bug.
func checkDecisionAnswers(t *testing.T, errs []error) (losers int) {
	t.Helper()
	for i, err := range errs {
		switch {
		case err == nil:
		case errors.Is(err, domain.ErrContestationDecided):
			losers++
		default:
			t.Errorf("decision %d: unexpected error %v", i, err)
		}
	}
	return losers
}

func TestRaceConcurrentAcceptsHaveOneLedgerEffect(t *testing.T) {
	e, c, errs := decideRace(t, domain.DecisionAccept)
	if losers := checkDecisionAnswers(t, errs); losers != 0 {
		t.Fatalf("%d accepts were refused; the same decision is idempotent", losers)
	}
	got, err := e.svc.Contestation(e.ctx, c.ID)
	if err != nil || got.Status != domain.ContestationReturned || got.ReturnedAmount != 60_00 {
		t.Fatalf("contestation = %+v, %v", got, err)
	}
	if e.txs.completes != 1 || e.txs.compensat != 0 {
		t.Fatalf("ledger: %d completes, %d compensations; want 1, 0", e.txs.completes, e.txs.compensat)
	}
	if e.txs.balance[e.ana] != anaAfterSend+60_00 {
		t.Fatalf("payer balance = %d, want %d (what was blocked came back once)", e.txs.balance[e.ana], anaAfterSend+60_00)
	}
}

func TestRaceAcceptAgainstRejectHasOneLedgerEffect(t *testing.T) {
	e, c, errs := decideRace(t, domain.DecisionAccept, domain.DecisionReject)
	got, err := e.svc.Contestation(e.ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Every analyst who did not decide what won is told so; the others got 200.
	losers := checkDecisionAnswers(t, errs)
	if losers != racers/2 {
		t.Fatalf("%d analysts lost, want %d (the half that decided the other way)", losers, racers/2)
	}
	switch got.Status {
	case domain.ContestationReturned:
		if e.txs.completes != 1 || e.txs.compensat != 0 || e.txs.balance[e.ana] != anaAfterSend+60_00 || e.txs.balance[e.bruno] != 0 {
			t.Fatalf("accepted: completes %d, compensations %d, ana %d, bruno %d", e.txs.completes, e.txs.compensat, e.txs.balance[e.ana], e.txs.balance[e.bruno])
		}
	case domain.ContestationRejected:
		if e.txs.completes != 0 || e.txs.compensat != 1 || e.txs.balance[e.ana] != anaAfterSend || e.txs.balance[e.bruno] != 60_00 {
			t.Fatalf("rejected: completes %d, compensations %d, ana %d, bruno %d", e.txs.completes, e.txs.compensat, e.txs.balance[e.ana], e.txs.balance[e.bruno])
		}
	default:
		t.Fatalf("status = %s", got.Status)
	}
}

// The loser of a four-eyes race is told it lost, not that its approval is missing.
func TestRaceFourEyesLoserIsToldItLost(t *testing.T) {
	e := setup(t)
	e.txs.strict = true
	approvals := &fakeApprovals{}
	e.svc.SetApprovals(approvals)
	rules := e.svc.ContestationRules()
	rules.FourEyesAbove = 50_00
	e.svc.SetContestationRules(rules)
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 100_00
	c, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	if err != nil {
		t.Fatal(err)
	}
	approvals.grant(c.ID, domain.DecisionAccept, "ana-1", "ana-2")
	errs := make([]error, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Go(func() {
			if i%2 == 0 {
				_, errs[i] = e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "ana-1", "ana-2")
			} else {
				_, errs[i] = e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionReject, "não", "ana-1", "ana-2")
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		if i%2 == 0 && err != nil {
			t.Errorf("accept %d: %v", i, err)
		}
		if i%2 == 1 && !errors.Is(err, domain.ErrContestationDecided) && !errors.Is(err, domain.ErrApprovalRequired) {
			t.Errorf("reject %d: %v", i, err)
		}
	}
	if e.txs.completes != 1 || e.txs.compensat != 0 {
		t.Fatalf("ledger: %d completes, %d compensations; want 1, 0", e.txs.completes, e.txs.compensat)
	}
}

// RETRY_LATER is for a ledger that is really down: the decision stays recorded
// and the same request, repeated, finishes it once the ledger is back.
func TestDecisionWithTheLedgerDownIsFinishedByTheRetry(t *testing.T) {
	e := setup(t)
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 60_00
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	e.txs.mu.Lock()
	e.txs.completeErr = errors.New("ledger down")
	e.txs.mu.Unlock()
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "analyst-1", ""); err == nil {
		t.Fatal("decision succeeded with the ledger down")
	}
	e.txs.mu.Lock()
	e.txs.completeErr = nil
	e.txs.mu.Unlock()
	got, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "analyst-1", "")
	if err != nil || got.Status != domain.ContestationReturned {
		t.Fatalf("retry = %+v, %v", got, err)
	}
}

// Migration 0008 on legacy rows: the contestations that predate payer_customer_id.
func TestMigration0008BackfillsLegacyContestations(t *testing.T) {
	e := setup(t)
	rules := e.svc.ContestationRules()
	rules.MonthlyLimit = 100
	e.svc.SetContestationRules(rules)
	customer := e.accounts.holders[e.ana].CustomerID
	ana2 := uuid.New() // a second account of the same customer
	e.accounts.holders[ana2] = ports.Holder{Name: "Ana Silva", Document: "52998224725", Active: true, CustomerID: customer}
	e.txs.balance[e.bruno] = 1_000_00
	for i, from := range []uuid.UUID{e.ana, e.ana, ana2} {
		sent := sentPixFrom(t, e, from, fmt.Sprint("s", i), "10")
		if _, err := e.svc.OpenContestation(e.ctx, fmt.Sprint("c", i), from, sent.ID, domain.ReasonScam, ""); err != nil {
			t.Fatal(err)
		}
	}
	month := time.Date(time.Now().Year(), time.Now().Month(), 1, 0, 0, 0, 0, time.UTC)
	count := func() int {
		n, err := e.store.MonthlyContestationCount(e.ctx, e.ana, customer, month)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	nulls := func() int { return countContestations(t, e, "payer_customer_id IS NULL") }
	if before := count(); before != 3 || nulls() != 0 {
		t.Fatalf("before: count %d, nulls %d; want 3, 0", before, nulls())
	}

	// Legacy state: one of Ana's rows and the other account's only row lost the customer.
	if _, err := e.pool.Exec(e.ctx, `UPDATE pix_contestations SET payer_customer_id = NULL
		WHERE idempotency_key IN ('c0', 'c2')`); err != nil {
		t.Fatal(err)
	}
	if nulls() != 2 || count() != 2 { // c2 is invisible to Ana's account until it is backfilled
		t.Fatalf("legacy: nulls %d, count %d; want 2, 2", nulls(), count())
	}

	up, err := migrations.FS.ReadFile("0008_contestation_payer_customer_backfill.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // idempotent
		if _, err := e.pool.Exec(e.ctx, string(up)); err != nil {
			t.Fatal(err)
		}
	}
	// SQL alone fills what the table itself knows (c0 from c1); c2's account is for account-service.
	if nulls() != 1 || countContestations(t, e, "idempotency_key = 'c0' AND payer_customer_id = $1", customer) != 1 {
		t.Fatalf("after the migration: nulls %d, want 1 (the other account's row)", nulls())
	}
	if filled := e.svc.BackfillContestationCustomers(e.ctx); filled != 1 {
		t.Fatalf("backfill filled %d rows, want 1", filled)
	}
	if nulls() != 0 || count() != 3 {
		t.Fatalf("after the backfill: nulls %d, count %d; want 0, 3 (the same as before)", nulls(), count())
	}
}

func TestBacklogCountsParkedAndNearDeadline(t *testing.T) {
	e := setup(t)
	clock := &testClock{t: time.Now()}
	e.svc.SetClock(clock.now)
	e.txs.balance[e.bruno] = 100_00
	var ids []uuid.UUID
	for i := range 3 {
		sent := sentPix(t, e, fmt.Sprint("s", i), "10")
		c, err := e.svc.OpenContestation(e.ctx, fmt.Sprint("c", i), e.ana, sent.ID, domain.ReasonScam, "")
		if err != nil || c.Status != domain.ContestationBlocked {
			t.Fatalf("open %d = %+v, %v", i, c, err)
		}
		ids = append(ids, c.ID)
	}
	backlog := func() (int, int) {
		m, n, err := e.store.ContestationBacklog(e.ctx, clock.now(), application.NearDeadline)
		if err != nil {
			t.Fatal(err)
		}
		return m, n
	}
	if m, n := backlog(); m != 0 || n != 0 {
		t.Fatalf("fresh: manual %d, near %d", m, n)
	}
	clock.advance(7*24*time.Hour - 23*time.Hour) // 23 h left on all three
	if err := e.store.ParkContestation(e.ctx, ids[0], clock.now(), "INVALID_STATE: test"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DecideContestation(e.ctx, ids[1], domain.DecisionReject, "não", "analyst-1", ""); err != nil {
		t.Fatal(err)
	}
	// ids[0] is parked and still BLOCKED, ids[2] waits for a decision; ids[1] is decided.
	if m, n := backlog(); m != 1 || n != 2 {
		t.Fatalf("manual %d, near %d; want 1, 2", m, n)
	}
}
