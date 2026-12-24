package application_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/migrations"
)

type consentEnv struct {
	svc   *application.Consents
	store *pgstore.ConsentStore
	pool  *pgxpool.Pool
	clock *atomic.Int64 // unix nanoseconds
}

func newConsentEnv(t *testing.T) *consentEnv {
	t.Helper()
	pool := pgtest.NewDB(t, migrations.FS, ".")
	store := pgstore.NewConsentStore(pool)
	svc := application.NewConsents(store, bytes.Repeat([]byte{9}, 32), slog.New(slog.NewTextHandler(io.Discard, nil)))
	clock := &atomic.Int64{}
	clock.Store(time.Date(2031, 3, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	svc.SetClock(func() time.Time { return time.Unix(0, clock.Load()).UTC() })
	return &consentEnv{svc: svc, store: store, pool: pool, clock: clock}
}

func (e *consentEnv) advance(d time.Duration) { e.clock.Add(int64(d)) }

func req(days int, scopes ...string) domain.NewConsentRequest {
	return domain.NewConsentRequest{AppID: "app-poupamais", AccountID: "acc-ana", Scopes: scopes, ExpiresInDays: days}
}

func (e *consentEnv) grant(t *testing.T, customer, key string, r domain.NewConsentRequest) (domain.Consent, string) {
	t.Helper()
	c, token, err := e.svc.Create(context.Background(), customer, key, r)
	if err != nil {
		t.Fatal(err)
	}
	return c, token
}

func (e *consentEnv) verify(t *testing.T, id string) []domain.ConsentEvent {
	t.Helper()
	evs, err := e.store.Chain(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := domain.VerifyChain(evs); err != nil {
		t.Fatalf("audit chain of %s: %v", id, err)
	}
	return evs
}

func TestConsentGrantReadRevoke(t *testing.T) {
	ctx := context.Background()
	e := newConsentEnv(t)

	apps, err := e.svc.Apps(ctx)
	if err != nil || len(apps) != 2 {
		t.Fatalf("the seed has 2 fictitious apps: %v %v", apps, err)
	}

	c, token := e.grant(t, "ana", "key-0000001", req(30, "STATEMENT", "BALANCE"))
	if !strings.HasPrefix(token, "mbc_") || c.Status != domain.ConsentActive || !c.ExpiresAt.Equal(c.CreatedAt.AddDate(0, 0, 30)) {
		t.Fatalf("consent = %+v token = %q", c, token)
	}
	// Only the hash is stored: the token is nowhere in the database.
	var dump string
	_ = e.pool.QueryRow(ctx, `SELECT (SELECT string_agg(row_to_json(c)::text, ' ') FROM consents c) || (SELECT string_agg(row_to_json(r)::text, ' ') FROM consent_requests r)
		|| (SELECT string_agg(row_to_json(o)::text, ' ') FROM outbox o)`).Scan(&dump)
	if strings.Contains(dump, token) || strings.Contains(dump, strings.TrimPrefix(token, "mbc_")) {
		t.Fatal("token stored in clear")
	}

	// Same key, same body: the same consent and token. Another body: conflict.
	again, token2, err := e.svc.Create(ctx, "ana", "key-0000001", req(30, "BALANCE", "STATEMENT"))
	if err != nil || again.ID != c.ID || token2 != token {
		t.Fatalf("replay = %v %v %v", again.ID, token2 == token, err)
	}
	if _, _, err := e.svc.Create(ctx, "ana", "key-0000001", req(31, "BALANCE", "STATEMENT")); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("other body = %v", err)
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM consents`).Scan(&n)
	if n != 1 {
		t.Fatalf("consents = %d", n)
	}

	// Reads: allowed scope, scope outside the consent, unknown token.
	got, err := e.svc.Authorize(ctx, token, domain.ScopeBalance)
	if err != nil || got.ID != c.ID || got.CustomerID != "ana" || got.AccountID != "acc-ana" {
		t.Fatalf("authorize = %+v %v", got, err)
	}
	if _, err := e.svc.Authorize(ctx, token, domain.ScopeCardsMasked); reason(err) != "INSUFFICIENT_SCOPE" {
		t.Fatalf("scope = %v", err)
	}
	if _, err := e.svc.Authorize(ctx, domain.Token(bytes.Repeat([]byte{1}, 32), "x"), domain.ScopeBalance); reason(err) != "INVALID_CONSENT_TOKEN" {
		t.Fatalf("unknown token = %v", err)
	}
	if _, err := e.svc.Authorize(ctx, "garbage", domain.ScopeBalance); reason(err) != "INVALID_CONSENT_TOKEN" {
		t.Fatalf("garbage token = %v", err)
	}

	// Another customer sees nothing of it.
	if _, err := e.svc.Get(ctx, "bia", c.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other customer get = %v", err)
	}
	if _, err := e.svc.Revoke(ctx, "bia", c.ID, "key-bia-0001"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other customer revoke = %v", err)
	}
	if _, err := e.svc.Get(ctx, "ana", "not-a-uuid"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("bad id = %v", err)
	}
	if l, _ := e.svc.List(ctx, "bia", ""); len(l) != 0 {
		t.Fatal("bia lists ana's consent")
	}

	// Revoke: immediate, idempotent, key bound to the consent.
	r, err := e.svc.Revoke(ctx, "ana", c.ID, "revoke-key-1")
	if err != nil || r.Status != domain.ConsentRevoked || r.RevokedAt == nil {
		t.Fatalf("revoke = %+v %v", r, err)
	}
	if _, err := e.svc.Authorize(ctx, token, domain.ScopeBalance); reason(err) != "CONSENT_REVOKED" {
		t.Fatalf("after revoke = %v", err)
	}
	// 401 comes before 403: a revoked consent never reveals scope details.
	if _, err := e.svc.Authorize(ctx, token, domain.ScopeCardsMasked); reason(err) != "CONSENT_REVOKED" {
		t.Fatalf("revoked + other scope = %v", err)
	}
	if _, err := e.svc.Revoke(ctx, "ana", c.ID, "revoke-key-1"); err != nil {
		t.Fatalf("same key again = %v", err)
	}
	if _, err := e.svc.Revoke(ctx, "ana", c.ID, "revoke-key-2"); err != nil {
		t.Fatalf("already revoked is a no-op = %v", err)
	}
	other, _ := e.grant(t, "ana", "key-0000002", req(10, "BALANCE"))
	if _, err := e.svc.Revoke(ctx, "ana", other.ID, "revoke-key-1"); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("key reused for another consent = %v", err)
	}

	// The audit: GRANTED, 1 ACCESS (the allowed read), REVOKED, intact.
	evs := e.verify(t, c.ID)
	var actions []string
	for _, ev := range evs {
		actions = append(actions, ev.Action)
	}
	if strings.Join(actions, ",") != "GRANTED,ACCESS,REVOKED" {
		t.Fatalf("events = %v", actions)
	}
	if got, _ := e.svc.Get(ctx, "ana", c.ID); got.AccessCount != 1 || got.LastAccessAt == nil {
		t.Fatalf("access summary = %+v", got)
	}
	// Tampering is detected.
	if _, err := e.pool.Exec(ctx, `UPDATE consent_events SET scope = 'STATEMENT' WHERE consent_id = $1 AND action = 'ACCESS'`, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := domain.VerifyChain(func() []domain.ConsentEvent { x, _ := e.store.Chain(ctx, c.ID); return x }()); err == nil {
		t.Fatal("a changed event must break the chain")
	}
}

func TestConsentRefusals(t *testing.T) {
	ctx := context.Background()
	e := newConsentEnv(t)
	for name, tc := range map[string]struct {
		r    domain.NewConsentRequest
		want string
	}{
		"91 days":               {req(91, "BALANCE"), "CONSENT_TERM_TOO_LONG"},
		"unknown app":           {domain.NewConsentRequest{AppID: "app-x", AccountID: "a", Scopes: []string{"BALANCE"}, ExpiresInDays: 5}, "APP_NOT_FOUND"},
		"scope not for the app": {req(5, "CARDS_MASKED"), "SCOPE_NOT_ALLOWED_FOR_APP"},
	} {
		if _, _, err := e.svc.Create(ctx, "ana", "key-"+strings.ReplaceAll(name, " ", "-"), tc.r); reason(err) != tc.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := e.svc.Create(ctx, "ana", "key-zero-days", req(0, "BALANCE")); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("0 days: %v", err)
	}
	if _, _, err := e.svc.Create(ctx, "ana", "short", req(5, "BALANCE")); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("short key: %v", err)
	}
	// ContasClaras may ask for cards; the 90-day limit is inclusive.
	if _, _, err := e.svc.Create(ctx, "ana", "key-contasclaras", domain.NewConsentRequest{AppID: "app-contasclaras", AccountID: "a", Scopes: []string{"CARDS_MASKED"}, ExpiresInDays: 90}); err != nil {
		t.Errorf("90 days with cards: %v", err)
	}
	// A refused request leaves nothing behind.
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM consents) + (SELECT count(*) FROM consent_requests)`).Scan(&n)
	if n != 2 {
		t.Errorf("rows = %d, want 1 consent + 1 request", n)
	}
}

func TestConsentLimitPerCustomer(t *testing.T) {
	ctx := context.Background()
	e := newConsentEnv(t)
	for i := range domain.MaxActiveConsents {
		e.grant(t, "ana", fmt.Sprintf("key-limit-%03d", i), req(5, "BALANCE"))
	}
	if _, _, err := e.svc.Create(ctx, "ana", "key-limit-over", req(5, "BALANCE")); reason(err) != "TOO_MANY_CONSENTS" {
		t.Fatalf("21st = %v", err)
	}
	if _, _, err := e.svc.Create(ctx, "bia", "key-limit-bia1", req(5, "BALANCE")); err != nil {
		t.Fatalf("another customer is not affected: %v", err)
	}
	if _, _, err := e.svc.Create(ctx, "ana", "key-limit-000", req(5, "BALANCE")); err != nil {
		t.Fatalf("a replay at the limit still answers: %v", err)
	}
}

func TestConcurrentSameKeyCreatesOneConsent(t *testing.T) {
	ctx := context.Background()
	e := newConsentEnv(t)
	ids := make(chan string, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			c, _, err := e.svc.Create(ctx, "ana", "key-parallel-1", req(7, "BALANCE"))
			if err != nil {
				t.Error(err)
				return
			}
			ids <- c.ID
		})
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Fatalf("distinct consents = %d", len(seen))
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM consents`).Scan(&n)
	if n != 1 {
		t.Fatalf("consents = %d", n)
	}
}

func TestConsentExpiry(t *testing.T) {
	ctx := context.Background()
	e := newConsentEnv(t)
	short, tokenShort := e.grant(t, "ana", "key-short-001", req(1, "BALANCE"))
	long, tokenLong := e.grant(t, "ana", "key-long-0001", req(60, "BALANCE"))

	e.advance(24*time.Hour + time.Second)
	// Before the job runs, the term is already enforced and reported.
	if got, _ := e.svc.Get(ctx, "ana", short.ID); got.StatusAt(e.svc.Now()) != domain.ConsentExpired {
		t.Fatalf("status = %s", got.StatusAt(e.svc.Now()))
	}
	if l, _ := e.svc.List(ctx, "ana", domain.ConsentExpired); len(l) != 1 || l[0].ID != short.ID {
		t.Fatalf("expired list = %v", l)
	}
	if l, _ := e.svc.List(ctx, "ana", domain.ConsentActive); len(l) != 1 || l[0].ID != long.ID {
		t.Fatalf("active list = %v", l)
	}
	if _, err := e.svc.Authorize(ctx, tokenShort, domain.ScopeBalance); reason(err) != "CONSENT_EXPIRED" {
		t.Fatalf("after the term = %v", err)
	}
	if _, err := e.svc.Authorize(ctx, tokenLong, domain.ScopeBalance); err != nil {
		t.Fatalf("the long one still works: %v", err)
	}
	// The lazy path already recorded the expiry; the job does not duplicate it.
	if n := e.svc.ExpireOnce(ctx); n != 0 {
		t.Fatalf("job found %d", n)
	}
	// The job expires what nobody tried to read.
	e.advance(61 * 24 * time.Hour)
	if n := e.svc.ExpireOnce(ctx); n != 1 {
		t.Fatalf("job expired %d, want 1", n)
	}
	if n := e.svc.ExpireOnce(ctx); n != 0 {
		t.Fatalf("job twice = %d", n)
	}
	for _, id := range []string{short.ID, long.ID} {
		evs := e.verify(t, id)
		if last := evs[len(evs)-1]; last.Action != domain.ActionExpired {
			t.Fatalf("last event of %s = %s", id, last.Action)
		}
	}
	if _, err := e.svc.Revoke(ctx, "ana", short.ID, "revoke-expired"); reason(err) != "CONSENT_EXPIRED" {
		t.Fatalf("revoke expired = %v", err)
	}
	var expiredEvents int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE payload->>'type' = 'user.consent.expired'`).Scan(&expiredEvents)
	if expiredEvents != 2 {
		t.Fatalf("expired events = %d", expiredEvents)
	}
}

// Reads that start after the revoke has returned must all be refused, and the
// chain must never hold an ACCESS after REVOKED.
func TestRevokeRacesWithReads(t *testing.T) {
	ctx := context.Background()
	e := newConsentEnv(t)
	c, token := e.grant(t, "ana", "key-race-0001", req(30, "BALANCE"))

	var revoked atomic.Bool
	var allowed, afterRevoke, wrong atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				startedAfter := revoked.Load()
				_, err := e.svc.Authorize(ctx, token, domain.ScopeBalance)
				switch {
				case err == nil:
					allowed.Add(1)
					if startedAfter {
						wrong.Add(1) // allowed although the revoke had already returned
					}
				case reason(err) == "CONSENT_REVOKED":
					afterRevoke.Add(1)
				default:
					t.Errorf("unexpected: %v", err)
					return
				}
			}
		})
	}
	for allowed.Load() < 20 {
		time.Sleep(time.Millisecond)
	}
	if _, err := e.svc.Revoke(ctx, "ana", c.ID, "revoke-race-1"); err != nil {
		t.Fatal(err)
	}
	revoked.Store(true)
	for afterRevoke.Load() < 20 {
		time.Sleep(time.Millisecond)
	}
	close(stop)
	wg.Wait()

	if wrong.Load() != 0 {
		t.Fatalf("%d reads were allowed after the revoke returned", wrong.Load())
	}
	evs := e.verify(t, c.ID) // fails if an ACCESS follows REVOKED
	var accesses int64
	for _, ev := range evs {
		if ev.Action == domain.ActionAccess {
			accesses++
		}
	}
	if accesses != allowed.Load() {
		t.Fatalf("ACCESS events = %d, allowed reads = %d", accesses, allowed.Load())
	}
	if evs[len(evs)-1].Action != domain.ActionRevoked {
		t.Fatalf("last event = %s", evs[len(evs)-1].Action)
	}
}

func TestAccessSummaryNotification(t *testing.T) {
	ctx := context.Background()
	e := newConsentEnv(t)
	c, token := e.grant(t, "ana", "key-notify-01", req(30, "BALANCE", "STATEMENT"))
	quiet, _ := e.grant(t, "ana", "key-notify-02", req(30, "BALANCE"))
	_ = quiet

	summaries := func() []map[string]any {
		rows, err := e.pool.Query(ctx, `SELECT payload->'payload' FROM outbox WHERE payload->>'type' = 'user.consent.access_summary' ORDER BY created_at, id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []map[string]any
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			out = append(out, m)
		}
		return out
	}
	if n := e.svc.NotifyOnce(ctx); n != 0 {
		t.Fatalf("nothing read, nothing sent: %d", n)
	}
	for _, s := range []string{"BALANCE", "BALANCE", "STATEMENT"} {
		if _, err := e.svc.Authorize(ctx, token, s); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = e.svc.Authorize(ctx, token, domain.ScopeCardsMasked) // refused: not counted
	if n := e.svc.NotifyOnce(ctx); n != 1 {
		t.Fatalf("summaries = %d", n)
	}
	got := summaries()
	if len(got) != 1 || got[0]["count"] != float64(3) || got[0]["app_name"] != "PoupaMais" || got[0]["customer_id"] != "ana" || got[0]["consent_id"] != c.ID {
		t.Fatalf("summary = %v", got)
	}
	if fmt.Sprint(got[0]["scopes"]) != "[BALANCE STATEMENT]" {
		t.Fatalf("scopes read = %v", got[0]["scopes"])
	}
	if n := e.svc.NotifyOnce(ctx); n != 0 {
		t.Fatalf("already notified, sent %d", n)
	}
	_, _ = e.svc.Authorize(ctx, token, domain.ScopeBalance)
	if n := e.svc.NotifyOnce(ctx); n != 1 {
		t.Fatalf("new read, new summary: %d", n)
	}
	if s := summaries(); len(s) != 2 || s[1]["count"] != float64(1) {
		t.Fatalf("second summary = %v", s)
	}
}

func TestConsentAccessSummaryIsAtomic(t *testing.T) {
	e := newConsentEnv(t)
	ctx := context.Background()
	c, token := e.grant(t, "ana", "key-summary-0001", req(30, domain.ScopeBalance))
	const readers = 20
	var wg sync.WaitGroup
	for range readers {
		wg.Go(func() {
			if _, err := e.svc.Authorize(ctx, token, domain.ScopeBalance); err != nil {
				t.Errorf("authorize: %v", err)
			}
		})
	}
	wg.Wait()
	got, err := e.svc.Get(ctx, "ana", c.ID)
	if err != nil || got.AccessCount != readers || got.LastAccessAt == nil || !got.LastAccessAt.Equal(e.svc.Now()) {
		t.Fatalf("summary: %+v %v", got, err)
	}
	e.advance(time.Minute)
	if _, err := e.svc.Authorize(ctx, token, domain.ScopeStatement); reason(err) != "INSUFFICIENT_SCOPE" {
		t.Fatalf("scope: %v", err)
	}
	if _, err := e.svc.Revoke(ctx, "ana", c.ID, "key-summary-revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authorize(ctx, token, domain.ScopeBalance); reason(err) != "CONSENT_REVOKED" {
		t.Fatalf("revoke: %v", err)
	}
	list, err := e.svc.List(ctx, "ana", "")
	if err != nil || len(list) != 1 || list[0].AccessCount != readers || list[0].LastAccessAt == nil || !list[0].LastAccessAt.Equal(*got.LastAccessAt) {
		t.Fatalf("denied reads changed summary: %+v %v", list, err)
	}
	e.verify(t, c.ID)
}

func TestConsentKeyRotationDoesNotRevokePersistedTokens(t *testing.T) {
	e := newConsentEnv(t)
	ctx := context.Background()
	c, token := e.grant(t, "ana", "key-rotate-0001", req(30, domain.ScopeBalance))
	rotated := application.NewConsents(e.store, bytes.Repeat([]byte{8}, 32), slog.New(slog.NewTextHandler(io.Discard, nil)))
	rotated.SetClock(e.svc.Now)
	again, changed, err := rotated.Create(ctx, "ana", "key-rotate-0001", req(30, domain.ScopeBalance))
	if err != nil || again.ID != c.ID || changed == token {
		t.Fatalf("rotation replay: %v", err)
	}
	if _, err := rotated.Authorize(ctx, changed, domain.ScopeBalance); reason(err) != "INVALID_CONSENT_TOKEN" {
		t.Fatalf("rederived token: %v", err)
	}
	if _, err := rotated.Authorize(ctx, token, domain.ScopeBalance); err != nil {
		t.Fatalf("issued token remains valid: %v", err)
	}
}
