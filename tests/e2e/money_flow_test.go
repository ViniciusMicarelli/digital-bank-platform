//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	ledgerv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/ledger/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
)

// TestMoneyFlow is the whole money path through the public REST API against the
// real stack: sign-up and login, account opening, funding, Pix transfers,
// statements on both sides, idempotency (sequential, concurrent and after an
// uncertain failure), insufficient funds, cross-customer access and account
// closure with a balance. Every stage re-checks the balances, and the end
// checks the ledger: each journal entry nets to zero and each account's
// postings add up to its balance. Run with `make e2e-money`.
func TestMoneyFlow(t *testing.T) {
	s := connect(t)
	mf := &moneyFlow{t: t, s: s}

	mf.run("sign-up and login", func(t *testing.T) {
		name := "ana-flow-" + uuid.NewString()[:8]
		c := &client{t: t, base: addr("GATEWAY_URL", "http://127.0.0.1:8000")}
		email := name + "@example.com"
		reg := map[string]string{"email": email, "password": e2ePassword, "full_name": "Ana Souza"}
		mf.call(c, "POST", "/v1/auth/register", reg, nil, 201, "")
		mf.call(c, "POST", "/v1/auth/login", map[string]string{"email": email, "password": "not the password"}, nil, 401, "")
		mf.call(c, "POST", "/v1/auth/login", map[string]string{"email": "nobody-" + email, "password": e2ePassword}, nil, 401, "")
		if st, _, _ := mf.req(c, "GET", "/v1/accounts/me/closure-eligibility", nil, nil); st != 401 {
			t.Fatalf("no token: %d", st)
		}
		body := mf.call(c, "POST", "/v1/auth/login", map[string]string{"email": email, "password": e2ePassword}, nil, 200, "")
		c.token = body["access_token"].(string)
		// Opening an account needs identity verification first.
		mf.call(c, "POST", "/v1/accounts", map[string]string{}, idem(), 422, "KYC_REQUIRED")
	})

	ana := mf.customer("Ana Souza", "500.00")
	bruno := mf.customer("Bruno Lima", "")
	carol := mf.customer("Carol Dias", "")
	mf.expect(t, map[*customer]int64{&ana: 50_000, &bruno: 0, &carol: 0})

	mf.run("account opening is idempotent", func(t *testing.T) {
		key := idem()
		c := login(t, "dora-flow-"+uuid.NewString()[:8])
		first := mf.call(c, "POST", "/v1/accounts", map[string]string{}, key, 201, "")
		again := mf.call(c, "POST", "/v1/accounts", map[string]string{}, key, 201, "")
		if first["id"] != again["id"] {
			t.Fatalf("retry opened another account: %v %v", first["id"], again["id"])
		}
		list := mf.call(c, "GET", "/v1/accounts", nil, nil, 200, "")
		if n := len(list["accounts"].([]any)); n != 1 {
			t.Fatalf("customer has %d accounts, want 1", n)
		}
	})

	mf.run("Pix to another customer, retried with the same key", func(t *testing.T) {
		key := idem()
		first := mf.pix(ana, bruno.key, "100.00", key, 201)
		if first["status"] != "COMPLETED" {
			t.Fatalf("pix = %v", first)
		}
		again := mf.pix(ana, bruno.key, "100.00", key, 201)
		if again["id"] != first["id"] || again["end_to_end_id"] != first["end_to_end_id"] {
			t.Fatalf("retry returned a different transfer: %v vs %v", again, first)
		}
		mf.expect(t, map[*customer]int64{&ana: 40_000, &bruno: 10_000})
	})

	mf.run("same key with another body is a conflict", func(t *testing.T) {
		key := idem()
		mf.pix(ana, bruno.key, "1.00", key, 201)
		st, body, err := mf.req(ana.c, "POST", "/v1/accounts/"+ana.account+"/pix/transfers",
			map[string]string{"key": bruno.key, "amount": "2.00"}, key)
		if err != nil || st != 409 || errorCode(body) != "IDEMPOTENCY_CONFLICT" {
			t.Fatalf("changed body: %d %v %v", st, body, err)
		}
		mf.expect(t, map[*customer]int64{&ana: 39_900, &bruno: 10_100})
	})

	mf.run("same key sent concurrently moves money once", func(t *testing.T) {
		key := idem()
		results := mf.concurrently(12, func(int) (int, map[string]any, error) {
			return mf.req(ana.c, "POST", "/v1/accounts/"+ana.account+"/pix/transfers",
				map[string]string{"key": bruno.key, "amount": "10.00"}, key)
		})
		id := ""
		for _, r := range results {
			// A loser may be told the first request is still running, but it
			// must never get a different transfer or move money itself.
			if r.status == 201 {
				if id != "" && r.body["id"] != id {
					t.Fatalf("two different transfers for one key: %v and %v", id, r.body["id"])
				}
				id, _ = r.body["id"].(string)
			} else if r.status != 409 && r.status != 202 && r.status != 503 {
				t.Fatalf("unexpected concurrent result: %d %v", r.status, r.body)
			}
		}
		if id == "" {
			t.Fatal("no request completed")
		}
		// A later retry settles on the same transfer.
		if again := mf.pix(ana, bruno.key, "10.00", key, 201); again["id"] != id {
			t.Fatalf("retry after the race: %v, want %s", again["id"], id)
		}
		mf.expect(t, map[*customer]int64{&ana: 38_900, &bruno: 11_100})
	})

	mf.run("same key sent concurrently for an internal transfer moves money once", func(t *testing.T) {
		key := idem()
		results := mf.concurrently(12, func(int) (int, map[string]any, error) {
			return mf.req(ana.c, "POST", "/v1/accounts/"+ana.account+"/transfers",
				map[string]string{"to_account_id": bruno.account, "amount": "5.00"}, key)
		})
		var ok int
		for _, r := range results {
			if r.status == 201 {
				ok++
			} else if r.status != 409 && r.status != 202 && r.status != 503 {
				t.Fatalf("unexpected concurrent result: %d %v", r.status, r.body)
			}
		}
		if ok == 0 {
			t.Fatal("no request completed")
		}
		mf.call(ana.c, "POST", "/v1/accounts/"+ana.account+"/transfers",
			map[string]string{"to_account_id": bruno.account, "amount": "5.00"}, key, 201, "")
		mf.expect(t, map[*customer]int64{&ana: 38_400, &bruno: 11_600})
	})

	mf.run("a different key is a new payment", func(t *testing.T) {
		a := mf.pix(ana, bruno.key, "10.00", idem(), 201)
		b := mf.pix(ana, bruno.key, "10.00", idem(), 201)
		if a["id"] == b["id"] || a["end_to_end_id"] == b["end_to_end_id"] {
			t.Fatalf("two keys, one transfer: %v %v", a, b)
		}
		mf.expect(t, map[*customer]int64{&ana: 36_400, &bruno: 13_600})
	})

	mf.run("a retry after an uncertain failure moves money once", func(t *testing.T) {
		// The client gives up at a random moment (before, during or after the
		// server finishes) and cannot know whether the money moved. Whatever
		// happened, retrying with the same key ends with exactly one debit.
		for i, cut := range []time.Duration{time.Millisecond, 4 * time.Millisecond, 12 * time.Millisecond, 30 * time.Millisecond, 80 * time.Millisecond} {
			key := idem()
			path := "/v1/accounts/" + ana.account + "/pix/transfers"
			body := map[string]string{"key": bruno.key, "amount": "3.00"}
			cctx, cancel := context.WithTimeout(context.Background(), cut)
			_, _, _ = journeyRequestCtx(cctx, ana.c, "POST", path, body, key)
			cancel()
			var got map[string]any
			for attempt := 0; ; attempt++ {
				st, resp, err := mf.req(ana.c, "POST", path, body, key)
				if err == nil && st == 201 {
					got = resp
					break
				}
				// 409/503 while the abandoned request is still running.
				if attempt > 40 || err == nil && st != 409 && st != 503 && st != 202 {
					t.Fatalf("cut %v (%d): retry %d %v %v", cut, i, st, resp, err)
				}
				time.Sleep(250 * time.Millisecond)
			}
			if got["status"] != "COMPLETED" {
				t.Fatalf("retry = %v", got)
			}
			mf.expect(t, map[*customer]int64{&ana: 36_400 - int64(i+1)*300, &bruno: 13_600 + int64(i+1)*300})
		}
	})

	mf.run("Pix to another bank leaves the customer's books balanced", func(t *testing.T) {
		key := idem()
		path := "/v1/accounts/" + ana.account + "/pix/transfers"
		body := map[string]string{"key": "maria@outrobanco.com.br", "amount": "20.00"}
		first := mf.call(ana.c, "POST", path, body, key, 201, "")
		if again := mf.call(ana.c, "POST", path, body, key, 201, ""); again["id"] != first["id"] {
			t.Fatal("external Pix retried into a second transfer")
		}
		mf.external += 2_000
		mf.expect(t, map[*customer]int64{&ana: 36_400 - 1_500 - 2_000, &bruno: 13_600 + 1_500})
	})

	mf.run("insufficient funds moves nothing", func(t *testing.T) {
		before := mf.balance(ana)
		// One centavo more than the balance, still under the per-transfer limits.
		m, _ := money.New(before+1, money.BRL)
		over := m.Decimal()
		st, body, err := mf.req(ana.c, "POST", "/v1/accounts/"+ana.account+"/pix/transfers",
			map[string]string{"key": bruno.key, "amount": over}, idem())
		if err != nil || st != 422 || errorCode(body) != "INSUFFICIENT_FUNDS" {
			t.Fatalf("overdraw: %d %v %v", st, body, err)
		}
		mf.call(ana.c, "POST", "/v1/accounts/"+ana.account+"/transfers",
			map[string]string{"to_account_id": bruno.account, "amount": over}, idem(), 422, "INSUFFICIENT_FUNDS")
		if after := mf.balance(ana); after != before {
			t.Fatalf("balance %d -> %d after refused payments", before, after)
		}
	})

	mf.run("competing payments never overdraw the account", func(t *testing.T) {
		// Carol has 100.00 and sends 12 different 30.00 payments at once:
		// at most three can succeed and the balance can never go negative.
		mf.call(carol.c, "POST", "/v1/sandbox/pix-in", map[string]string{"key": carol.key, "amount": "100.00"}, nil, 201, "")
		mf.funded += 10_000
		results := mf.concurrently(12, func(int) (int, map[string]any, error) {
			return mf.req(carol.c, "POST", "/v1/accounts/"+carol.account+"/pix/transfers",
				map[string]string{"key": bruno.key, "amount": "30.00"}, idem())
		})
		var ok int64
		for _, r := range results {
			switch {
			case r.status == 201:
				ok++
			case r.status == 422 && errorCode(r.body) == "INSUFFICIENT_FUNDS":
			default:
				t.Fatalf("unexpected result: %d %v", r.status, r.body)
			}
		}
		if ok != 3 {
			t.Fatalf("%d payments succeeded, want 3 (100.00 / 30.00)", ok)
		}
		mf.expect(t, map[*customer]int64{&carol: 1_000, &bruno: 13_600 + 1_500 + 9_000, &ana: 36_400 - 1_500 - 2_000})
	})

	mf.run("another customer cannot see or touch the account", func(t *testing.T) {
		before := mf.balance(ana)
		base := "/v1/accounts/" + ana.account
		for _, p := range []string{"/balance", "/statement", "/pix/transfers", "/pix/keys", "/closure"} {
			mf.call(bruno.c, "GET", base+p, nil, nil, 404, "")
		}
		mf.call(bruno.c, "POST", base+"/pix/transfers", map[string]string{"key": bruno.key, "amount": "1.00"}, idem(), 404, "")
		mf.call(bruno.c, "POST", base+"/transfers", map[string]string{"to_account_id": bruno.account, "amount": "1.00"}, idem(), 404, "")
		mf.call(bruno.c, "POST", base+"/close", map[string]string{}, mergeHeaders(mf.stepUp(bruno.c), idem()), 404, "")
		// Reusing Ana's key as another customer is a different request too.
		key := idem()
		mf.pix(ana, bruno.key, "1.00", key, 201)
		mf.pix(bruno, ana.key, "1.00", key, 201)
		if after := mf.balance(ana); after != before {
			t.Fatalf("ana: %d -> %d (1.00 out, 1.00 in)", before, after)
		}
	})

	mf.run("statements on both sides add up to the balance", func(t *testing.T) {
		mf.statementNet(ana)
		mf.statementNet(bruno)
		mf.statementNet(carol)
	})

	mf.run("closing is refused while there is money", func(t *testing.T) {
		before := mf.balance(ana)
		check := mf.call(ana.c, "GET", "/v1/accounts/"+ana.account+"/closure", nil, nil, 200, "")
		blocked := false
		for _, b := range check["blockers"].([]any) {
			blocked = blocked || b.(map[string]any)["code"] == "BALANCE"
		}
		if check["can_close"] != false || !blocked {
			t.Fatalf("closure check = %v", check)
		}
		mf.call(ana.c, "POST", "/v1/accounts/"+ana.account+"/close", map[string]string{}, mergeHeaders(mf.stepUp(ana.c), idem()), 409, "CLOSURE_BLOCKED")
		if after := mf.balance(ana); after != before {
			t.Fatalf("closing attempt changed the balance: %d -> %d", before, after)
		}
		if acc := mf.call(ana.c, "GET", "/v1/accounts/"+ana.account, nil, nil, 200, ""); acc["status"] != "ACTIVE" {
			t.Fatalf("account = %v", acc)
		}
	})

	mf.run("ledger: every entry balances and the books add up", func(t *testing.T) {
		var customers int64
		for _, c := range []customer{ana, bruno, carol} {
			posted, entries := mf.ledger(c.account)
			if want := mf.balance(c); posted != want {
				t.Fatalf("%s: postings add up to %d, balance is %d", c.account, posted, want)
			}
			if entries == 0 {
				t.Fatalf("%s has no ledger entries", c.account)
			}
			customers += posted
		}
		// Money only entered through the sandbox and left through Pix to
		// another bank: nothing was created or lost in between.
		if want := mf.funded - mf.external; customers != want {
			t.Fatalf("customers hold %d, expected funded %d - sent out %d = %d", customers, mf.funded, mf.external, want)
		}
	})
}

type moneyFlow struct {
	t        *testing.T
	s        stack
	funded   int64 // sandbox money that entered the bank
	external int64 // Pix sent to other banks
}

type raced struct {
	status int
	body   map[string]any
	err    error
}

// run is t.Run that points the helpers at the subtest, so a failure stops
// only that subtest's goroutine.
func (mf *moneyFlow) run(name string, fn func(t *testing.T)) {
	mf.t.Run(name, func(t *testing.T) {
		parent := mf.t
		mf.t = t
		defer func() { mf.t = parent }()
		fn(t)
	})
}

// concurrently runs fn n times at the same instant. Failures are returned, not
// raised, because testing.T must not be used from other goroutines.
func (mf *moneyFlow) concurrently(n int, fn func(i int) (int, map[string]any, error)) []raced {
	out := make([]raced, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			st, body, err := fn(i)
			out[i] = raced{st, body, err}
		}()
	}
	close(start)
	wg.Wait()
	for _, r := range out {
		if r.err != nil {
			mf.t.Fatalf("concurrent request failed: %v", r.err)
		}
	}
	return out
}

// req is journeyRequest that waits out the gateway's per-customer rate limit
// (429 with Retry-After): a throttled request was never processed, so repeating
// it is always safe. Safe to call from other goroutines.
func (mf *moneyFlow) req(c *client, method, path string, body any, headers map[string]string) (int, map[string]any, error) {
	for range 100 {
		st, out, err := journeyRequest(c, method, path, body, headers)
		if err != nil || st != http.StatusTooManyRequests {
			return st, out, err
		}
		time.Sleep(250 * time.Millisecond)
	}
	return 0, nil, context.DeadlineExceeded
}

// stepUp re-confirms the password, waiting out the rate limit like req.
func (mf *moneyFlow) stepUp(c *client) map[string]string {
	mf.t.Helper()
	body := mf.call(c, "POST", "/v1/auth/step-up", map[string]string{"password": e2ePassword}, nil, 200, "")
	return map[string]string{"X-Step-Up-Token": body["step_up_token"].(string)}
}

func (mf *moneyFlow) call(c *client, method, path string, body any, headers map[string]string, want int, code string) map[string]any {
	mf.t.Helper()
	st, out, err := mf.req(c, method, path, body, headers)
	if err != nil || st != want || code != "" && errorCode(out) != code {
		mf.t.Fatalf("%s %s: status=%d code=%q err=%v, want %d %q (%v)", method, path, st, errorCode(out), err, want, code, out)
	}
	return out
}

func (mf *moneyFlow) pix(from customer, key, amount string, idemKey map[string]string, want int) map[string]any {
	mf.t.Helper()
	return mf.call(from.c, "POST", "/v1/accounts/"+from.account+"/pix/transfers",
		map[string]string{"key": key, "amount": amount}, idemKey, want, "")
}

// customer onboards a customer with an account and a Pix key, optionally funded
// by a sandbox Pix from another bank.
func (mf *moneyFlow) customer(name, fund string) customer {
	mf.t.Helper()
	u := journeyCustomer(mf.t, name, fund)
	if fund != "" {
		m, err := money.Parse(fund, money.BRL)
		if err != nil {
			mf.t.Fatal(err)
		}
		mf.funded += m.Minor()
	}
	return u
}

func (mf *moneyFlow) balance(c customer) int64 {
	mf.t.Helper()
	b := mf.call(c.c, "GET", "/v1/accounts/"+c.account+"/balance", nil, nil, 200, "")
	if amountOf(b["pending"]) != "0.00" || amountOf(b["posted"]) != amountOf(b["available"]) {
		mf.t.Fatalf("balance has pending money: %v", b)
	}
	m, err := money.Parse(amountOf(b["available"]), money.BRL)
	if err != nil {
		mf.t.Fatal(err)
	}
	return m.Minor()
}

func (mf *moneyFlow) expect(t *testing.T, want map[*customer]int64) {
	t.Helper()
	for c, minor := range want {
		if got := mf.balance(*c); got != minor {
			t.Fatalf("balance of %s = %d, want %d", c.account, got, minor)
		}
	}
}

// statementNet waits for the event-driven statement to catch up with the
// balance, then checks no movement is listed twice.
func (mf *moneyFlow) statementNet(c customer) {
	mf.t.Helper()
	want := mf.balance(c)
	deadline := time.Now().Add(30 * time.Second)
	for {
		var net int64
		seen := map[string]bool{}
		cursor, dup := "", false
		for page := 0; page < 100; page++ {
			body := mf.call(c.c, "GET", "/v1/accounts/"+c.account+"/statement?limit=10&cursor="+url.QueryEscape(cursor), nil, nil, 200, "")
			for _, raw := range body["items"].([]any) {
				it := raw.(map[string]any)
				id := it["id"].(string)
				dup = dup || seen[id]
				seen[id] = true
				m, err := money.Parse(amountOf(it["amount"]), money.BRL)
				if err != nil {
					mf.t.Fatal(err)
				}
				if it["direction"] == "CREDIT" {
					net += m.Minor()
				} else {
					net -= m.Minor()
				}
			}
			cursor, _ = body["next_cursor"].(string)
			if cursor == "" {
				break
			}
		}
		if dup {
			mf.t.Fatalf("statement of %s lists a movement twice", c.account)
		}
		if net == want {
			return
		}
		if time.Now().After(deadline) {
			mf.t.Fatalf("statement of %s adds up to %d, balance is %d", c.account, net, want)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// ledger returns the sum of an account's postings and checks that every journal
// entry they belong to nets to zero.
func (mf *moneyFlow) ledger(account string) (posted int64, entries int) {
	mf.t.Helper()
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 200; page++ {
		resp, err := mf.s.ledger.ListPostings(ctx(mf.t), &ledgerv1.ListPostingsRequest{AccountId: account, PageSize: 100, PageToken: cursor})
		if err != nil {
			mf.t.Fatal(err)
		}
		for _, p := range resp.GetPostings() {
			if p.GetAmount().GetCurrency() != "BRL" {
				mf.t.Fatalf("posting currency %q", p.GetAmount().GetCurrency())
			}
			posted += p.GetAmount().GetMinorUnits()
			if seen[p.GetEntryId()] {
				continue
			}
			seen[p.GetEntryId()] = true
			e, err := mf.s.ledger.GetEntry(ctx(mf.t), &ledgerv1.GetEntryRequest{Id: p.GetEntryId()})
			if err != nil {
				mf.t.Fatal(err)
			}
			var net int64
			for _, q := range e.GetEntry().GetPostings() {
				net += q.GetAmount().GetMinorUnits()
			}
			if net != 0 || len(e.GetEntry().GetPostings()) < 2 {
				mf.t.Fatalf("entry %s does not balance (net %d)", p.GetEntryId(), net)
			}
		}
		if cursor = resp.GetNextPageToken(); cursor == "" {
			return posted, len(seen)
		}
	}
	mf.t.Fatal("ledger pagination did not terminate")
	return
}

func mergeHeaders(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range []map[string]string{a, b} {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// journeyRequestCtx is journeyRequest with a caller-controlled deadline, to
// model a client that gives up while the server is still working.
func journeyRequestCtx(ctx context.Context, c *client, method, path string, body any, headers map[string]string) (int, map[string]any, error) {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return 0, nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, &buf)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	var out map[string]any
	err = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out, err
}

// TestMoneyFlowServiceOutage freezes the ledger while a Pix is being sent, so
// the client cannot know whether the money moved, then retries with the same
// key. It needs Docker access to the stack, so it runs only when
// E2E_COMPOSE_PROJECT names the Compose project (scripts/e2e-money.sh sets it).
func TestMoneyFlowServiceOutage(t *testing.T) {
	project := os.Getenv("E2E_COMPOSE_PROJECT")
	if project == "" {
		t.Skip("E2E_COMPOSE_PROJECT is not set")
	}
	s := connect(t)
	mf := &moneyFlow{t: t, s: s}
	ana := mf.customer("Ana Souza", "100.00")
	bruno := mf.customer("Bruno Lima", "")
	composeFile := addr("E2E_COMPOSE_FILE", "../../docker-compose.yml")
	compose := func(args ...string) {
		t.Helper()
		out, err := exec.Command("docker", append([]string{"compose", "-f", composeFile, "-p", project}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker compose %v: %v\n%s", args, err, out)
		}
	}
	compose("pause", "ledger-service")
	paused := true
	t.Cleanup(func() {
		if paused {
			_ = exec.Command("docker", "compose", "-f", composeFile, "-p", project, "unpause", "ledger-service").Run()
		}
	})

	key := idem()
	path := "/v1/accounts/" + ana.account + "/pix/transfers"
	body := map[string]string{"key": bruno.key, "amount": "40.00"}
	cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	st, resp, err := journeyRequestCtx(cctx, ana.c, "POST", path, body, key)
	cancel()
	if err == nil && st == 201 {
		t.Fatalf("a Pix completed while the ledger was frozen: %v", resp)
	}
	compose("unpause", "ledger-service")
	paused = false

	var got map[string]any
	deadline := time.Now().Add(60 * time.Second)
	for {
		st, resp, err := mf.req(ana.c, "POST", path, body, key)
		if err == nil && st == 201 {
			got = resp
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retry never completed: %d %v %v", st, resp, err)
		}
		time.Sleep(time.Second)
	}
	if got["status"] != "COMPLETED" {
		t.Fatalf("retry = %v", got)
	}
	if again := mf.call(ana.c, "POST", path, body, key, 201, ""); again["id"] != got["id"] {
		t.Fatalf("second retry = %v, want %v", again["id"], got["id"])
	}
	mf.expect(t, map[*customer]int64{&ana: 6_000, &bruno: 4_000})
	for _, c := range []customer{ana, bruno} {
		if posted, _ := mf.ledger(c.account); posted != mf.balance(c) {
			t.Fatalf("%s: ledger %d, balance %d", c.account, posted, mf.balance(c))
		}
	}
}
