package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Simulated data-sharing consents (DB-48). Not Open Finance Brasil.

const (
	ScopeBalance     = "BALANCE"
	ScopeStatement   = "STATEMENT"
	ScopeCardsMasked = "CARDS_MASKED"

	ConsentActive  = "ACTIVE"
	ConsentRevoked = "REVOKED"
	ConsentExpired = "EXPIRED"

	// MaxConsentDays is the longest term a consent may have.
	MaxConsentDays = 90
	// MaxActiveConsents caps the active consents of one customer.
	MaxActiveConsents = 20

	ActionGranted = "GRANTED"
	ActionAccess  = "ACCESS"
	ActionRevoked = "REVOKED"
	ActionExpired = "EXPIRED"

	tokenPrefix = "mbc_"
)

var scopes = []string{ScopeBalance, ScopeStatement, ScopeCardsMasked}

// ValidScope reports whether s is a known scope.
func ValidScope(s string) bool { return slices.Contains(scopes, s) }

// App is a fictitious third-party app from the catalogue.
type App struct {
	ID, Name, Description string
	Scopes                []string
}

// Consent is the customer's permission for one app to read one account.
type Consent struct {
	ID         string
	CustomerID string
	App        App
	AccountID  string
	Scopes     []string
	Status     string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	RevokedAt  *time.Time

	LastAccessAt *time.Time
	AccessCount  int64
}

// StatusAt is the status as of now: an ACTIVE consent past its term is
// EXPIRED even before the expiry job records it.
func (c Consent) StatusAt(now time.Time) string {
	if c.Status == ConsentActive && !c.ExpiresAt.After(now) {
		return ConsentExpired
	}
	return c.Status
}

// Has reports whether the consent covers scope.
func (c Consent) Has(scope string) bool { return slices.Contains(c.Scopes, scope) }

// NewConsentRequest is what the customer asks for.
type NewConsentRequest struct {
	AppID         string
	AccountID     string
	Scopes        []string
	ExpiresInDays int
}

// Normalize validates the request shape and orders the scopes.
func (r *NewConsentRequest) Normalize() error {
	r.AppID, r.AccountID = strings.TrimSpace(r.AppID), strings.TrimSpace(r.AccountID)
	switch {
	case r.AppID == "":
		return invalid("app_id is required")
	case r.AccountID == "":
		return invalid("account_id is required")
	case len(r.Scopes) == 0:
		return invalid("scopes is required")
	case r.ExpiresInDays < 1:
		return invalid("expires_in_days must be at least 1")
	}
	seen := map[string]bool{}
	for _, s := range r.Scopes {
		if !ValidScope(s) {
			return invalid("unknown scope " + strconv.Quote(s))
		}
		if seen[s] {
			return invalid("repeated scope " + s)
		}
		seen[s] = true
	}
	slices.Sort(r.Scopes)
	if r.ExpiresInDays > MaxConsentDays {
		return Refuse("CONSENT_TERM_TOO_LONG", fmt.Sprintf("a consent lasts at most %d days", MaxConsentDays))
	}
	return nil
}

// Check refuses scopes the app may not ask for.
func (r NewConsentRequest) Check(app App) error {
	for _, s := range r.Scopes {
		if !slices.Contains(app.Scopes, s) {
			return Refuse("SCOPE_NOT_ALLOWED_FOR_APP", app.Name+" cannot ask for "+s)
		}
	}
	return nil
}

// Fingerprint identifies a request body for idempotency: same key and same
// fingerprint is a replay; same key and another fingerprint is a conflict.
func (r NewConsentRequest) Fingerprint() string {
	return fingerprint("create", r.AppID, r.AccountID, strings.Join(r.Scopes, ","), strconv.Itoa(r.ExpiresInDays))
}

// RevokeFingerprint covers the action and the consent, so one key cannot be
// reused for another consent.
func RevokeFingerprint(consentID string) string { return fingerprint("revoke", consentID) }

func fingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p)) + ":" + p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Token derives the opaque token of a consent. It is shown to the customer
// once and stored only as TokenHash.
func Token(key []byte, consentID string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(consentID))
	return tokenPrefix + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// WellFormedToken is a cheap check before touching the database.
func WellFormedToken(t string) bool {
	return strings.HasPrefix(t, tokenPrefix) && len(t) == len(tokenPrefix)+43 && len(t) < 100
}

// TokenHash is what the database keeps.
func TokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// ConsentEvent is one entry of a consent's audit chain.
type ConsentEvent struct {
	ConsentID string
	Seq       int64
	Action    string
	Scope     string
	At        time.Time
	PrevHash  string
	Hash      string
}

// ComputeHash seals the event: SHA-256 over the previous hash and every
// field, each length-prefixed so two different events never encode alike.
func (e ConsentEvent) ComputeHash() string {
	return fingerprint(e.PrevHash, e.ConsentID, strconv.FormatInt(e.Seq, 10), e.Action, e.Scope,
		e.At.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano))
}

// Chain links e after prev (nil for the first event) and seals it.
func (e *ConsentEvent) Chain(prev *ConsentEvent, at time.Time) {
	e.Seq, e.PrevHash = 1, GenesisHash
	if prev != nil {
		e.Seq, e.PrevHash = prev.Seq+1, prev.Hash
	}
	e.At = at.UTC().Truncate(time.Microsecond)
	e.Hash = e.ComputeHash()
}

// GenesisHash is the previous hash of a consent's first event.
const GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

// VerifyChain checks events (oldest first) form an intact chain, and that no
// ACCESS follows a REVOKED or EXPIRED event.
func VerifyChain(events []ConsentEvent) error {
	prev := GenesisHash
	closed := false
	for i, e := range events {
		switch {
		case e.Seq != int64(i+1):
			return fmt.Errorf("event %d: sequence gap", i+1)
		case e.PrevHash != prev:
			return fmt.Errorf("event %d: broken link", e.Seq)
		case e.Hash != e.ComputeHash():
			return fmt.Errorf("event %d: altered", e.Seq)
		case closed && e.Action == ActionAccess:
			return fmt.Errorf("event %d: access after the consent ended", e.Seq)
		}
		closed = closed || e.Action == ActionRevoked || e.Action == ActionExpired
		prev = e.Hash
	}
	return nil
}

// ErrIdempotencyConflict: the key was used before for a different request.
var ErrIdempotencyConflict = errors.New("idempotency key reused with another request")

// AsRefused unwraps a business refusal.
func AsRefused(err error) (*RefusedError, bool) {
	var r *RefusedError
	ok := errors.As(err, &r)
	return r, ok
}
