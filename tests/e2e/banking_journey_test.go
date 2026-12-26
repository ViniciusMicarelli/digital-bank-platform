//go:build e2e

package e2e

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// These journeys deliberately use only the public API. The sandbox supplies
// external funding; balances, Pix records and Kafka projections are real.
func TestDynamicQRBankingJourney(t *testing.T) {
	started := time.Now().In(time.FixedZone("BRT", -3*3600)).Format(time.DateOnly)
	payer := journeyCustomer(t, "Ana Souza", "200.00")
	shop := journeyCustomer(t, "Loja Centro", "")
	qr := journeyCharge(t, shop, "37.45")
	payload := qr["payload"].(string)
	decoded := journeyCall(t, payer.c, "POST", "/v1/pix/qr-codes/decode", map[string]string{"payload": payload}, nil, 200)
	if decoded["txid"] != qr["txid"] || decoded["key"] != shop.key || decoded["one_time"] != true ||
		decoded["issued_here"] != true || amountOf(decoded["amount"]) != "37.45" ||
		decoded["receiver"].(map[string]any)["name"] != "Loja Centro" {
		t.Fatalf("decoded charge: %v", decoded)
	}

	path := "/v1/accounts/" + payer.account + "/pix/qr-payments"
	body := map[string]string{"payload": payload}
	key := idem()
	paid := journeyCall(t, payer.c, "POST", path, body, key, 201)
	if paid["status"] != "COMPLETED" || paid["qr_txid"] != qr["txid"] || amountOf(paid["amount"]) != "37.45" {
		t.Fatalf("payment: %v", paid)
	}
	for range 3 {
		// The one-time charge is already unavailable, but a retry still returns
		// the original completed transfer, including its identifier and E2E ID.
		again := journeyCall(t, payer.c, "POST", path, body, key, 201)
		if !reflect.DeepEqual(again, paid) {
			t.Fatalf("retry changed payment: first=%v again=%v", paid, again)
		}
	}
	for _, changed := range []map[string]string{
		{"payload": payload, "description": "Different order"},
		{"payload": payload, "amount": "37.45"}, // omitted amount is a different request
		{"payload": payload + "changed"},
	} {
		conflict := journeyCall(t, payer.c, "POST", path, changed, key, 409)
		if errorCode(conflict) != "IDEMPOTENCY_CONFLICT" {
			t.Fatalf("changed retry: %v", conflict)
		}
	}
	// The gateway scopes keys per customer: the same header is a new request
	// for another customer, who must not receive the cached payment.
	conflict := journeyCall(t, shop.c, "POST", "/v1/accounts/"+shop.account+"/pix/qr-payments", body, key, 422)
	if errorCode(conflict) != "QR_CODE_UNAVAILABLE" {
		t.Fatalf("cross-payer retry: %v", conflict)
	}
	unavailable := journeyCall(t, payer.c, "POST", path, body, idem(), 422)
	if errorCode(unavailable) != "QR_CODE_UNAVAILABLE" {
		t.Fatalf("second payment: %v", unavailable)
	}
	journeyBalance(t, payer, "162.55")
	journeyBalance(t, shop, "37.45")

	incoming := journeyTransfers(t, shop, "incoming", 1)[0]
	if incoming["end_to_end_id"] != paid["end_to_end_id"] || amountOf(incoming["amount"]) != "37.45" ||
		incoming["counterparty"].(map[string]any)["name"] != "Ana Souza" {
		t.Fatalf("receiver's Pix: %v", incoming)
	}
	refundPath := "/v1/accounts/" + shop.account + "/pix/transfers/" + incoming["id"].(string) + "/refunds"
	refundBody := map[string]string{"amount": "12.34", "reason": "Order adjustment"}
	refundKey := idem()
	refund := journeyCall(t, shop.c, "POST", refundPath, refundBody, refundKey, 201)
	if refund["status"] != "COMPLETED" || refund["refund_of"] != incoming["id"] {
		t.Fatalf("refund: %v", refund)
	}
	if again := journeyCall(t, shop.c, "POST", refundPath, refundBody, refundKey, 201); !reflect.DeepEqual(again, refund) {
		t.Fatalf("refund retry: first=%v again=%v", refund, again)
	}
	tooLarge := journeyCall(t, shop.c, "POST", refundPath, map[string]string{"amount": "25.12"}, idem(), 422)
	if errorCode(tooLarge) != "REFUND_TOO_LARGE" {
		t.Fatalf("over-refund: %v", tooLarge)
	}
	journeyBalance(t, payer, "174.89")
	journeyBalance(t, shop, "25.11")
	journeyTransfers(t, payer, "outgoing", 1)
	journeyTransfers(t, shop, "outgoing", 1)
	journeyTransfers(t, payer, "incoming", 2) // funding plus the refund
	updated := journeyTransfers(t, shop, "incoming", 1)[0]
	if amountOf(updated["refunded"]) != "12.34" {
		t.Fatalf("refunded total: %v", updated)
	}

	// Assert exact sets by E2E ID, not just item counts or newest timestamps.
	// Each account sees its own side of the same transaction once.
	payerItems := journeyStatement(t, payer, map[string]journeyMovement{
		paid["end_to_end_id"].(string):   {"PIX", "DEBIT", "37.45", "Loja Centro"},
		refund["end_to_end_id"].(string): {"PIX_REFUND", "CREDIT", "12.34", "Loja Centro"},
	}, "200.00")
	shopItems := journeyStatement(t, shop, map[string]journeyMovement{
		paid["end_to_end_id"].(string):   {"PIX", "CREDIT", "37.45", "Ana Souza"},
		refund["end_to_end_id"].(string): {"PIX_REFUND", "DEBIT", "12.34", "Ana Souza"},
	}, "")
	for _, item := range shopItems {
		for _, other := range payerItems {
			if item["end_to_end_id"] == other["end_to_end_id"] && item["transaction_id"] != other["transaction_id"] {
				t.Fatalf("the two sides must reference one transaction: %v %v", item, other)
			}
		}
	}
	for _, u := range []customer{payer, shop} {
		other := shop
		items := payerItems
		if u.account == shop.account {
			other, items = payer, shopItems
		}
		for _, item := range items {
			rcPath := "/v1/accounts/" + u.account + "/statement/" + item["id"].(string) + "/receipt"
			rc := journeyCall(t, u.c, "GET", rcPath, nil, nil, 200)
			if !reflect.DeepEqual(rc["item"], item) || rc["authentication_code"] == "" {
				t.Fatalf("receipt differs from statement: %v", rc)
			}
			journeyCall(t, other.c, "GET", rcPath, nil, nil, 404)
			// Public verification of a bank-issued code is functional coverage;
			// the public receipt must preserve amounts and mask customer names.
			public := &client{t: t, base: u.c.base}
			verified := journeyCall(t, public, "GET", "/v1/receipts/"+rc["authentication_code"].(string), nil, nil, 200)
			v := verified["item"].(map[string]any)
			if v["id"] != item["id"] || v["end_to_end_id"] != item["end_to_end_id"] ||
				!reflect.DeepEqual(v["amount"], item["amount"]) || verified["holder_name"] == rc["holder_name"] ||
				v["counterparty_name"] == item["counterparty_name"] {
				t.Fatalf("public receipt: %v", verified)
			}
		}
		journeyCSV(t, u, started, items)
		journeyCall(t, other.c, "GET", "/v1/accounts/"+u.account+"/statement", nil, nil, 404)
	}
}

func TestDynamicQRBankingInsufficientFunds(t *testing.T) {
	payer := journeyCustomer(t, "Ana Souza", "")
	shop := journeyCustomer(t, "Loja Centro", "")
	qr := journeyCharge(t, shop, "10.01")
	path := "/v1/accounts/" + payer.account + "/pix/qr-payments"
	body := map[string]string{"payload": qr["payload"].(string)}
	key := idem()
	failed := journeyCall(t, payer.c, "POST", path, body, key, 422)
	if errorCode(failed) != "INSUFFICIENT_FUNDS" {
		t.Fatalf("unfunded payment: %v", failed)
	}
	journeyBalance(t, payer, "0.00")
	journeyBalance(t, shop, "0.00")
	journeyCall(t, payer.c, "POST", "/v1/sandbox/pix-in", map[string]string{"key": payer.key, "amount": "20.00"}, nil, 201)
	// Funding does not turn an old failed request into a new debit.
	again := journeyCall(t, payer.c, "POST", path, body, key, 422)
	if errorCode(again) != "INSUFFICIENT_FUNDS" {
		t.Fatalf("failed retry after funding: %v", again)
	}
	journeyBalance(t, payer, "20.00")
	paid := journeyCall(t, payer.c, "POST", path, body, idem(), 201)
	if paid["status"] != "COMPLETED" || paid["qr_txid"] != qr["txid"] {
		t.Fatalf("released charge cannot be paid: %v", paid)
	}
	journeyBalance(t, payer, "9.99")
	journeyBalance(t, shop, "10.01")
	journeyStatement(t, payer, map[string]journeyMovement{
		paid["end_to_end_id"].(string): {"PIX", "DEBIT", "10.01", "Loja Centro"},
	}, "20.00")
	journeyStatement(t, shop, map[string]journeyMovement{
		paid["end_to_end_id"].(string): {"PIX", "CREDIT", "10.01", "Ana Souza"},
	}, "")
}

type journeyMovement struct{ kind, direction, amount, name string }

func journeyCall(t *testing.T, c *client, method, path string, body any, headers map[string]string, want int) map[string]any {
	t.Helper()
	status, out, err := journeyRequest(c, method, path, body, headers)
	if err != nil || status != want {
		t.Fatalf("%s %s: status=%d want=%d err=%v body=%v", method, path, status, want, err, out)
	}
	return out
}

// Return errors to the caller so concurrent workers never call testing.Fatal.
func journeyRequest(c *client, method, path string, body any, headers map[string]string) (int, map[string]any, error) {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return 0, nil, err
		}
	}
	req, err := http.NewRequest(method, c.base+path, &buf)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	var out map[string]any
	err = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out, err
}

func journeyCustomer(t *testing.T, name, fund string) customer {
	t.Helper()
	slug := strings.ToLower(strings.ReplaceAll(name, " ", "."))
	c := login(t, slug+"-journey-"+uuid.NewString()[:8])
	body := map[string]string{"holder_name": name}
	key := idem()
	acc := journeyCall(t, c, "POST", "/v1/accounts", body, key, 201)
	if again := journeyCall(t, c, "POST", "/v1/accounts", body, key, 201); acc["id"] != again["id"] {
		t.Fatalf("account opening retry: %v %v", acc, again)
	}
	u := customer{c: c, account: acc["id"].(string), key: slug + "." + uuid.NewString()[:8] + "@example.com"}
	journeyCall(t, c, "POST", "/v1/accounts/"+u.account+"/pix/keys", map[string]string{"type": "EMAIL", "value": u.key}, nil, 201)
	if fund != "" {
		journeyCall(t, c, "POST", "/v1/sandbox/pix-in", map[string]string{"key": u.key, "amount": fund, "payer_name": "External Company"}, nil, 201)
	}
	return u
}

func journeyCharge(t *testing.T, shop customer, amount string) map[string]any {
	t.Helper()
	return journeyCall(t, shop.c, "POST", "/v1/accounts/"+shop.account+"/pix/qr-codes", map[string]any{
		"key": shop.key, "amount": amount, "description": "Order journey", "one_time": true, "dynamic": true, "expires_in_seconds": 600,
	}, nil, 201)
}

func journeyBalance(t *testing.T, u customer, want string) {
	t.Helper()
	b := journeyCall(t, u.c, "GET", "/v1/accounts/"+u.account+"/balance", nil, nil, 200)
	if amountOf(b["available"]) != want || amountOf(b["posted"]) != want || amountOf(b["pending"]) != "0.00" {
		t.Fatalf("balance: got=%v want posted=available=%s pending=0", b, want)
	}
}

func journeyTransfers(t *testing.T, u customer, direction string, want int) []map[string]any {
	t.Helper()
	body := journeyCall(t, u.c, "GET", "/v1/accounts/"+u.account+"/pix/transfers?direction="+direction, nil, nil, 200)
	items, _ := body["transfers"].([]any)
	if len(items) != want || body["next_cursor"] != "" {
		t.Fatalf("%s Pix records: want=%d body=%v", direction, want, body)
	}
	var out []map[string]any
	for _, item := range items {
		out = append(out, item.(map[string]any))
	}
	return out
}

// Walk every cursor with page size 1, rejecting cycles and duplicate IDs. Poll
// for late account-name events, then assert the complete set in the caller.
func journeyStatement(t *testing.T, u customer, want map[string]journeyMovement, funding string) []map[string]any {
	t.Helper()
	count := len(want)
	if funding != "" {
		count++
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		var items []map[string]any
		cursor := ""
		seen := map[string]bool{}
		for page := 0; ; page++ {
			if page > count {
				t.Fatal("statement pagination did not terminate")
			}
			body := journeyCall(t, u.c, "GET", "/v1/accounts/"+u.account+"/statement?limit=1&cursor="+url.QueryEscape(cursor), nil, nil, 200)
			list, _ := body["items"].([]any)
			if len(list) > 1 {
				t.Fatalf("page size ignored: %v", body)
			}
			for _, raw := range list {
				item := raw.(map[string]any)
				id := item["id"].(string)
				if seen[id] {
					t.Fatalf("duplicate statement item across cursors: %v", item)
				}
				seen[id] = true
				items = append(items, item)
			}
			cursor, _ = body["next_cursor"].(string)
			if cursor == "" {
				break
			}
		}
		ready := len(items) == count
		for _, item := range items {
			ready = ready && item["counterparty_name"] != ""
		}
		if ready {
			found := map[string]bool{}
			for _, item := range items {
				e2e, _ := item["end_to_end_id"].(string)
				if e2e == "" || item["transaction_id"] == "" {
					t.Fatalf("missing movement identifiers: %v", item)
				}
				m, ok := want[e2e]
				if funding != "" && item["type"] == "PIX_IN" && !ok && item["direction"] == "CREDIT" &&
					amountOf(item["amount"]) == funding && e2e != "" {
					continue
				}
				if !ok || found[e2e] || item["type"] != m.kind || item["direction"] != m.direction ||
					amountOf(item["amount"]) != m.amount || item["counterparty_name"] != m.name {
					t.Fatalf("unexpected statement item: %v (expected %v)", item, want)
				}
				found[e2e] = true
			}
			if len(found) != len(want) {
				t.Fatalf("missing movements: found=%v want=%v", found, want)
			}
			return items
		}
		if len(items) > count || time.Now().After(deadline) {
			t.Fatalf("statement did not converge to %d items: %v", count, items)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func journeyCSV(t *testing.T, u customer, from string, items []map[string]any) {
	t.Helper()
	to := time.Now().In(time.FixedZone("BRT", -3*3600)).Format(time.DateOnly)
	req, err := http.NewRequest("GET", u.c.base+"/v1/accounts/"+u.account+"/statement.csv?from="+from+"&to="+to, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+u.c.token)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil || resp.StatusCode != 200 || !bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) {
		t.Fatalf("CSV: status=%d err=%v body=%q", resp.StatusCode, err, data)
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(data), "\ufeff")))
	r.Comma = ';'
	rows, err := r.ReadAll()
	if err != nil || len(rows) != len(items)+1 {
		t.Fatalf("CSV rows=%v err=%v", rows, err)
	}
	wantHeader := []string{"Data", "Hora", "Tipo", "Descrição", "Contraparte", "Valor (R$)", "ID Pix"}
	if !reflect.DeepEqual(rows[0], wantHeader) {
		t.Fatalf("CSV header: %v", rows[0])
	}
	for i, row := range rows[1:] {
		item := items[len(items)-1-i] // export is oldest first
		amount := strings.Replace(amountOf(item["amount"]), ".", ",", 1)
		if item["direction"] == "DEBIT" {
			amount = "-" + amount
		}
		if row[3] != item["description"] || row[4] != item["counterparty_name"] || row[5] != amount || row[6] != item["end_to_end_id"] {
			t.Fatalf("CSV row=%v statement=%v", row, item)
		}
	}
}

// Race independent payers with independent keys against one charge. A start
// barrier sends both HTTP requests together; no testing.Fatal runs in workers.
func TestDynamicQRBankingCompetingPayers(t *testing.T) {
	payers := []customer{journeyCustomer(t, "Ana Souza", "50.00"), journeyCustomer(t, "Bruno Lima", "50.00")}
	shop := journeyCustomer(t, "Loja Centro", "")
	qr := journeyCharge(t, shop, "10.00")
	type result struct {
		payer  int
		status int
		body   map[string]any
		err    error
	}
	start := make(chan struct{})
	results := make(chan result, len(payers))
	keys := []map[string]string{idem(), idem()}
	for i, payer := range payers {
		go func() {
			r := result{payer: i}
			defer func() { results <- r }()
			<-start
			r.status, r.body, r.err = journeyRequest(payer.c, "POST", "/v1/accounts/"+payer.account+"/pix/qr-payments",
				map[string]any{"payload": qr["payload"]}, keys[i])
		}()
	}
	close(start)
	winner := -1
	var paid map[string]any
	for range payers {
		r := <-results
		if r.err != nil {
			t.Fatalf("payer %d: %v", r.payer, r.err)
		}
		switch {
		case r.status == 201 && r.body["status"] == "COMPLETED":
			if winner != -1 {
				t.Fatalf("two successful payers: %v and %v", paid, r.body)
			}
			winner, paid = r.payer, r.body
		case r.status == 422 && errorCode(r.body) == "QR_CODE_UNAVAILABLE":
		default:
			t.Fatalf("unexpected competing result: %d %v", r.status, r.body)
		}
	}
	if winner == -1 {
		t.Fatal("neither payer completed")
	}
	for i, payer := range payers {
		want := "50.00"
		if i == winner {
			want = "40.00"
			again := journeyCall(t, payer.c, "POST", "/v1/accounts/"+payer.account+"/pix/qr-payments", map[string]any{"payload": qr["payload"]}, keys[i], 201)
			if again["id"] != paid["id"] {
				t.Fatalf("winner's retry: %v", again)
			}
		}
		journeyBalance(t, payer, want)
	}
	journeyBalance(t, shop, "10.00")
	journeyTransfers(t, shop, "incoming", 1)
	names := []string{"Ana Souza", "Bruno Lima"}
	journeyStatement(t, shop, map[string]journeyMovement{
		paid["end_to_end_id"].(string): {"PIX", "CREDIT", "10.00", names[winner]},
	}, "")
}
