//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestConsentGrantReadRevoke: the customer grants a simulated app read access,
// the app reads with its own token, and revoking cuts the access at once.
func TestConsentGrantReadRevoke(t *testing.T) {
	ana := login(t, "ana-consent-"+uuid.NewString()[:8])
	_, acc := ana.call("POST", "/v1/accounts", map[string]string{"holder_name": "Ana Souza"}, idem())
	account := acc["id"].(string)
	key := "ana." + uuid.NewString()[:8] + "@example.com"
	ana.call("POST", "/v1/accounts/"+account+"/pix/keys", map[string]string{"type": "EMAIL", "value": key}, nil)
	ana.call("POST", "/v1/sandbox/pix-in", map[string]string{"key": key, "amount": "100.00"}, nil)

	if status, body := ana.call("GET", "/v1/consent-apps", nil, nil); status != 200 || body["apps"] == nil {
		t.Fatalf("apps: %d %v", status, body)
	}
	grant := ana.stepUp()
	grant["Idempotency-Key"] = uuid.NewString()
	req := map[string]any{"app_id": "app-poupamais", "account_id": account, "scopes": []string{"BALANCE", "STATEMENT"}, "expires_in_days": 30}
	status, c := ana.call("POST", "/v1/consents", req, grant)
	token, _ := c["token"].(string)
	if status != 201 || !strings.HasPrefix(token, "mbc_") {
		t.Fatalf("grant: %d %v", status, c)
	}
	if _, again := ana.call("POST", "/v1/consents", req, grant); again["id"] != c["id"] {
		t.Fatal("same Idempotency-Key must return the same consent")
	}
	req["expires_in_days"] = 31
	if status, body := ana.call("POST", "/v1/consents", req, grant); status != 409 || errorCode(body) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("same key, other body: %d %v", status, body)
	}
	req["expires_in_days"] = 91
	overTerm := ana.stepUp()
	overTerm["Idempotency-Key"] = uuid.NewString()
	if status, body := ana.call("POST", "/v1/consents", req, overTerm); status != 422 || errorCode(body) != "CONSENT_TERM_TOO_LONG" {
		t.Fatalf("91 days: %d %v", status, body)
	}

	app := &client{t: t, base: ana.base, token: token}
	if status, bal := app.call("GET", "/v1/open/balance", nil, nil); status != 200 || amountOf(bal["available"]) != "100.00" {
		t.Fatalf("open balance: %d %v", status, bal)
	}
	if status, _ := app.call("GET", "/v1/open/statement", nil, nil); status != 200 {
		t.Fatalf("open statement: %d", status)
	}
	if status, body := app.call("GET", "/v1/open/cards", nil, nil); status != 403 || errorCode(body) != "INSUFFICIENT_SCOPE" {
		t.Fatalf("cards were not granted: %d %v", status, body)
	}
	// Another customer cannot see or revoke it.
	bia := login(t, "bia-consent-"+uuid.NewString()[:8])
	id := c["id"].(string)
	if status, _ := bia.call("POST", "/v1/consents/"+id+"/revoke", nil, idem()); status != 404 {
		t.Fatalf("bia revoking ana's consent: %d", status)
	}

	if status, ev := ana.call("GET", "/v1/consents/"+id+"/events", nil, nil); status != 200 || len(ev["events"].([]any)) < 3 {
		t.Fatalf("audit trail should list grant and two reads: %d %v", status, ev)
	}
	if status, body := ana.call("POST", "/v1/consents/"+id+"/revoke", nil, idem()); status != 200 || body["status"] != "REVOKED" {
		t.Fatalf("revoke: %d %v", status, body)
	}
	if status, body := app.call("GET", "/v1/open/balance", nil, nil); status != 401 || errorCode(body) != "CONSENT_REVOKED" {
		t.Fatalf("after revoke: %d %v", status, body)
	}
}
