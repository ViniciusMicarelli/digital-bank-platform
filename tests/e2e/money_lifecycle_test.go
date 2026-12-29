//go:build e2e

package e2e

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	ledgerv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/ledger/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
)

// TestCustomerMoneyLifecycle follows the same money through independent services.
// Unlike per-feature smoke tests, every stage reconciles all customer balances,
// and the final statement is checked against the ledger's immutable postings.
// All writes use the public API; gRPC is used only for independent accounting
// assertions. No seeded customers, staff sessions, or database access are needed.
func TestCustomerMoneyLifecycle(t *testing.T) {
	s := connect(t)
	ana := signup(t, "ana-lifecycle-"+uuid.NewString()[:8])
	lifecycleCall(t, ana, "POST", "/v1/accounts", map[string]string{}, idem(), 422, "KYC_REQUIRED")
	ana.onboard("Ana Souza")
	bruno := login(t, "bruno-lifecycle-"+uuid.NewString()[:8])
	accountKey := idem()
	a := lifecycleCall(t, ana, "POST", "/v1/accounts", map[string]string{}, accountKey, 201, "")
	if again := lifecycleCall(t, ana, "POST", "/v1/accounts", map[string]string{}, accountKey, 201, ""); again["id"] != a["id"] {
		t.Fatal("opening retry created another account")
	}
	b := lifecycleCall(t, bruno, "POST", "/v1/accounts", map[string]string{}, idem(), 201, "")
	anaID, brunoID := a["id"].(string), b["id"].(string)
	aPath, bPath := "/v1/accounts/"+anaID, "/v1/accounts/"+brunoID
	anaKey, brunoKey := uuid.NewString()+"@example.com", uuid.NewString()+"@example.com"
	lifecycleCall(t, ana, "POST", aPath+"/pix/keys", map[string]string{"type": "EMAIL", "value": anaKey}, nil, 201, "")
	lifecycleCall(t, bruno, "POST", bPath+"/pix/keys", map[string]string{"type": "EMAIL", "value": brunoKey}, nil, 201, "")
	lifecycleCall(t, ana, "POST", "/v1/sandbox/pix-in", map[string]string{"key": anaKey, "amount": "500.00"}, nil, 201, "")
	lifecycleBalances(t, s, map[string]int64{anaID: 50_000, brunoID: 0})

	t.Log("funded: saving and withdrawing preserve the total down to the centavo")
	box := lifecycleCall(t, ana, "POST", aPath+"/savings", map[string]string{"name": "Reserva"}, idem(), 201, "")
	boxID := box["id"].(string)
	boxPath := aPath + "/savings/" + boxID
	depositKey := idem()
	for range 2 {
		lifecycleCall(t, ana, "POST", boxPath+"/deposits", map[string]string{"amount": "123.45"}, depositKey, 200, "")
	}
	lifecycleBalances(t, s, map[string]int64{anaID: 37_655, brunoID: 0, boxID: 12_345})
	lifecycleCall(t, ana, "POST", boxPath+"/deposits", map[string]string{"amount": "376.56"}, idem(), 422, "INSUFFICIENT_FUNDS")
	lifecycleCall(t, ana, "POST", boxPath+"/withdrawals", map[string]string{"amount": "123.46"}, idem(), 422, "INSUFFICIENT_FUNDS")
	lifecycleCall(t, bruno, "POST", boxPath+"/withdrawals", map[string]string{"amount": "1.00"}, idem(), 404, "")
	lifecycleBalances(t, s, map[string]int64{anaID: 37_655, brunoID: 0, boxID: 12_345})
	withdrawKey := idem()
	for range 2 {
		lifecycleCall(t, ana, "POST", boxPath+"/withdrawals", map[string]string{"amount": "23.45"}, withdrawKey, 200, "")
	}
	lifecycleBalances(t, s, map[string]int64{anaID: 40_000, brunoID: 0, boxID: 10_000})

	t.Log("same-bank Pix and its partial refund move money exactly once on each side")
	pixKey := idem()
	var sent map[string]any
	for range 2 {
		paid := lifecycleCall(t, ana, "POST", aPath+"/pix/transfers", map[string]string{"key": brunoKey, "amount": "60.00"}, pixKey, 201, "")
		if sent != nil && paid["id"] != sent["id"] {
			t.Fatal("Pix retry created another transfer")
		}
		sent = paid
	}
	lifecycleBalances(t, s, map[string]int64{anaID: 34_000, brunoID: 6_000, boxID: 10_000})
	list := lifecycleCall(t, bruno, "GET", bPath+"/pix/transfers?direction=incoming", nil, nil, 200, "")
	incoming := list["transfers"].([]any)
	if len(incoming) != 1 {
		t.Fatalf("received Pix count = %d, want 1", len(incoming))
	}
	in := incoming[0].(map[string]any)
	if in["end_to_end_id"] != sent["end_to_end_id"] || in["status"] != "COMPLETED" {
		t.Fatal("received Pix does not match the completed payment")
	}
	refundPath := bPath + "/pix/transfers/" + in["id"].(string) + "/refunds"
	refundKey := idem()
	var refund map[string]any
	for range 2 {
		returned := lifecycleCall(t, bruno, "POST", refundPath, map[string]string{"amount": "25.00"}, refundKey, 201, "")
		if returned["refund_of"] != in["id"] || refund != nil && returned["id"] != refund["id"] {
			t.Fatal("refund lineage or retry identity changed")
		}
		refund = returned
	}
	lifecycleCall(t, bruno, "POST", refundPath, map[string]string{"amount": "35.01"}, idem(), 422, "REFUND_TOO_LARGE")
	lifecycleBalances(t, s, map[string]int64{anaID: 36_500, brunoID: 3_500, boxID: 10_000})

	t.Log("closing refuses money left, then returns savings and drains the account")
	check := lifecycleCall(t, ana, "GET", aPath+"/closure", nil, nil, 200, "")
	var blockers []string
	for _, v := range check["blockers"].([]any) {
		blockers = append(blockers, v.(map[string]any)["code"].(string))
	}
	slices.Sort(blockers)
	if check["can_close"] != false || !reflect.DeepEqual(blockers, []string{"BALANCE", "SAVINGS"}) {
		t.Fatalf("closure blockers = %v, can_close = %v", blockers, check["can_close"])
	}
	lifecycleCall(t, ana, "POST", aPath+"/close", map[string]string{}, withKey(ana.stepUp()), 409, "CLOSURE_BLOCKED")
	closeBoxKey := idem()
	for range 2 {
		closed := lifecycleCall(t, ana, "DELETE", boxPath, nil, closeBoxKey, 200, "")
		if closed["status"] != "CLOSED" {
			t.Fatal("savings box did not close")
		}
	}
	lifecycleBalances(t, s, map[string]int64{anaID: 46_500, brunoID: 3_500, boxID: 0})
	drainKey := idem()
	for range 2 {
		lifecycleCall(t, ana, "POST", aPath+"/transfers", map[string]string{"to_account_id": brunoID, "amount": "465.00"}, drainKey, 201, "")
	}
	lifecycleBalances(t, s, map[string]int64{anaID: 0, brunoID: 50_000, boxID: 0})

	// Leave an empty box and a card for the closure orchestrator and event
	// consumers to cancel. This also checks that their cleanup moves no money.
	empty := lifecycleCall(t, ana, "POST", aPath+"/savings", map[string]string{"name": "Vazia"}, idem(), 201, "")
	card := lifecycleCall(t, ana, "POST", aPath+"/cards", map[string]string{"kind": "VIRTUAL"}, idem(), 201, "")
	lifecycleCall(t, bruno, "POST", aPath+"/close", map[string]string{}, withKey(bruno.stepUp()), 404, "")
	// Closing closes the customer's credentials, so a new step-up is
	// refused afterwards; the 5-minute step-up JWT already issued stays
	// valid. Keep it for the retry below.
	closeHeaders := withKey(ana.stepUp())
	closed := lifecycleCall(t, ana, "POST", aPath+"/close", map[string]string{"reason": "Teste de ciclo completo"}, closeHeaders, 200, "")
	if closed["status"] != "CLOSED" {
		t.Fatal("account did not close")
	}
	lifecycleCall(t, ana, "POST", aPath+"/close", map[string]string{"reason": "Teste de ciclo completo"}, closeHeaders, 200, "")
	lifecycleCall(t, ana, "POST", aPath+"/close", map[string]string{}, mergeHeaders(closeHeaders, idem()), 409, "IDEMPOTENCY_CONFLICT")
	lifecycleAwait(t, "account.closed consumers", func() bool {
		keys := lifecycleCall(t, ana, "GET", aPath+"/pix/keys", nil, nil, 200, "")
		cards := lifecycleCall(t, ana, "GET", aPath+"/cards", nil, nil, 200, "")
		for _, v := range cards["cards"].([]any) {
			c := v.(map[string]any)
			if c["id"] == card["id"] && c["status"] == "CANCELLED" && len(keys["keys"].([]any)) == 0 {
				return true
			}
		}
		return false
	})
	emptyBox := lifecycleCall(t, ana, "GET", aPath+"/savings/"+empty["id"].(string), nil, nil, 200, "")
	if emptyBox["status"] != "CLOSED" {
		t.Fatal("closure did not close the empty savings box")
	}
	lifecycleBalances(t, s, map[string]int64{anaID: 0, brunoID: 50_000, boxID: 0, empty["id"].(string): 0})

	t.Log("closed-account history reconciles with every immutable journal entry")
	lifecycleStatement(t, ana, aPath, []string{
		"PIX_IN:CREDIT:500.00", "SAVINGS_DEPOSIT:DEBIT:123.45", "SAVINGS_WITHDRAWAL:CREDIT:23.45",
		"PIX:DEBIT:60.00", "PIX_REFUND:CREDIT:25.00", "SAVINGS_WITHDRAWAL:CREDIT:100.00", "INTERNAL_TRANSFER:DEBIT:465.00",
	}, 0)
	lifecycleStatement(t, bruno, bPath, []string{"PIX:CREDIT:60.00", "PIX_REFUND:DEBIT:25.00", "INTERNAL_TRANSFER:CREDIT:465.00"}, 50_000)
	lifecycleLedger(t, s, anaID, []int64{50_000, -12_345, 2_345, -6_000, 2_500, 10_000, -46_500}, 0)
	lifecycleLedger(t, s, brunoID, []int64{6_000, -2_500, 46_500}, 50_000)
	lifecycleLedger(t, s, boxID, []int64{12_345, -2_345, -10_000}, 0)
}

func lifecycleCall(t *testing.T, c *client, method, path string, body any, headers map[string]string, want int, code string) map[string]any {
	t.Helper()
	status, got := c.call(method, path, body, headers)
	if status != want || code != "" && errorCode(got) != code {
		t.Fatalf("%s %s: status=%d code=%q, want %d %q", method, path, status, errorCode(got), want, code)
	}
	return got
}

func lifecycleBalances(t *testing.T, s stack, want map[string]int64) {
	t.Helper()
	var total int64
	for account, minor := range want {
		resp, err := s.ledger.GetBalance(ctx(t), &ledgerv1.GetBalanceRequest{AccountId: account})
		if err != nil {
			t.Fatal(err)
		}
		b := resp.GetBalance()
		if b.GetPosted().GetMinorUnits() != minor || b.GetAvailable().GetMinorUnits() != minor || b.GetPending().GetMinorUnits() != 0 || b.GetPosted().GetCurrency() != "BRL" {
			t.Fatalf("ledger balance for %s = %v, want %d BRL with no pending funds", account, b, minor)
		}
		total += minor
	}
	if total != 50_000 {
		t.Fatalf("customer funds = %d, want the original 50000 centavos", total)
	}
}

func lifecycleAwait(t *testing.T, stage string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", stage)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func lifecycleStatement(t *testing.T, c *client, base string, want []string, balance int64) {
	t.Helper()
	// Wait for all events, then exercise multiple pages rather than accepting
	// just a first-page count. A duplicate or an omitted movement must fail.
	lifecycleAwait(t, "statement projection", func() bool {
		st := lifecycleCall(t, c, "GET", base+"/statement?limit=100", nil, nil, 200, "")
		return len(st["items"].([]any)) >= len(want)
	})
	var got []string
	seen, cursors := map[string]bool{}, map[string]bool{}
	cursor := ""
	var sum int64
	for page := 0; ; page++ {
		if page > len(want) {
			t.Fatal("statement pagination did not terminate")
		}
		st := lifecycleCall(t, c, "GET", base+"/statement?limit=2&cursor="+url.QueryEscape(cursor), nil, nil, 200, "")
		items := st["items"].([]any)
		if len(items) > 2 {
			t.Fatal("statement ignored the page size")
		}
		for _, v := range items {
			it := v.(map[string]any)
			id := it["transaction_id"].(string)
			if id == "" || seen[id] {
				t.Fatal("missing or duplicate statement transaction across pages")
			}
			seen[id] = true
			amount := amountOf(it["amount"])
			m, err := money.Parse(amount, money.BRL)
			if err != nil {
				t.Fatal(err)
			}
			if it["direction"] == "CREDIT" {
				sum += m.Minor()
			} else {
				sum -= m.Minor()
			}
			got = append(got, fmt.Sprintf("%s:%s:%s", it["type"], it["direction"], amount))
		}
		cursor = st["next_cursor"].(string)
		if cursor == "" {
			break
		}
		if cursors[cursor] {
			t.Fatal("statement cursor repeated")
		}
		cursors[cursor] = true
	}
	slices.Sort(got)
	slices.Sort(want)
	if !reflect.DeepEqual(got, want) || sum != balance {
		t.Fatalf("statement = %v (net %d), want %v (net %d)", got, sum, want, balance)
	}
}

func lifecycleLedger(t *testing.T, s stack, account string, want []int64, balance int64) {
	t.Helper()
	var got []int64
	var sum int64
	seen := map[int64]bool{}
	cursor := ""
	for page := 0; ; page++ {
		if page > len(want) {
			t.Fatal("ledger pagination did not terminate")
		}
		resp, err := s.ledger.ListPostings(ctx(t), &ledgerv1.ListPostingsRequest{AccountId: account, PageSize: 2, PageToken: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if len(resp.GetPostings()) > 2 {
			t.Fatal("ledger ignored the page size")
		}
		for _, p := range resp.GetPostings() {
			if seen[p.GetId()] || p.GetAmount().GetCurrency() != "BRL" {
				t.Fatal("duplicate posting or unexpected currency")
			}
			seen[p.GetId()] = true
			got = append(got, p.GetAmount().GetMinorUnits())
			sum += p.GetAmount().GetMinorUnits()
			entry, err := s.ledger.GetEntry(ctx(t), &ledgerv1.GetEntryRequest{Id: p.GetEntryId()})
			if err != nil {
				t.Fatal(err)
			}
			var net int64
			var own int
			for _, posting := range entry.GetEntry().GetPostings() {
				if posting.GetAmount().GetCurrency() != "BRL" {
					t.Fatal("journal entry has an unexpected currency")
				}
				net += posting.GetAmount().GetMinorUnits()
				if posting.GetAccountId() == account && posting.GetAmount().GetMinorUnits() == p.GetAmount().GetMinorUnits() {
					own++
				}
			}
			if net != 0 || own != 1 || len(entry.GetEntry().GetPostings()) < 2 {
				t.Fatalf("entry %s does not balance or does not contain its account posting", p.GetEntryId())
			}
		}
		cursor = resp.GetNextPageToken()
		if cursor == "" {
			break
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !reflect.DeepEqual(got, want) || sum != balance {
		t.Fatalf("ledger postings = %v (net %d), want %v (net %d)", got, sum, want, balance)
	}
}

// withKey adds a fresh Idempotency-Key, which closing an account requires.
func withKey(h map[string]string) map[string]string { return mergeHeaders(h, idem()) }
