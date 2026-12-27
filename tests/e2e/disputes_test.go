//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	ledgerv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/ledger/v1"
)

const (
	cardClearingAccount    = "00000000-0000-0000-0000-000000000003"
	cardDisputeLossAccount = "00000000-0000-0000-0000-000000000009"
)

// disputeLossEntries returns the ledger entries of the bank's loss account for one dispute.
func disputeLossEntries(t *testing.T, disputeID string) []*ledgerv1.JournalEntry {
	t.Helper()
	s := connect(t)
	var out []*ledgerv1.JournalEntry
	cursor := ""
	for range 200 {
		resp, err := s.ledger.ListPostings(ctx(t), &ledgerv1.ListPostingsRequest{AccountId: cardDisputeLossAccount, PageSize: 100, PageToken: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range resp.GetPostings() {
			e, err := s.ledger.GetEntry(ctx(t), &ledgerv1.GetEntryRequest{Id: p.GetEntryId()})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(e.GetEntry().GetDescription(), disputeID) {
				out = append(out, e.GetEntry())
			}
		}
		if cursor = resp.GetNextPageToken(); cursor == "" {
			return out
		}
	}
	t.Fatal("ledger pagination did not terminate")
	return nil
}

func TestCardRefundsAndDisputes(t *testing.T) {
	ana := login(t, "ana-disputa-"+uuid.NewString()[:8])
	_, acc := ana.call("POST", "/v1/accounts", map[string]string{"holder_name": "Ana Souza"}, idem())
	accID := acc["id"].(string)
	base := "/v1/accounts/" + accID
	key := "ana." + uuid.NewString()[:8] + "@example.com"
	ana.call("POST", base+"/pix/keys", map[string]string{"type": "EMAIL", "value": key}, nil)
	ana.call("POST", "/v1/sandbox/pix-in", map[string]string{"key": key, "amount": "200.00"}, nil)
	_, card := ana.call("POST", base+"/cards", map[string]string{"kind": "VIRTUAL"}, idem())
	cardBase := base + "/cards/" + card["id"].(string)
	_, d := ana.call("POST", cardBase+"/reveal", nil, ana.stepUp())
	buy := func(amount, merchant, function string) string {
		_, a := ana.call("POST", "/v1/sandbox/card-network/authorizations", map[string]any{
			"pan": d["pan"], "expiry_month": d["expiry_month"], "expiry_year": d["expiry_year"], "cvv": d["cvv"],
			"amount": amount, "merchant_name": merchant, "mcc": "5732", "country": "BR", "channel": "ONLINE", "function": function,
		}, nil)
		if a["status"] != "APPROVED" {
			t.Fatalf("purchase: %v", a)
		}
		id := a["id"].(string)
		ana.call("POST", "/v1/sandbox/card-network/authorizations/"+id+"/clear", map[string]any{}, nil)
		return id
	}
	available := func() string {
		_, bal := ana.call("GET", base+"/balance", nil, nil)
		return amountOf(bal["available"])
	}

	// The merchant refunds part of a purchase (network retries are harmless).
	tv := buy("100.00", "LOJA DE TV", "DEBIT")
	refund := map[string]string{"amount": "30.00", "refund_reference": "rf-" + uuid.NewString()}
	for range 2 {
		if status, r := ana.call("POST", "/v1/sandbox/card-network/authorizations/"+tv+"/refund", refund, nil); status != 200 || r["status"] != "COMPLETED" {
			t.Fatalf("merchant refund: %d %v", status, r)
		}
	}
	if got := available(); got != "130.00" {
		t.Fatalf("balance after the refund = %s", got)
	}
	if status, body := ana.call("POST", "/v1/sandbox/card-network/authorizations/"+tv+"/refund", map[string]string{"amount": "70.01"}, nil); status != 422 || errCode(body) != "REFUND_TOO_LARGE" {
		t.Fatalf("refund more than left: %d %v", status, body)
	}

	// The customer does not recognize a purchase: dispute, and the card is blocked.
	fraud := buy("50.00", "LOJA ESTRANHA", "DEBIT")
	status, dispute := ana.call("POST", cardBase+"/purchases/"+fraud+"/disputes", map[string]string{"reason": "NOT_RECOGNIZED", "description": "Não fui eu"}, nil)
	if status != 201 || dispute["status"] != "OPEN" || amountOf(dispute["amount"]) != "50.00" || dispute["merchant_name"] != "LOJA ESTRANHA" {
		t.Fatalf("open dispute: %d %v", status, dispute)
	}
	if status, body := ana.call("POST", cardBase+"/purchases/"+fraud+"/disputes", map[string]string{"reason": "DUPLICATE"}, nil); status != 422 || errCode(body) != "DISPUTE_ALREADY_OPEN" {
		t.Fatalf("second dispute: %d %v", status, body)
	}
	_, cards := ana.call("GET", base+"/cards", nil, nil)
	if c := cards["cards"].([]any)[0].(map[string]any); c["status"] != "BLOCKED" {
		t.Fatalf("card after a fraud dispute = %v", c)
	}
	_, purchases := ana.call("GET", cardBase+"/purchases", nil, nil)
	var seen bool
	for _, p := range purchases["purchases"].([]any) {
		p := p.(map[string]any)
		if p["id"] == fraud {
			seen = p["dispute"].(map[string]any)["status"] == "OPEN"
		}
		if p["id"] == tv && amountOf(p["refunded_amount"]) != "30.00" {
			t.Fatalf("refunded purchase = %v", p)
		}
	}
	if !seen {
		t.Fatalf("purchases = %v", purchases)
	}

	// Customers cannot decide; an analyst accepts and the money comes back.
	disputeID := dispute["id"].(string)
	if status, _ := ana.call("POST", "/v1/backoffice/disputes/"+disputeID+"/decide", map[string]any{"won": true}, nil); status != 403 {
		t.Fatalf("customer deciding: %d", status)
	}
	staff := analyst(t, analystEmail, analystSecret)
	_, open := staff.call("GET", "/v1/backoffice/disputes", nil, nil)
	found := false
	for _, x := range open["disputes"].([]any) {
		if x.(map[string]any)["id"] == disputeID {
			found = true
		}
	}
	if !found {
		t.Fatalf("open disputes = %v", open)
	}
	if status, body := staff.call("POST", "/v1/backoffice/disputes/"+disputeID+"/decide", map[string]any{"won": false}, nil); status != 400 || errCode(body) != "REASON_REQUIRED" {
		t.Fatalf("lost without a reason: %d %v", status, body)
	}
	if status, won := staff.call("POST", "/v1/backoffice/disputes/"+disputeID+"/decide", map[string]any{"won": true}, nil); status != 200 || won["status"] != "WON" {
		t.Fatalf("accept: %d %v", status, won)
	}
	if got := available(); got != "130.00" { // 200 - 100 + 30 - 50 + 50
		t.Fatalf("balance after the won dispute = %s", got)
	}
	if got := actions(staff, accID); len(got) == 0 || got[len(got)-1] != "DISPUTE_ACCEPT" {
		t.Fatalf("account trail = %v", got)
	}
	_, mine := ana.call("GET", base+"/disputes", nil, nil)
	if list := mine["disputes"].([]any); len(list) != 1 || list[0].(map[string]any)["status"] != "WON" {
		t.Fatalf("customer disputes = %v", mine)
	}

	// The refund shows in the feed (the projection is asynchronous).
	deadline := time.Now().Add(15 * time.Second)
	for {
		_, feed := ana.call("GET", base+"/statement", nil, nil)
		refunds := 0
		for _, it := range feed["items"].([]any) {
			if it.(map[string]any)["type"] == "CARD_REFUND" {
				refunds++
			}
		}
		if refunds == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("statement refunds = %d: %v", refunds, feed)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestCreditCardDispute(t *testing.T) {
	ana := login(t, "ana-disputa-credito-"+uuid.NewString()[:8])
	_, acc := ana.call("POST", "/v1/accounts", map[string]string{"holder_name": "Ana Souza"}, idem())
	base := "/v1/accounts/" + acc["id"].(string)
	ana.call("POST", base+"/credit", map[string]any{"closing_day": 10}, idem())
	_, card := ana.call("POST", base+"/cards", map[string]string{"kind": "VIRTUAL"}, idem())
	cardBase := base + "/cards/" + card["id"].(string)
	_, d := ana.call("POST", cardBase+"/reveal", nil, ana.stepUp())
	_, a := ana.call("POST", "/v1/sandbox/card-network/authorizations", map[string]any{
		"pan": d["pan"], "expiry_month": d["expiry_month"], "expiry_year": d["expiry_year"], "cvv": d["cvv"],
		"amount": "120.00", "merchant_name": "ACADEMIA", "mcc": "7997", "country": "BR", "channel": "ONLINE", "function": "CREDIT",
	}, nil)
	ana.call("POST", "/v1/sandbox/card-network/authorizations/"+a["id"].(string)+"/clear", map[string]any{}, nil)

	_, dispute := ana.call("POST", cardBase+"/purchases/"+a["id"].(string)+"/disputes",
		map[string]string{"reason": "CANCELLED", "amount": "40.00", "description": "Cancelei o plano"}, nil)
	staff := analyst(t, analystEmail, analystSecret)
	if status, won := staff.call("POST", "/v1/backoffice/disputes/"+dispute["id"].(string)+"/decide", map[string]any{"won": true}, nil); status != 200 || won["status"] != "WON" {
		t.Fatalf("accept: %d %v", status, won)
	}
	_, line := ana.call("GET", base+"/credit", nil, nil)
	if amountOf(line["used"]) != "80.00" {
		t.Fatalf("credit line after the refund = %v", line)
	}
	_, invoices := ana.call("GET", base+"/credit/invoices", nil, nil)
	inv := invoices["invoices"].([]any)[0].(map[string]any)
	if amountOf(inv["total"]) != "80.00" {
		t.Fatalf("invoice after the refund = %v", inv)
	}
}

// A dispute the bank accepted can be re-presented by the merchant, go to
// arbitration and be decided once; the customer keeps the money either way
// (the bank absorbs a loss) and no replay moves money again.
func TestDisputeRepresentmentAndArbitration(t *testing.T) {
	ana := login(t, "ana-reapresenta-"+uuid.NewString()[:8])
	_, acc := ana.call("POST", "/v1/accounts", map[string]string{"holder_name": "Ana Souza"}, idem())
	accID := acc["id"].(string)
	base := "/v1/accounts/" + accID
	key := "ana." + uuid.NewString()[:8] + "@example.com"
	ana.call("POST", base+"/pix/keys", map[string]string{"type": "EMAIL", "value": key}, nil)
	ana.call("POST", "/v1/sandbox/pix-in", map[string]string{"key": key, "amount": "200.00"}, nil)
	_, card := ana.call("POST", base+"/cards", map[string]string{"kind": "VIRTUAL"}, idem())
	cardBase := base + "/cards/" + card["id"].(string)
	_, d := ana.call("POST", cardBase+"/reveal", nil, ana.stepUp())
	_, a := ana.call("POST", "/v1/sandbox/card-network/authorizations", map[string]any{
		"pan": d["pan"], "expiry_month": d["expiry_month"], "expiry_year": d["expiry_year"], "cvv": d["cvv"],
		"amount": "80.00", "merchant_name": "LOJA REAPRESENTA", "mcc": "5732", "country": "BR", "channel": "ONLINE", "function": "DEBIT",
	}, nil)
	purchase := a["id"].(string)
	ana.call("POST", "/v1/sandbox/card-network/authorizations/"+purchase+"/clear", map[string]any{}, nil)
	available := func() string {
		_, bal := ana.call("GET", base+"/balance", nil, nil)
		return amountOf(bal["available"])
	}

	_, dispute := ana.call("POST", cardBase+"/purchases/"+purchase+"/disputes", map[string]string{"reason": "NOT_RECEIVED"}, nil)
	id := dispute["id"].(string)
	path := "/v1/backoffice/disputes/" + id
	staff := analyst(t, analystEmail, analystSecret)
	reviewer := analyst(t, reviewerEmail, reviewerSecret)
	if status, won := staff.call("POST", path+"/decide", map[string]any{"won": true}, nil); status != 200 || won["case_stage"] != "CHARGEBACK_DECIDED" {
		t.Fatalf("accept: %d %v", status, won)
	}
	if got := available(); got != "200.00" {
		t.Fatalf("balance after the accepted dispute = %s", got)
	}
	hdr := func() map[string]string { return map[string]string{"Idempotency-Key": uuid.NewString()} }

	// Customers cannot move the case; every write needs an Idempotency-Key and a reason.
	if status, _ := ana.call("POST", path+"/representment", map[string]any{"reason": "x"}, hdr()); status != 403 {
		t.Fatalf("customer representment: %d", status)
	}
	if status, body := staff.call("POST", path+"/representment", map[string]any{"reason": "Entrega comprovada"}, nil); status != 400 || errCode(body) != "IDEMPOTENCY_KEY_REQUIRED" {
		t.Fatalf("representment without a key: %d %v", status, body)
	}
	if status, _ := staff.call("POST", path+"/arbitration", map[string]any{"reason": "cedo demais"}, hdr()); status != 422 {
		t.Fatalf("arbitration before representment: %d", status)
	}

	// Representment, replayed with the same key and body: one transition, same answer.
	repKey := map[string]string{"Idempotency-Key": "rep-" + uuid.NewString()}
	status, rep := staff.call("POST", path+"/representment", map[string]any{"reason": "Entrega comprovada"}, repKey)
	if status != 200 || rep["dispute"].(map[string]any)["case_stage"] != "REPRESENTMENT" {
		t.Fatalf("representment: %d %v", status, rep)
	}
	if status, again := staff.call("POST", path+"/representment", map[string]any{"reason": "Entrega comprovada"}, repKey); status != 200 || again["dispute"].(map[string]any)["version"] != rep["dispute"].(map[string]any)["version"] {
		t.Fatalf("representment replay: %d %v", status, again)
	}
	if status, body := staff.call("POST", path+"/representment", map[string]any{"reason": "Outro motivo"}, repKey); status != 409 || errCode(body) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("same key, other body: %d %v", status, body)
	}
	if got := available(); got != "200.00" {
		t.Fatalf("balance during representment = %s", got)
	}

	// Arbitration, then the final decision by someone who did not decide or re-present.
	arbKey := map[string]string{"Idempotency-Key": "arb-" + uuid.NewString()}
	if status, arb := staff.call("POST", path+"/arbitration", map[string]any{"reason": "Cliente mantém a versão"}, arbKey); status != 200 || arb["case_stage"] != "ARBITRATION" {
		t.Fatalf("arbitration: %d %v", status, arb)
	}
	finalKey := map[string]string{"Idempotency-Key": "fin-" + uuid.NewString()}
	if status, body := staff.call("POST", path+"/arbitration/decide", map[string]any{"won": false, "reason": "mesma pessoa"}, hdr()); status != 422 || errCode(body) != "SEGREGATION_OF_DUTIES" {
		t.Fatalf("same analyst deciding: %d %v", status, body)
	}
	for i := range 2 { // the second call is a replay
		status, final := reviewer.call("POST", path+"/arbitration/decide", map[string]any{"won": false, "reason": "Rede deu razão ao estabelecimento"}, finalKey)
		if status != 200 || final["case_stage"] != "FINAL" || final["final_outcome"] != "LOST" {
			t.Fatalf("final decision (call %d): %d %v", i, status, final)
		}
	}
	// A different key after the case is final is refused, not applied again.
	if status, _ := reviewer.call("POST", path+"/arbitration/decide", map[string]any{"won": true, "reason": "tarde"}, hdr()); status != 422 {
		t.Fatalf("decision after final: %d", status)
	}
	// The customer keeps the refund exactly once, whatever the outcome.
	if got := available(); got != "200.00" {
		t.Fatalf("balance after a lost arbitration = %s", got)
	}
	// The bank absorbed the loss: exactly one balanced entry, card-dispute-loss -> card-clearing.
	entries := disputeLossEntries(t, id)
	if len(entries) != 1 || !strings.HasPrefix(entries[0].GetIdempotencyKey(), "card-dispute-loss:") || len(entries[0].GetPostings()) != 2 {
		t.Fatalf("loss entries = %v", entries)
	}
	for _, p := range entries[0].GetPostings() {
		switch p.GetAccountId() {
		case cardDisputeLossAccount:
			if p.GetAmount().GetMinorUnits() != -8000 {
				t.Fatalf("loss posting = %v", p)
			}
		case cardClearingAccount:
			if p.GetAmount().GetMinorUnits() != 8000 {
				t.Fatalf("clearing posting = %v", p)
			}
		default:
			t.Fatalf("unexpected account in loss entry: %v", p)
		}
	}
	_, mine := ana.call("GET", base+"/disputes", nil, nil)
	for _, k := range []string{"decided_by", "representment_by", "arbitration_by", "final_decided_by", "final_decision_reason"} {
		if _, leaked := mine["disputes"].([]any)[0].(map[string]any)[k]; leaked {
			t.Fatalf("customer dispute list leaks %s", k)
		}
	}
	if list := mine["disputes"].([]any); len(list) != 1 || list[0].(map[string]any)["case_stage"] != "FINAL" || list[0].(map[string]any)["final_outcome"] != "LOST" {
		t.Fatalf("customer disputes = %v", mine)
	}
	got := actions(staff, accID)
	want := []string{"DISPUTE_ACCEPT", "DISPUTE_REPRESENTMENT", "DISPUTE_ARBITRATION_START"}
	for _, w := range want {
		found := false
		for _, g := range got {
			found = found || g == w
		}
		if !found {
			t.Fatalf("account trail %v lacks %s", got, w)
		}
	}

	// The customer was told, in Portuguese, at each step.
	wantTitles := map[string]bool{"Estabelecimento reapresentou a cobrança": false, "Contestação em arbitragem": false, "Arbitragem decidida contra a contestação": false}
	deadline := time.Now().Add(15 * time.Second)
	for {
		_, list := ana.call("GET", "/v1/notifications", nil, nil)
		for _, n := range list["notifications"].([]any) {
			if _, ok := wantTitles[n.(map[string]any)["title"].(string)]; ok {
				wantTitles[n.(map[string]any)["title"].(string)] = true
			}
		}
		all := true
		for _, ok := range wantTitles {
			all = all && ok
		}
		if all {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("notifications missing: %v", wantTitles)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
