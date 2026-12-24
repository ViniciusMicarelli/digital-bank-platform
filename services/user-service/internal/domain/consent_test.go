package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
)

func TestTokenIsStableOpaqueAndWellFormed(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	a, b := domain.Token(key, "id-1"), domain.Token(key, "id-2")
	if a == b || a != domain.Token(key, "id-1") {
		t.Fatal("token must depend on the id and be repeatable")
	}
	if a == domain.Token([]byte("another key another key another!"), "id-1") {
		t.Fatal("token must depend on the key")
	}
	if !domain.WellFormedToken(a) || domain.WellFormedToken("mbc_short") || domain.WellFormedToken("Bearer x") || domain.WellFormedToken("") {
		t.Fatal("well-formed check")
	}
	if string(domain.TokenHash(a)) == a || len(domain.TokenHash(a)) != 32 {
		t.Fatal("hash")
	}
}

func TestNewConsentRequest(t *testing.T) {
	ok := func() domain.NewConsentRequest {
		return domain.NewConsentRequest{AppID: "app-poupamais", AccountID: "acc", Scopes: []string{"STATEMENT", "BALANCE"}, ExpiresInDays: 90}
	}
	r := ok()
	if err := r.Normalize(); err != nil || r.Scopes[0] != "BALANCE" {
		t.Fatalf("90 days is allowed and scopes are ordered: %v %v", err, r.Scopes)
	}
	for name, mut := range map[string]func(*domain.NewConsentRequest){
		"no app":         func(r *domain.NewConsentRequest) { r.AppID = " " },
		"no account":     func(r *domain.NewConsentRequest) { r.AccountID = "" },
		"no scopes":      func(r *domain.NewConsentRequest) { r.Scopes = nil },
		"unknown scope":  func(r *domain.NewConsentRequest) { r.Scopes = []string{"TRANSFER"} },
		"repeated scope": func(r *domain.NewConsentRequest) { r.Scopes = []string{"BALANCE", "BALANCE"} },
		"zero days":      func(r *domain.NewConsentRequest) { r.ExpiresInDays = 0 },
		"negative days":  func(r *domain.NewConsentRequest) { r.ExpiresInDays = -3 },
	} {
		r := ok()
		mut(&r)
		if err := r.Normalize(); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r = ok()
	r.ExpiresInDays = 91
	if e, isRefusal := domain.AsRefused(r.Normalize()); !isRefusal || e.Reason != "CONSENT_TERM_TOO_LONG" {
		t.Fatalf("91 days: %v", e)
	}
	if a, b := ok(), ok(); a.Fingerprint() != b.Fingerprint() {
		t.Fatal("same request, same fingerprint")
	}
	other := ok()
	other.ExpiresInDays = 30
	if other.Fingerprint() == (func() string { r := ok(); return r.Fingerprint() })() {
		t.Fatal("different term, different fingerprint")
	}
	if domain.RevokeFingerprint("a") == domain.RevokeFingerprint("b") {
		t.Fatal("revoke fingerprint covers the consent")
	}
}

func chain(actions ...string) []domain.ConsentEvent {
	var out []domain.ConsentEvent
	at := time.Date(2031, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, a := range actions {
		e := domain.ConsentEvent{ConsentID: "c1", Action: a}
		var prev *domain.ConsentEvent
		if n := len(out); n > 0 {
			prev = &out[n-1]
		}
		e.Chain(prev, at)
		at = at.Add(time.Second)
		out = append(out, e)
	}
	return out
}

func TestVerifyChain(t *testing.T) {
	if err := domain.VerifyChain(chain("GRANTED", "ACCESS", "ACCESS", "REVOKED")); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func([]domain.ConsentEvent) []domain.ConsentEvent{
		"altered action": func(e []domain.ConsentEvent) []domain.ConsentEvent { e[1].Scope = "STATEMENT"; return e },
		"removed event":  func(e []domain.ConsentEvent) []domain.ConsentEvent { return append(e[:1], e[2:]...) },
		"reordered":      func(e []domain.ConsentEvent) []domain.ConsentEvent { e[1], e[2] = e[2], e[1]; return e },
	} {
		if err := domain.VerifyChain(mut(chain("GRANTED", "ACCESS", "ACCESS", "REVOKED"))); err == nil {
			t.Errorf("%s not detected", name)
		}
	}
	if err := domain.VerifyChain(chain("GRANTED", "REVOKED", "ACCESS")); err == nil {
		t.Fatal("an ACCESS after REVOKED must be reported")
	}
}

func TestStatusAt(t *testing.T) {
	now := time.Now()
	c := domain.Consent{Status: domain.ConsentActive, ExpiresAt: now.Add(-time.Second)}
	if c.StatusAt(now) != domain.ConsentExpired {
		t.Fatal("past its term it is EXPIRED even before the job runs")
	}
	c.ExpiresAt = now.Add(time.Hour)
	if c.StatusAt(now) != domain.ConsentActive {
		t.Fatal("active")
	}
	c.Status = domain.ConsentRevoked
	if c.StatusAt(now.Add(2*time.Hour)) != domain.ConsentRevoked {
		t.Fatal("revoked stays revoked")
	}
}
