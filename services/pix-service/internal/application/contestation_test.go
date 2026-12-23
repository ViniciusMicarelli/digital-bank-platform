package application_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/ports"
)

// fakeApprovals stands for the back office: the approvals it holds are the only
// proof of a second analyst.
type fakeApprovals struct {
	mu    sync.Mutex
	byKey map[string]ports.ContestationApproval
	calls int
}

func (f *fakeApprovals) grant(c uuid.UUID, d domain.Decision, requestedBy, approvedBy string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byKey == nil {
		f.byKey = map[string]ports.ContestationApproval{}
	}
	f.byKey[c.String()+string(d)] = ports.ContestationApproval{RequestedBy: requestedBy, ApprovedBy: approvedBy}
}

func (f *fakeApprovals) ContestationApproval(_ context.Context, c uuid.UUID, d domain.Decision) (ports.ContestationApproval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if a, ok := f.byKey[c.String()+string(d)]; ok {
		return a, nil
	}
	return ports.ContestationApproval{}, domain.ErrApprovalRequired
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// sentPix has Ana send `amount` to Bruno (same bank) and returns the transfer.
func sentPix(t *testing.T, e env, key, amount string) domain.Transfer {
	t.Helper()
	return sentPixFrom(t, e, e.ana, key, amount)
}

func sentPixFrom(t *testing.T, e env, from uuid.UUID, key, amount string) domain.Transfer {
	t.Helper()
	if _, err := e.store.KeyByValue(e.ctx, "bruno@example.com"); err != nil {
		_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	}
	e.txs.balance[from] += brl(amount).Minor()
	tr, err := e.svc.Send(e.ctx, key, from, "bruno@example.com", brl(amount), "pix")
	if err != nil || tr.Status != domain.StatusCompleted {
		t.Fatalf("send = %+v, %v", tr, err)
	}
	return tr
}

func (e env) incomingOf(t *testing.T, sent domain.Transfer) domain.Transfer {
	t.Helper()
	in, err := e.store.TransferByKey(e.ctx, "in-internal:"+sent.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func TestContestationBlocksOnlyWhatTheReceiverStillHas(t *testing.T) {
	e := setup(t)
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 30_00 // spent 70 already

	c, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "golpe")
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != domain.ContestationBlocked || c.BlockedAmount != 30_00 || c.UnrecoverableAmount != 70_00 {
		t.Fatalf("contestation = %+v", c)
	}
	if e.txs.balance[e.bruno] != 0 {
		t.Fatalf("bruno has %d after the block, want 0 and never negative", e.txs.balance[e.bruno])
	}
	// The block uses the room of the incoming Pix, so a refund cannot take it twice.
	if in := e.incomingOf(t, sent); in.Refunded != 30_00 {
		t.Fatalf("incoming refunded (reserved) = %d, want 30,00", in.Refunded)
	}
}

func TestContestationNothingLeftIsNotRecoverable(t *testing.T) {
	e := setup(t)
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 0
	c, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonAccountTakeover, "")
	if err != nil || c.Status != domain.ContestationNotRecoverable || c.BlockedAmount != 0 || c.UnrecoverableAmount != 100_00 {
		t.Fatalf("contestation = %+v, %v", c, err)
	}
}

func TestContestationRules(t *testing.T) {
	e := setup(t)
	clock := &testClock{t: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)}
	e.svc.SetClock(clock.now)
	sent := sentPix(t, e, "s1", "10")
	e.txs.balance[e.bruno] = 10_00

	if _, err := e.svc.OpenContestation(e.ctx, "x", e.bruno, e.incomingOf(t, sent).ID, domain.ReasonScam, ""); !errors.Is(err, domain.ErrNotContestable) {
		t.Fatalf("receiver contesting err = %v", err)
	}
	if _, err := e.svc.OpenContestation(e.ctx, "x", e.bruno, sent.ID, domain.ReasonScam, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("someone else contesting err = %v", err)
	}
	if _, err := e.svc.OpenContestation(e.ctx, "x", e.ana, sent.ID, "OTHER", ""); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("bad reason err = %v", err)
	}
	c, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "golpe")
	if err != nil {
		t.Fatal(err)
	}
	// Same key, same body: same contestation. Different body: conflict.
	if again, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "golpe"); err != nil || again.ID != c.ID {
		t.Fatalf("replay = %+v, %v", again, err)
	}
	if _, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonAccountTakeover, "golpe"); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("same key, other body err = %v", err)
	}
	// One active contestation per Pix.
	if _, err := e.svc.OpenContestation(e.ctx, "c2", e.ana, sent.ID, domain.ReasonScam, "golpe"); !errors.Is(err, domain.ErrContestationActive) {
		t.Fatalf("second contestation err = %v", err)
	}
	// A rejected one was reviewed by analysts: the same Pix is not contested again.
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionReject, "sem indício", "ana.analyst", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.OpenContestation(e.ctx, "c3", e.ana, sent.ID, domain.ReasonScam, "golpe"); !errors.Is(err, domain.ErrContestationRejected) {
		t.Fatalf("after reject err = %v", err)
	}
	// The window closes.
	old := sentPix(t, e, "s-old", "5")
	if _, err := e.pool.Exec(e.ctx, `UPDATE pix_transfers SET created_at = now() - interval '81 days' WHERE id = $1`, old.ID); err != nil {
		t.Fatal(err)
	}
	clock.t = time.Now()
	if _, err := e.svc.OpenContestation(e.ctx, "c4", e.ana, old.ID, domain.ReasonScam, ""); !errors.Is(err, domain.ErrContestationWindow) {
		t.Fatalf("late contestation err = %v", err)
	}
}

func TestContestationMonthlyLimit(t *testing.T) {
	e := setup(t)
	rules := e.svc.ContestationRules()
	rules.MonthlyLimit = 2
	e.svc.SetContestationRules(rules)
	for i := range 3 {
		sent := sentPix(t, e, fmt.Sprint("s", i), "10")
		_, err := e.svc.OpenContestation(e.ctx, fmt.Sprint("c", i), e.ana, sent.ID, domain.ReasonScam, "")
		if i < 2 && err != nil || i == 2 && !errors.Is(err, domain.ErrContestationLimit) {
			t.Fatalf("contestation %d err = %v", i, err)
		}
	}
}

func TestAcceptReturnsTheBlockedAmountExactlyOnce(t *testing.T) {
	e := setup(t)
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 60_00
	balanceAna := e.txs.balance[e.ana]
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "golpe")

	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			by := fmt.Sprint("analyst-", i)
			_, _ = e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", by, "")
		})
	}
	wg.Wait()
	got, err := e.svc.Contestation(e.ctx, c.ID)
	if err != nil || got.Status != domain.ContestationReturned || got.ReturnedAmount != 60_00 {
		t.Fatalf("contestation = %+v, %v", got, err)
	}
	if e.txs.balance[e.ana] != balanceAna+60_00 {
		t.Fatalf("payer got %d back, want 60,00", e.txs.balance[e.ana]-balanceAna)
	}
	var returns int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM pix_transfers WHERE idempotency_key LIKE 'med-return:%' OR idempotency_key LIKE 'in-internal:%' AND refund_of IS NOT NULL`).Scan(&returns)
	if returns != 2 { // the receiver's refund and the payer's mirror
		t.Fatalf("return transfers = %d, want 2 (refund + mirror)", returns)
	}
	// A retry after the fact changes nothing, a different decision is refused.
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "analyst-0", ""); err != nil {
		t.Fatalf("retry err = %v", err)
	}
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionReject, "tarde", "analyst-9", ""); !errors.Is(err, domain.ErrContestationDecided) {
		t.Fatalf("reject after accept err = %v", err)
	}
	if e.txs.balance[e.ana] != balanceAna+60_00 {
		t.Fatalf("payer balance moved again: %d", e.txs.balance[e.ana])
	}
}

func TestRejectAndExpireReleaseTheWholeHoldOnce(t *testing.T) {
	for _, tc := range []string{"reject", "expire"} {
		t.Run(tc, func(t *testing.T) {
			e := setup(t)
			clock := &testClock{t: time.Now()}
			e.svc.SetClock(clock.now)
			sent := sentPix(t, e, "s1", "100")
			e.txs.balance[e.bruno] = 80_00
			c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
			if e.txs.balance[e.bruno] != 0 {
				t.Fatal("block did not take the money")
			}
			if tc == "reject" {
				if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionReject, "", "a", ""); !errors.Is(err, domain.ErrInvalidArgument) {
					t.Fatalf("reject without reason err = %v", err)
				}
				if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionReject, "sem indício", "a", ""); err != nil {
					t.Fatal(err)
				}
			} else {
				clock.advance(8 * 24 * time.Hour)
				if n := e.svc.RecoverOnce(e.ctx, 0); n == 0 {
					t.Fatal("recovery worker did not pick the overdue contestation")
				}
			}
			got, _ := e.svc.Contestation(e.ctx, c.ID)
			want := domain.ContestationRejected
			if tc == "expire" {
				want = domain.ContestationExpired
			}
			if got.Status != want || e.txs.balance[e.bruno] != 80_00 {
				t.Fatalf("status %s, bruno %d, want %s and 80,00 back", got.Status, e.txs.balance[e.bruno], want)
			}
			if in := e.incomingOf(t, sent); in.Refunded != 0 {
				t.Fatalf("reserved room not released: %d", in.Refunded)
			}
			e.svc.RecoverOnce(e.ctx, 0)
			if e.txs.balance[e.bruno] != 80_00 {
				t.Fatalf("released twice: %d", e.txs.balance[e.bruno])
			}
		})
	}
}

func TestDecisionAfterTheDeadlineReleasesInstead(t *testing.T) {
	e := setup(t)
	clock := &testClock{t: time.Now()}
	e.svc.SetClock(clock.now)
	sent := sentPix(t, e, "s1", "50")
	e.txs.balance[e.bruno] = 50_00
	anaBefore := e.txs.balance[e.ana]
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	clock.advance(7 * 24 * time.Hour) // exactly at the deadline: expiration wins
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "a", ""); !errors.Is(err, domain.ErrContestationExpired) {
		t.Fatalf("late accept err = %v", err)
	}
	got, _ := e.svc.Contestation(e.ctx, c.ID)
	if got.Status != domain.ContestationExpired || e.txs.balance[e.bruno] != 50_00 || e.txs.balance[e.ana] != anaBefore {
		t.Fatalf("status %s bruno %d ana %d", got.Status, e.txs.balance[e.bruno], e.txs.balance[e.ana])
	}
}

func TestFourEyesAboveTheThreshold(t *testing.T) {
	e := setup(t)
	approvals := &fakeApprovals{}
	e.svc.SetApprovals(approvals)
	sent := sentPix(t, e, "s1", "10000.01")
	e.txs.balance[e.bruno] = 10_000_01
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	approvals.grant(c.ID, domain.DecisionAccept, "a", "b")
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "a", ""); !errors.Is(err, domain.ErrSameAnalyst) {
		t.Fatalf("one analyst err = %v", err)
	}
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "a", "a"); !errors.Is(err, domain.ErrSameAnalyst) {
		t.Fatalf("same analyst twice err = %v", err)
	}
	got, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "a", "b")
	if err != nil || got.Status != domain.ContestationReturned || got.ApprovedBy != "b" {
		t.Fatalf("contestation = %+v, %v", got, err)
	}
}

func TestInterruptedContestationIsFinishedByTheWorker(t *testing.T) {
	e := setup(t)
	sent := sentPix(t, e, "s1", "40")
	e.txs.balance[e.bruno] = 40_00
	// The intent was recorded but the process died before blocking.
	c, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE pix_contestations SET status = 'REQUESTED', blocked_amount = 0, unrecoverable_amount = 0, updated_at = now() - interval '1 hour' WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	if n := e.svc.RecoverOnce(e.ctx, time.Minute); n == 0 {
		t.Fatal("worker found nothing")
	}
	got, _ := e.svc.Contestation(e.ctx, c.ID)
	if got.Status != domain.ContestationBlocked || got.BlockedAmount != 40_00 {
		t.Fatalf("contestation = %+v", got)
	}
	if e.txs.balance[e.bruno] != 0 {
		t.Fatalf("bruno = %d: the block key must make the retry idempotent", e.txs.balance[e.bruno])
	}
}

func TestRefundCannotTakeWhatIsBlocked(t *testing.T) {
	e := setup(t)
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 100_00
	if _, err := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, ""); err != nil {
		t.Fatal(err)
	}
	in := e.incomingOf(t, sent)
	if _, err := e.svc.Refund(e.ctx, "r1", e.bruno, in.ID, brl("1"), ""); !errors.Is(err, domain.ErrRefundTooLarge) {
		t.Fatalf("refund over the blocked room err = %v", err)
	}
}

func TestConcurrentDecisionExpirationAndSpending(t *testing.T) {
	e := setup(t)
	clock := &testClock{t: time.Now()}
	e.svc.SetClock(clock.now)
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 100_00
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	anaBefore := e.txs.balance[e.ana]
	clock.advance(7*24*time.Hour - time.Second)

	var wg sync.WaitGroup
	wg.Go(func() { _, _ = e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "a", "") })
	wg.Go(func() {
		time.Sleep(time.Millisecond)
		clock.advance(2 * time.Second)
		e.svc.RecoverOnce(e.ctx, 0)
	})
	wg.Go(func() { _, _ = e.svc.Send(e.ctx, "spend", e.bruno, "x@y.com.br", brl("1"), "") })
	wg.Wait()
	e.svc.RecoverOnce(e.ctx, 0)

	got, _ := e.svc.Contestation(e.ctx, c.ID)
	if got.Status != domain.ContestationReturned && got.Status != domain.ContestationExpired {
		t.Fatalf("status = %s, want a single final outcome", got.Status)
	}
	if got.Status == domain.ContestationReturned && e.txs.balance[e.ana] != anaBefore+100_00 ||
		got.Status == domain.ContestationExpired && e.txs.balance[e.bruno] < 100_00 {
		t.Fatalf("status %s ana %d bruno %d", got.Status, e.txs.balance[e.ana], e.txs.balance[e.bruno])
	}
}

func TestDatabaseRefusesWhatTheDomainShouldNeverProduce(t *testing.T) {
	e := setup(t)
	sent := sentPix(t, e, "s1", "100")
	e.txs.balance[e.bruno] = 100_00
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	for name, q := range map[string]string{
		"returned over blocked":   `UPDATE pix_contestations SET status = 'RETURNED', returned_amount = blocked_amount + 1 WHERE id = $1`,
		"returned before settled": `UPDATE pix_contestations SET returned_amount = 1 WHERE id = $1`,
		"blocked over amount":     `UPDATE pix_contestations SET blocked_amount = amount + 1 WHERE id = $1`,
		"same analyst twice":      `UPDATE pix_contestations SET decided_by = 'a', approved_by = 'a' WHERE id = $1`,
	} {
		if _, err := e.pool.Exec(e.ctx, q, c.ID); err == nil {
			t.Errorf("%s: the database accepted it", name)
		}
	}
}

// Above the threshold two names in a request prove nothing: the approval must
// exist at the back office, for this decision, with these two analysts.
func TestFourEyesIsVerifiedAtItsSource(t *testing.T) {
	e := setup(t)
	sent := sentPix(t, e, "s1", "10000.01")
	e.txs.balance[e.bruno] = 10_000_01
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	anaBefore := e.txs.balance[e.ana]
	decide := func(d domain.Decision, by, approvedBy string) error {
		_, err := e.svc.DecideContestation(e.ctx, c.ID, d, "motivo", by, approvedBy)
		return err
	}

	// Two plausible names, nobody to confirm them: refused, also with no back office wired in at all.
	if err := decide(domain.DecisionAccept, "mallory", "eve"); !errors.Is(err, domain.ErrApprovalRequired) {
		t.Fatalf("names without a verifier err = %v", err)
	}
	approvals := &fakeApprovals{}
	e.svc.SetApprovals(approvals)
	if err := decide(domain.DecisionAccept, "mallory", "eve"); !errors.Is(err, domain.ErrApprovalRequired) {
		t.Fatalf("names without an approval err = %v", err)
	}
	// An approval for the other decision is not this one's.
	approvals.grant(c.ID, domain.DecisionReject, "a", "b")
	if err := decide(domain.DecisionAccept, "a", "b"); !errors.Is(err, domain.ErrApprovalRequired) {
		t.Fatalf("approval of another decision err = %v", err)
	}
	// An approval by two other people does not cover these names.
	approvals.grant(c.ID, domain.DecisionAccept, "a", "b")
	if err := decide(domain.DecisionAccept, "mallory", "b"); !errors.Is(err, domain.ErrApprovalRequired) {
		t.Fatalf("approval of other analysts err = %v", err)
	}
	// An approval that does not have two different people is no approval.
	approvals.grant(c.ID, domain.DecisionAccept, "a", "a")
	if err := decide(domain.DecisionAccept, "a", "b"); !errors.Is(err, domain.ErrApprovalRequired) {
		t.Fatalf("self approval err = %v", err)
	}
	if got, _ := e.svc.Contestation(e.ctx, c.ID); got.Status != domain.ContestationBlocked || e.txs.balance[e.ana] != anaBefore {
		t.Fatalf("a refused decision moved something: %+v, payer %d", got, e.txs.balance[e.ana])
	}

	approvals.grant(c.ID, domain.DecisionAccept, "a", "b")
	if err := decide(domain.DecisionAccept, "a", "b"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Contestation(e.ctx, c.ID); got.Status != domain.ContestationReturned || got.DecidedBy != "a" || got.ApprovedBy != "b" {
		t.Fatalf("contestation = %+v", got)
	}
	// A retry after the decision is recorded is idempotent and asks nobody.
	calls := approvals.calls
	if err := decide(domain.DecisionAccept, "a", "b"); err != nil || approvals.calls != calls {
		t.Fatalf("retry err = %v, verifier asked %d more times", err, approvals.calls-calls)
	}
}

func TestBelowTheThresholdNeedsNoApproval(t *testing.T) {
	e := setup(t)
	approvals := &fakeApprovals{}
	e.svc.SetApprovals(approvals)
	sent := sentPix(t, e, "s1", "10000")
	e.txs.balance[e.bruno] = 10_000_00
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "a", ""); err != nil || approvals.calls != 0 {
		t.Fatalf("err = %v, approvals asked %d times", err, approvals.calls)
	}
}

// A rejection is final for that Pix unless a cooldown is configured; an
// expiration (nobody analysed it) never counts against the payer.
func TestRecontestingAfterRejectedAndExpired(t *testing.T) {
	e := setup(t)
	clock := &testClock{t: time.Now()}
	e.svc.SetClock(clock.now)
	rejectedPix := sentPix(t, e, "s1", "20")
	expiredPix := sentPix(t, e, "s2", "20")
	e.txs.balance[e.bruno] = 40_00

	r, _ := e.svc.OpenContestation(e.ctx, "r1", e.ana, rejectedPix.ID, domain.ReasonScam, "")
	if _, err := e.svc.DecideContestation(e.ctx, r.ID, domain.DecisionReject, "sem indício", "a", ""); err != nil {
		t.Fatal(err)
	}
	x, _ := e.svc.OpenContestation(e.ctx, "x1", e.ana, expiredPix.ID, domain.ReasonScam, "")
	clock.advance(8 * 24 * time.Hour)
	e.svc.RecoverOnce(e.ctx, 0)
	if got, _ := e.svc.Contestation(e.ctx, x.ID); got.Status != domain.ContestationExpired {
		t.Fatalf("status = %s", got.Status)
	}

	if _, err := e.svc.OpenContestation(e.ctx, "r2", e.ana, rejectedPix.ID, domain.ReasonScam, ""); !errors.Is(err, domain.ErrContestationRejected) {
		t.Fatalf("recontesting a rejected Pix err = %v", err)
	}
	if _, err := e.svc.OpenContestation(e.ctx, "x2", e.ana, expiredPix.ID, domain.ReasonScam, ""); err != nil {
		t.Fatalf("recontesting an expired one err = %v", err)
	}

	// With a cooldown, a rejected Pix may come back only after it.
	rules := e.svc.ContestationRules()
	rules.RejectCooldown = 30 * 24 * time.Hour
	rules.OpenWindow = 365 * 24 * time.Hour
	e.svc.SetContestationRules(rules)
	if _, err := e.svc.OpenContestation(e.ctx, "r3", e.ana, rejectedPix.ID, domain.ReasonScam, ""); !errors.Is(err, domain.ErrContestationRejected) {
		t.Fatalf("inside the cooldown err = %v", err)
	}
	clock.advance(31 * 24 * time.Hour)
	if _, err := e.svc.OpenContestation(e.ctx, "r4", e.ana, rejectedPix.ID, domain.ReasonScam, ""); err != nil {
		t.Fatalf("after the cooldown err = %v", err)
	}
}

// Opening accounts does not open more contestations: the limit is the customer's.
func TestMonthlyLimitCountsTheCustomerNotTheAccount(t *testing.T) {
	e := setup(t)
	rules := e.svc.ContestationRules()
	rules.MonthlyLimit = 2
	e.svc.SetContestationRules(rules)
	second := uuid.New()
	e.accounts.holders[second] = ports.Holder{Name: "Ana Silva", Document: "52998224725", Active: true,
		CustomerID: e.accounts.holders[e.ana].CustomerID}
	other := uuid.New()
	e.accounts.holders[other] = ports.Holder{Name: "Outra Pessoa", Document: "11144477735", Active: true, CustomerID: uuid.New()}

	pix := func(from uuid.UUID, key string) domain.Transfer { return sentPixFrom(t, e, from, key, "10") }
	e.txs.balance[e.bruno] = 100_00
	for i, from := range []uuid.UUID{e.ana, second} {
		if _, err := e.svc.OpenContestation(e.ctx, fmt.Sprint("c", i), from, pix(from, fmt.Sprint("s", i)).ID, domain.ReasonScam, ""); err != nil {
			t.Fatalf("contestation %d err = %v", i, err)
		}
	}
	if _, err := e.svc.OpenContestation(e.ctx, "c-third", e.ana, pix(e.ana, "s3").ID, domain.ReasonScam, ""); !errors.Is(err, domain.ErrContestationLimit) {
		t.Fatalf("third from the same customer err = %v", err)
	}
	if _, err := e.svc.OpenContestation(e.ctx, "c-fourth", second, pix(second, "s4").ID, domain.ReasonScam, ""); !errors.Is(err, domain.ErrContestationLimit) {
		t.Fatalf("third through the other account err = %v", err)
	}
	// Someone else is not affected.
	if _, err := e.svc.OpenContestation(e.ctx, "c-other", other, pix(other, "s5").ID, domain.ReasonScam, ""); err != nil {
		t.Fatalf("another customer err = %v", err)
	}
}

// A decision whose money step the transaction-service calls impossible must
// not be retried forever or starve the rest of the queue.
func TestStuckContestationBacksOffAndIsParked(t *testing.T) {
	e := setup(t)
	clock := &testClock{t: time.Now()}
	e.svc.SetClock(clock.now)
	sent := sentPix(t, e, "s1", "50")
	e.txs.balance[e.bruno] = 50_00
	c, _ := e.svc.OpenContestation(e.ctx, "c1", e.ana, sent.ID, domain.ReasonScam, "")

	// The hold is gone (say, captured by someone else): completing it is refused for good.
	e.txs.completeErr = domain.Reject("INVALID_STATE", "cannot complete a FAILED transaction")
	if _, err := e.svc.DecideContestation(e.ctx, c.ID, domain.DecisionAccept, "", "a", ""); err == nil {
		t.Fatal("the failed money step was reported as done")
	}
	if got, _ := e.svc.Contestation(e.ctx, c.ID); got.Status != domain.ContestationAccepting {
		t.Fatalf("status = %s: a decision whose money did not move must not look settled", got.Status)
	}

	attempts := func() (n int, parked bool) {
		var at *time.Time
		if err := e.pool.QueryRow(e.ctx, `SELECT attempts, manual_review_at FROM pix_contestations WHERE id = $1`, c.ID).Scan(&n, &at); err != nil {
			t.Fatal(err)
		}
		return n, at != nil
	}
	clock.advance(time.Minute) // past the stale threshold
	if n := e.svc.RecoverOnce(e.ctx, 0); n == 0 {
		t.Fatal("first retry not attempted")
	}
	if n, _ := attempts(); n != 1 {
		t.Fatalf("attempts = %d, want 1", n)
	}
	// Right after a failure it is left alone (backoff), then offered again, later each time.
	if n := e.svc.RecoverOnce(e.ctx, 0); n != 0 {
		t.Fatalf("retried at once: %d", n)
	}
	clock.advance(11 * time.Second)
	if n := e.svc.RecoverOnce(e.ctx, 0); n != 1 {
		t.Fatalf("second attempt after the backoff: %d", n)
	}
	clock.advance(11 * time.Second)
	if n := e.svc.RecoverOnce(e.ctx, 0); n != 0 {
		t.Fatalf("the second failure doubles the wait, got %d attempts after 11s", n)
	}
	clock.advance(11 * time.Second)
	if n := e.svc.RecoverOnce(e.ctx, 0); n != 1 {
		t.Fatalf("third attempt: %d", n)
	}
	if n, parked := attempts(); n != 3 || !parked {
		t.Fatalf("attempts %d, parked %v: after repeated INVALID_STATE it waits for a person", n, parked)
	}
	clock.advance(24 * time.Hour)
	if n := e.svc.RecoverOnce(e.ctx, 0); n != 0 {
		t.Fatalf("a parked contestation was retried: %d", n)
	}
	// Still locked to its decision: no new contestation on the same Pix.
	if got, _ := e.svc.Contestation(e.ctx, c.ID); got.Status != domain.ContestationAccepting {
		t.Fatalf("status = %s", got.Status)
	}
}

// Rows that keep failing go to the back of the scan, so the healthy ones are served.
func TestRecoveryScanServesTheLeastRecentlyAttemptedFirst(t *testing.T) {
	e := setup(t)
	clock := &testClock{t: time.Now()}
	e.svc.SetClock(clock.now)
	var ids []uuid.UUID
	for i := range 2 {
		sent := sentPix(t, e, fmt.Sprint("s", i), "10")
		e.txs.balance[e.bruno] += 10_00
		c, err := e.svc.OpenContestation(e.ctx, fmt.Sprint("c", i), e.ana, sent.ID, domain.ReasonScam, "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
	}
	clock.advance(8 * 24 * time.Hour) // both are overdue
	scan := func() []uuid.UUID {
		got, err := e.store.UnfinishedContestations(e.ctx, clock.now(), clock.now(), 10*time.Second, 15*time.Minute, 1)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := scan()
	if len(first) != 1 {
		t.Fatalf("scan = %v", first)
	}
	if _, err := e.store.RecordContestationAttempt(e.ctx, first[0], clock.now()); err != nil {
		t.Fatal(err)
	}
	if next := scan(); len(next) != 1 || next[0] == first[0] {
		t.Fatalf("after %s failed the scan still starts with it: %v (ids %v)", first[0], next, ids)
	}
}
