//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// A Pix contestation (simulated MED): the payer contests, what is left of the
// money on the receiver's account is blocked, an analyst accepts (it goes
// back) or rejects (it is released).
func TestPixContestation(t *testing.T) {
	ana := login(t, "ana-med-"+uuid.NewString()[:8])
	bruno := login(t, "bruno-med-"+uuid.NewString()[:8])
	_, a := ana.call("POST", "/v1/accounts", map[string]string{"holder_name": "Ana Souza"}, idem())
	_, b := bruno.call("POST", "/v1/accounts", map[string]string{"holder_name": "Bruno Lima"}, idem())
	anaID, brunoID := a["id"].(string), b["id"].(string)
	anaKey := "ana." + uuid.NewString()[:8] + "@example.com"
	brunoKey := "bruno." + uuid.NewString()[:8] + "@example.com"
	ana.call("POST", "/v1/accounts/"+anaID+"/pix/keys", map[string]string{"type": "EMAIL", "value": anaKey}, nil)
	bruno.call("POST", "/v1/accounts/"+brunoID+"/pix/keys", map[string]string{"type": "EMAIL", "value": brunoKey}, nil)
	if status, body := ana.call("POST", "/v1/sandbox/pix-in", map[string]string{"key": anaKey, "amount": "200.00", "payer_name": "Loja X"}, nil); status != 201 {
		t.Fatalf("pix-in: %d %v", status, body)
	}
	balance := func(c *client, id string) string {
		_, bal := c.call("GET", "/v1/accounts/"+id+"/balance", nil, nil)
		return amountOf(bal["available"])
	}
	send := func(c *client, from, key, amount string) map[string]any {
		status, tr := c.call("POST", "/v1/accounts/"+from+"/pix/transfers", map[string]string{"key": key, "amount": amount, "description": "pix"}, idem())
		if status != 201 {
			t.Fatalf("send: %d %v", status, tr)
		}
		return tr
	}
	staff := analyst(t, analystEmail, analystSecret)

	// Ana is scammed out of R$ 60,00; Bruno spends R$ 20,00 before she notices.
	scam := send(ana, anaID, brunoKey, "60.00")
	send(bruno, brunoID, anaKey, "20.00")
	contest := "/v1/accounts/" + anaID + "/pix/transfers/" + scam["id"].(string) + "/contestations"
	key := uuid.NewString()
	body := map[string]string{"reason": "SCAM", "description": "Fui enganada por um falso vendedor"}

	if status, got := bruno.call("POST", "/v1/accounts/"+brunoID+"/pix/transfers/"+scam["id"].(string)+"/contestations", body, idem()); status != 404 && status != 422 {
		t.Fatalf("the receiver contesting: %d %v", status, got)
	}
	if status, got := ana.call("POST", contest, body, nil); status != 400 || errorCode(got) != "IDEMPOTENCY_KEY_REQUIRED" {
		t.Fatalf("without a key: %d %v", status, got)
	}
	status, c := ana.call("POST", contest, body, map[string]string{"Idempotency-Key": key})
	if status != 201 || c["status"] != "BLOCKED" || amountOf(c["blocked"]) != "40.00" || amountOf(c["unrecoverable"]) != "20.00" {
		t.Fatalf("open: %d %v", status, c)
	}
	// Same key, same body: the same contestation. Same key, other body: conflict.
	if status, again := ana.call("POST", contest, body, map[string]string{"Idempotency-Key": key}); status != 201 || again["id"] != c["id"] {
		t.Fatalf("replay: %d %v", status, again)
	}
	if status, got := ana.call("POST", contest, map[string]string{"reason": "ACCOUNT_TAKEOVER"}, map[string]string{"Idempotency-Key": key}); status != 409 || errorCode(got) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("conflict: %d %v", status, got)
	}
	if status, got := ana.call("POST", contest, body, idem()); status != 409 || errorCode(got) != "CONTESTATION_ALREADY_ACTIVE" {
		t.Fatalf("second active contestation: %d %v", status, got)
	}
	if got := balance(bruno, brunoID); got != "0.00" {
		t.Fatalf("bruno after the block = %s, want 0.00", got)
	}

	// Bruno sees the notice, without anything about Ana.
	_, mine := bruno.call("GET", "/v1/accounts/"+brunoID+"/pix/contestations?role=receiver", nil, nil)
	list := mine["contestations"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["role"] != "RECEIVER" {
		t.Fatalf("receiver list = %v", mine)
	}
	for _, leaked := range []string{"reason", "description", "payer_account_id", "transfer_id"} {
		if _, ok := list[0].(map[string]any)[leaked]; ok {
			t.Fatalf("receiver view leaks %s: %v", leaked, list[0])
		}
	}
	if status, _ := bruno.call("GET", "/v1/accounts/"+brunoID+"/pix/contestations/"+uuid.NewString(), nil, nil); status != 404 {
		t.Fatalf("unknown contestation: %d", status)
	}

	// Analysts: the queue, then ACCEPT.
	_, queue := staff.call("GET", "/v1/backoffice/pix-contestations", nil, nil)
	var queued bool
	for _, q := range queue["contestations"].([]any) {
		if q.(map[string]any)["id"] == c["id"] {
			queued = true
			if m := q.(map[string]any); amountOf(m["amount"]) != "60.00" || m["reason"] != "SCAM" || m["description"] == "" {
				t.Fatalf("the analyst's view is incomplete: %v", m)
			}
		}
	}
	if !queued {
		t.Fatalf("not in the queue: %v", queue)
	}
	decide := "/v1/backoffice/pix-contestations/" + c["id"].(string) + "/decide"
	if status, _ := ana.call("POST", decide, map[string]any{"accept": true, "reason": "x"}, nil); status != 403 {
		t.Fatalf("a customer deciding: %d", status)
	}
	if status, got := staff.call("POST", decide, map[string]any{"accept": true}, nil); status != 400 || errorCode(got) != "REASON_REQUIRED" {
		t.Fatalf("no reason: %d %v", status, got)
	}
	if status, done := staff.call("POST", decide, map[string]any{"accept": true, "reason": "Golpe confirmado"}, nil); status != 200 || done["status"] != "RETURNED" || amountOf(done["returned"]) != "40.00" {
		t.Fatalf("accept: %d %v", status, done)
	}
	// Repeating it moves nothing; the opposite decision is refused.
	if status, again := staff.call("POST", decide, map[string]any{"accept": true, "reason": "Golpe confirmado"}, nil); status != 200 || again["status"] != "RETURNED" {
		t.Fatalf("repeat: %d %v", status, again)
	}
	if status, got := staff.call("POST", decide, map[string]any{"accept": false, "reason": "mudei de ideia"}, nil); status != 422 || errorCode(got) != "CONTESTATION_DECIDED" {
		t.Fatalf("opposite: %d %v", status, got)
	}
	// Ana: 200 - 60 (sent) + 20 (Bruno's Pix) + 40 (returned); Bruno: 60 - 20 (spent) - 40 (returned) = 0.
	if got := balance(ana, anaID); got != "200.00" {
		t.Fatalf("ana = %s, want 200.00", got)
	}
	if got := balance(bruno, brunoID); got != "0.00" {
		t.Fatalf("bruno = %s, want 0.00", got)
	}

	// A rejection releases the block: a second scam of R$ 30,00, untouched.
	second := send(ana, anaID, brunoKey, "30.00")
	path2 := "/v1/accounts/" + anaID + "/pix/transfers/" + second["id"].(string) + "/contestations"
	_, c2 := ana.call("POST", path2, map[string]string{"reason": "ACCOUNT_TAKEOVER"}, idem())
	if c2["status"] != "BLOCKED" || amountOf(c2["blocked"]) != "30.00" || balance(bruno, brunoID) != "0.00" {
		t.Fatalf("second block: %v", c2)
	}
	reject := "/v1/backoffice/pix-contestations/" + c2["id"].(string) + "/decide"
	if status, done := staff.call("POST", reject, map[string]any{"accept": false, "reason": "Sem indício de fraude"}, nil); status != 200 || done["status"] != "REJECTED" {
		t.Fatalf("reject: %d %v", status, done)
	}
	if got := balance(bruno, brunoID); got != "30.00" {
		t.Fatalf("bruno after the release = %s, want 30.00", got)
	}
	if got := balance(ana, anaID); got != "170.00" {
		t.Fatalf("ana after the reject = %s, want 170.00", got)
	}

	// Both are told; the audit trail verifies.
	deadline := time.Now().Add(25 * time.Second)
	for {
		_, n := ana.call("GET", "/v1/notifications", nil, nil)
		_, m := bruno.call("GET", "/v1/notifications", nil, nil)
		titles := func(x map[string]any) map[string]bool {
			out := map[string]bool{}
			for _, it := range x["notifications"].([]any) {
				out[it.(map[string]any)["title"].(string)] = true
			}
			return out
		}
		tn, tm := titles(n), titles(m)
		if tn["Contestação aceita"] && tn["Contestação recusada"] && tm["Valor bloqueado na sua conta"] && tm["Valor liberado"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("notifications ana=%v bruno=%v", tn, tm)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if status, v := staff.call("GET", "/v1/backoffice/audit/verify", nil, nil); status != 200 || v["intact"] != true {
		t.Fatalf("audit chain: %d %v", status, v)
	}
}

// Above R$ 10.000,00 the decision needs a second, different analyst.
func TestPixContestationFourEyes(t *testing.T) {
	ana := login(t, "ana-med4-"+uuid.NewString()[:8])
	bruno := login(t, "bruno-med4-"+uuid.NewString()[:8])
	_, a := ana.call("POST", "/v1/accounts", map[string]string{"holder_name": "Ana Souza"}, idem())
	_, b := bruno.call("POST", "/v1/accounts", map[string]string{"holder_name": "Bruno Lima"}, idem())
	anaID, brunoID := a["id"].(string), b["id"].(string)
	anaKey := "ana." + uuid.NewString()[:8] + "@example.com"
	brunoKey := "bruno." + uuid.NewString()[:8] + "@example.com"
	ana.call("POST", "/v1/accounts/"+anaID+"/pix/keys", map[string]string{"type": "EMAIL", "value": anaKey}, nil)
	bruno.call("POST", "/v1/accounts/"+brunoID+"/pix/keys", map[string]string{"type": "EMAIL", "value": brunoKey}, nil)
	staff := analyst(t, analystEmail, analystSecret)
	reviewer := analyst(t, reviewerEmail, reviewerSecret)
	// Several sandbox deposits to stay within the per-transaction limits.
	for range 3 {
		if status, body := ana.call("POST", "/v1/sandbox/pix-in", map[string]string{"key": anaKey, "amount": "4000.00", "payer_name": "Loja X"}, nil); status != 201 {
			t.Fatalf("pix-in: %d %v", status, body)
		}
	}
	if status, got := ana.call("PUT", "/v1/accounts/"+anaID+"/limits", map[string]string{"per_transaction": "20000.00", "daily": "50000.00", "nightly": "20000.00"}, nil); status != 200 {
		t.Fatalf("limits: %d %v", status, got)
	}
	status, tr := ana.call("POST", "/v1/accounts/"+anaID+"/pix/transfers", map[string]string{"key": brunoKey, "amount": "10500.00", "description": "pix"}, idem())
	if status != 201 {
		t.Fatalf("send: %d %v", status, tr)
	}
	_, c := ana.call("POST", "/v1/accounts/"+anaID+"/pix/transfers/"+tr["id"].(string)+"/contestations", map[string]string{"reason": "SCAM"}, idem())
	if c["status"] != "BLOCKED" || amountOf(c["blocked"]) != "10500.00" {
		t.Fatalf("block: %v", c)
	}
	decide := "/v1/backoffice/pix-contestations/" + c["id"].(string) + "/decide"
	status, ask := staff.call("POST", decide, map[string]any{"accept": true, "reason": "Golpe confirmado"}, nil)
	if status != 202 {
		t.Fatalf("ask: %d %v", status, ask)
	}
	if status, got := staff.call("POST", decide, map[string]any{"accept": true, "reason": "de novo"}, nil); status != 409 || errorCode(got) != "APPROVAL_ALREADY_PENDING" {
		t.Fatalf("second ask: %d %v", status, got)
	}
	approve := "/v1/backoffice/approvals/" + ask["id"].(string) + "/approve"
	if status, got := staff.call("POST", approve, map[string]string{}, nil); status == 200 {
		t.Fatalf("the requester approved their own request: %v", got)
	}
	if status, done := reviewer.call("POST", approve, map[string]string{}, nil); status != 200 || done["status"] != "EXECUTED" {
		t.Fatalf("approve: %d %v", status, done)
	}
	_, after := ana.call("GET", "/v1/accounts/"+anaID+"/pix/contestations/"+c["id"].(string), nil, nil)
	if after["status"] != "RETURNED" || amountOf(after["returned"]) != "10500.00" {
		t.Fatalf("after: %v", after)
	}
	_, v := staff.call("GET", "/v1/backoffice/audit/verify", nil, nil)
	if v["intact"] != true {
		t.Fatalf("audit chain: %v", v)
	}
}
