package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
)

func mustMoney(minor int64) money.Money {
	m, _ := money.New(minor, money.BRL)
	return m
}

var t0 = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func sentTransfer(amount int64, at time.Time) Transfer {
	return Transfer{
		ID: uuid.New(), Direction: Outgoing, Status: StatusCompleted,
		AccountID: uuid.New(), InternalAccountID: uuid.New(), EndToEndID: "E1", CreatedAt: at,
		Amount: mustMoney(amount),
	}
}

func blockedContestation(t *testing.T, amount, held int64) Contestation {
	t.Helper()
	rules := DefaultContestationRules()
	c, err := NewContestation("k", sentTransfer(amount, t0), ReasonScam, "", rules, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Blocked(held, rules, t0); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewContestationValidation(t *testing.T) {
	rules := DefaultContestationRules()
	incoming := sentTransfer(100, t0)
	incoming.Direction = Incoming
	pending := sentTransfer(100, t0)
	pending.Status = StatusSentToSPI
	refund := sentTransfer(100, t0)
	refund.RefundOf = uuid.New()
	cases := []struct {
		name string
		tr   Transfer
		key  string
		now  time.Time
		want error
	}{
		{"ok", sentTransfer(100, t0), "k", t0.Add(79 * 24 * time.Hour), nil},
		{"incoming", incoming, "k", t0, ErrNotContestable},
		{"not completed", pending, "k", t0, ErrNotContestable},
		{"refund", refund, "k", t0, ErrNotContestable},
		{"window", sentTransfer(100, t0), "k", t0.Add(81 * 24 * time.Hour), ErrContestationWindow},
		{"no key", sentTransfer(100, t0), "", t0, ErrInvalidArgument},
	}
	for _, tc := range cases {
		_, err := NewContestation(tc.key, tc.tr, ReasonScam, "", rules, tc.now)
		if !errors.Is(err, tc.want) && (tc.want != nil || err != nil) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := NewContestation("k", sentTransfer(100, t0), "NOPE", "", rules, t0); !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("reason err = %v", err)
	}
}

func TestBlockedKeepsWhatIsAvailableAndMarksTheRestUnrecoverable(t *testing.T) {
	c := blockedContestation(t, 100_00, 40_00)
	if c.Status != ContestationBlocked || c.BlockedAmount != 40_00 || c.UnrecoverableAmount != 60_00 ||
		!c.AnalysisDeadlineAt.Equal(t0.Add(7*24*time.Hour)) {
		t.Fatalf("contestation = %+v", c)
	}
	none := blockedContestation(t, 100_00, 0)
	if none.Status != ContestationNotRecoverable || none.UnrecoverableAmount != 100_00 || !none.Status.Terminal() {
		t.Fatalf("nothing available = %+v", none)
	}
	rules := DefaultContestationRules()
	over := none
	over.Status = ContestationRequested
	if err := over.Blocked(100_01, rules, t0); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("blocking more than the amount err = %v", err)
	}
	if err := c.Blocked(1, rules, t0); !errors.Is(err, ErrContestationState) {
		t.Fatalf("blocking twice err = %v", err)
	}
}

func TestDecideStateMachine(t *testing.T) {
	rules := DefaultContestationRules()
	c := blockedContestation(t, 100_00, 100_00)

	if err := c.Decide(DecisionReject, "", "a", "", rules, t0); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("reject without reason err = %v", err)
	}
	if err := c.Decide(DecisionExpire, "", "a", "", rules, t0); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("analysts cannot expire err = %v", err)
	}
	if err := c.Decide(DecisionAccept, "", "a", "", rules, t0.Add(time.Hour)); err != nil || c.Status != ContestationAccepting {
		t.Fatalf("accept = %v, status %s", err, c.Status)
	}
	// The same decision again is a no-op; the opposite one is refused.
	if err := c.Decide(DecisionAccept, "", "b", "", rules, t0.Add(time.Hour)); err != nil || c.DecidedBy != "a" {
		t.Fatalf("repeat err = %v decidedBy = %s", err, c.DecidedBy)
	}
	if err := c.Decide(DecisionReject, "x", "b", "", rules, t0.Add(time.Hour)); !errors.Is(err, ErrContestationDecided) {
		t.Fatalf("opposite err = %v", err)
	}
	if err := c.Settled(); err != nil || c.Status != ContestationReturned || c.ReturnedAmount != 100_00 {
		t.Fatalf("settled = %v, %+v", err, c)
	}
	if err := c.Settled(); !errors.Is(err, ErrContestationState) {
		t.Fatalf("settling twice err = %v", err)
	}
}

func TestDeadlineAlwaysBeatsADecision(t *testing.T) {
	rules := DefaultContestationRules()
	deadline := t0.Add(rules.AnalysisWindow)

	late := blockedContestation(t, 100_00, 100_00)
	if err := late.Decide(DecisionAccept, "", "a", "", rules, deadline); !errors.Is(err, ErrContestationExpired) {
		t.Fatalf("decision at the deadline err = %v", err)
	}
	if due, _ := late.Expire(deadline.Add(-time.Nanosecond)); due {
		t.Fatal("expired before the deadline")
	}
	if due, err := late.Expire(deadline); !due || err != nil || late.Status != ContestationExpiring {
		t.Fatalf("expire = %v %v %s", due, err, late.Status)
	}
	if err := late.Decide(DecisionAccept, "", "a", "", rules, t0); !errors.Is(err, ErrContestationExpired) {
		t.Fatalf("decision after expiry started err = %v", err)
	}
	if err := late.Settled(); err != nil || late.Status != ContestationExpired || late.ReturnedAmount != 0 {
		t.Fatalf("settled = %v %+v", err, late)
	}

	// Decided first: expiring does nothing.
	decided := blockedContestation(t, 100_00, 100_00)
	_ = decided.Decide(DecisionReject, "no", "a", "", rules, t0.Add(time.Hour))
	if due, _ := decided.Expire(deadline.Add(time.Hour)); due {
		t.Fatal("a decided contestation expired")
	}
}

func TestFourEyes(t *testing.T) {
	rules := DefaultContestationRules()
	small := blockedContestation(t, 10_000_00, 10_000_00) // exactly R$ 10.000: one analyst is enough
	if small.NeedsSecondAnalyst(rules) {
		t.Fatal("R$ 10.000,00 must not need a second analyst")
	}
	big := blockedContestation(t, 10_000_01, 10_000_01)
	if !big.NeedsSecondAnalyst(rules) {
		t.Fatal("above R$ 10.000,00 needs a second analyst")
	}
	if err := big.Decide(DecisionAccept, "", "a", "", rules, t0); !errors.Is(err, ErrSameAnalyst) {
		t.Fatalf("no second analyst err = %v", err)
	}
	if err := big.Decide(DecisionAccept, "", "a", "a", rules, t0); !errors.Is(err, ErrSameAnalyst) {
		t.Fatalf("same analyst err = %v", err)
	}
	if err := big.Decide(DecisionAccept, "", "a", "b", rules, t0); err != nil || big.ApprovedBy != "b" {
		t.Fatalf("two analysts err = %v", err)
	}
}

func TestContestationFingerprint(t *testing.T) {
	a := blockedContestation(t, 100, 100)
	b := a
	b.Reason = ReasonAccountTakeover
	if string(a.Fingerprint()) == string(b.Fingerprint()) {
		t.Fatal("different reasons must differ")
	}
}
