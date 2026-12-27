package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	platformpg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/adapters/push"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/migrations"
)

// pushAccounts: who owns what, and who still has an open account.
type pushAccounts struct {
	owners map[uuid.UUID]string
	open   map[string]bool
}

func (p pushAccounts) Customer(_ context.Context, id uuid.UUID) (string, error) {
	c, ok := p.owners[id]
	if !ok {
		return "", domain.ErrNotFound
	}
	return c, nil
}

func (p pushAccounts) HasOpenAccount(_ context.Context, c string) (bool, error) {
	return p.open[c], nil
}

// fakeClock is a settable clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type pushEnv struct {
	svc     *application.Service
	pool    *pgxpool.Pool
	sender  *push.Fake
	clock   *fakeClock
	acc     uuid.UUID // an account of "cust-1"
	accts   pushAccounts
	calls   map[string]int // sends attempted per token
	callsMu sync.Mutex
}

func newPushEnv(t *testing.T) *pushEnv {
	t.Helper()
	pool := pgtest.NewDB(t, migrations.FS, ".")
	acc := uuid.New()
	e := &pushEnv{pool: pool, acc: acc, calls: map[string]int{},
		accts: pushAccounts{owners: map[uuid.UUID]string{acc: "cust-1"}, open: map[string]bool{"cust-1": true}},
		// Far enough ahead that every job enqueued with the database's now() is due.
		clock: &fakeClock{t: time.Now().Add(time.Minute)}}
	e.sender = &push.Fake{Fail: func(d domain.PushDevice) error {
		e.callsMu.Lock()
		defer e.callsMu.Unlock()
		e.calls[d.Token]++
		return nil
	}}
	e.svc = application.New(newStore(t, pool), e.accts, &fakeSender{}, quiet).WithPush(e.sender).WithClock(e.clock.Now).
		WithJitter(func() float64 { return 1 }) // the full wait: the backoff tests are exact
	return e
}

func (e *pushEnv) attempts(token string) int {
	e.callsMu.Lock()
	defer e.callsMu.Unlock()
	return e.calls[token]
}

func (e *pushEnv) register(t *testing.T, customer, token, session string) domain.PushDevice {
	t.Helper()
	d, _, err := e.svc.RegisterDevice(context.Background(), customer, "ios", token, session)
	if err != nil {
		t.Fatalf("register %s: %v", token, err)
	}
	return d
}

func (e *pushEnv) pix(t *testing.T) {
	t.Helper()
	if err := e.svc.HandleEvent(context.Background(), event(t, "pix.transfer.received",
		map[string]any{"account_id": e.acc, "amount_minor": 123456, "counterparty_name": "Maria"})); err != nil {
		t.Fatal(err)
	}
}

func (e *pushEnv) jobStatus(t *testing.T, token string) string {
	t.Helper()
	var s string
	err := e.pool.QueryRow(context.Background(), `SELECT j.status FROM push_jobs j JOIN push_devices d ON d.id = j.device_id WHERE d.token_idx = $1`, newStore(t, e.pool).TokenLookup(token)).Scan(&s)
	if err != nil {
		t.Fatalf("job of %s: %v", token, err)
	}
	return s
}

const (
	tokA = "token-aaaaaaaaaaaaaaaaaaaa"
	tokB = "token-bbbbbbbbbbbbbbbbbbbb"
)

func TestPushRegistrationIsIdempotentAndIsolated(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)

	first, created, err := e.svc.RegisterDevice(ctx, "cust-1", "ios", tokA, "s1")
	if err != nil || !created {
		t.Fatalf("first registration: created=%v err=%v", created, err)
	}
	again, created, err := e.svc.RegisterDevice(ctx, "cust-1", "ios", tokA, "s1")
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("the same token twice must give the same id: %v vs %v (created=%v, %v)", again.ID, first.ID, created, err)
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 1 {
		t.Fatalf("devices = %d, want 1", len(list))
	}

	// B cannot see or remove A's device.
	other := e.register(t, "cust-2", tokB, "")
	if list, _ := e.svc.ListDevices(ctx, "cust-2"); len(list) != 1 || list[0].ID != other.ID {
		t.Fatalf("B lists %+v", list)
	}
	if err := e.svc.RevokeDevice(ctx, "cust-2", first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("B removing A's device = %v, want not found", err)
	}
	if err := e.svc.RevokeDevice(ctx, "cust-2", uuid.New()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("removing an unknown device = %v, want not found", err)
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 1 {
		t.Fatal("A's device must survive B's attempt")
	}

	// A removes its own; doing it twice is fine; it is gone from the list.
	for range 2 {
		if err := e.svc.RevokeDevice(ctx, "cust-1", first.ID); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 0 {
		t.Fatalf("revoked device still listed: %+v", list)
	}
	// Registering it again re-activates the same row.
	if back := e.register(t, "cust-1", tokA, ""); back.ID != first.ID {
		t.Fatalf("re-registered device id = %v, want %v", back.ID, first.ID)
	}

	// A phone handed to another customer stops belonging to the first one,
	// once the first one has let go of it.
	if err := e.svc.RevokeDevice(ctx, "cust-1", first.ID); err != nil {
		t.Fatal(err)
	}
	moved := e.register(t, "cust-2", tokA, "")
	if err := e.svc.RevokeDevice(ctx, "cust-1", moved.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("the previous owner must lose the device: %v", err)
	}

	for _, c := range []struct{ platform, token string }{{"windows", tokB}, {"ios", "short"}, {"ios", "has space in it 123456"}} {
		if _, _, err := e.svc.RegisterDevice(ctx, "cust-3", c.platform, c.token, ""); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Errorf("register(%q, %q) = %v, want invalid argument", c.platform, c.token, err)
		}
	}
	for i := range domain.MaxActiveDevices {
		e.register(t, "cust-4", "limit-token-"+strings.Repeat("x", 10)+string(rune('a'+i)), "")
	}
	if _, _, err := e.svc.RegisterDevice(ctx, "cust-4", "android", "limit-token-one-too-many", ""); !errors.Is(err, domain.ErrTooManyDevices) {
		t.Fatalf("over the limit = %v", err)
	}
}

func TestPushCategoryOffSendsNothing(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	e.register(t, "cust-1", tokA, "")

	off := false
	prefs, err := e.svc.UpdatePushPreferences(ctx, "cust-1", &off, nil, nil)
	if err != nil || prefs.Transactions || !prefs.Security || !prefs.Billing {
		t.Fatalf("preferences = %+v %v (only transactions should change)", prefs, err)
	}

	e.pix(t) // a transaction: switched off
	if n := e.svc.DeliverPushOnce(ctx); n != 0 || len(e.sender.Sent()) != 0 {
		t.Fatalf("a push went out for a switched-off group: %d", n)
	}
	list, _, _ := e.svc.List(ctx, "cust-1", false, uuid.Nil, 10)
	if len(list) != 1 || len(list[0].Channels) != 1 || list[0].Channels[0] != domain.InApp {
		t.Fatalf("the notification must stay in the app only: %+v", list)
	}

	// A group that is still on is pushed (account blocked is security).
	if err := e.svc.HandleEvent(ctx, event(t, "account.blocked", map[string]any{"account_id": e.acc})); err != nil {
		t.Fatal(err)
	}
	if n := e.svc.DeliverPushOnce(ctx); n != 1 {
		t.Fatalf("security push sent = %d, want 1", n)
	}

	// The master switch still wins over the groups.
	_ = e.svc.SetPreferences(ctx, "cust-1", domain.Preferences{Push: false})
	if err := e.svc.HandleEvent(ctx, event(t, "account.unblocked", map[string]any{"account_id": e.acc})); err != nil {
		t.Fatal(err)
	}
	if n := e.svc.DeliverPushOnce(ctx); n != 0 {
		t.Fatalf("push with the master switch off: %d", n)
	}
}

func TestPushInvalidTokenRevokesAndIsNeverResent(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	dead := "invalid-token-cccccccccc"
	good := e.register(t, "cust-1", tokA, "")
	deadDev := e.register(t, "cust-1", dead, "")

	e.pix(t)
	if n := e.svc.DeliverPushOnce(ctx); n != 1 {
		t.Fatalf("sent = %d, want 1 (the good device)", n)
	}
	list, _ := e.svc.ListDevices(ctx, "cust-1")
	if len(list) != 1 || list[0].ID != good.ID {
		t.Fatalf("the dead device must be revoked, devices = %+v", list)
	}
	var revoked *time.Time
	if err := e.pool.QueryRow(ctx, `SELECT revoked_at FROM push_devices WHERE id = $1`, deadDev.ID).Scan(&revoked); err != nil || revoked == nil {
		t.Fatalf("revoked_at = %v, %v", revoked, err)
	}
	if got := e.jobStatus(t, dead); got != "REVOKED" {
		t.Fatalf("job status = %s", got)
	}

	// Never again: not on later sweeps, not for new notifications.
	before := e.attempts(dead)
	e.clock.Advance(time.Hour)
	e.svc.DeliverPushOnce(ctx)
	e.pix(t)
	e.svc.DeliverPushOnce(ctx)
	if e.attempts(dead) != before {
		t.Fatalf("a revoked token was sent to again (%d -> %d)", before, e.attempts(dead))
	}
}

func TestPushTransientFailureRetriesWithBackoffThenStops(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	flaky := "flaky-token-dddddddddddd"
	e.register(t, "cust-1", flaky, "")
	e.pix(t)

	// The first attempt is due now; each failure pushes the next one out by
	// 30s, 1m, 2m, 4m (domain.PushBackoff), and the fifth failure gives up.
	waits := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute}
	for i, wait := range waits {
		e.svc.DeliverPushOnce(ctx)
		if got := e.attempts(flaky); got != i+1 {
			t.Fatalf("after sweep %d the provider was called %d times", i+1, got)
		}
		if st := e.jobStatus(t, flaky); st != "PENDING" {
			t.Fatalf("job after failure %d is %s, want PENDING", i+1, st)
		}
		e.clock.Advance(wait - time.Second) // just before the retry is due
		e.svc.DeliverPushOnce(ctx)
		if got := e.attempts(flaky); got != i+1 {
			t.Fatalf("retried %v too early (calls %d, want %d)", time.Second, got, i+1)
		}
		e.clock.Advance(time.Second) // now it is due
	}
	e.svc.DeliverPushOnce(ctx) // the fifth and last attempt
	if got := e.attempts(flaky); got != domain.MaxPushAttempts {
		t.Fatalf("calls = %d, want %d", got, domain.MaxPushAttempts)
	}
	if st := e.jobStatus(t, flaky); st != "FAILED" {
		t.Fatalf("job after the last failure is %s, want FAILED", st)
	}
	e.clock.Advance(24 * time.Hour)
	e.svc.DeliverPushOnce(ctx)
	if got := e.attempts(flaky); got != domain.MaxPushAttempts {
		t.Fatalf("a failed push was retried after giving up (%d calls)", got)
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 1 {
		t.Fatal("a transient failure must not revoke the device")
	}
}

func TestPushRecoversAfterATransientFailure(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	down := true
	e.sender.Fail = func(domain.PushDevice) error {
		if down {
			return errors.New("provider unavailable")
		}
		return nil
	}
	e.register(t, "cust-1", tokA, "")
	e.pix(t)
	if n := e.svc.DeliverPushOnce(ctx); n != 0 {
		t.Fatal("sent while the provider was down")
	}
	down = false
	e.clock.Advance(domain.PushBackoff(1))
	if n := e.svc.DeliverPushOnce(ctx); n != 1 {
		t.Fatalf("sent after recovery = %d, want 1", n)
	}
	e.clock.Advance(time.Hour)
	if n := e.svc.DeliverPushOnce(ctx); n != 0 {
		t.Fatal("a sent push is sent once")
	}
}

// The push carries a generic title and a deep link, nothing else: no amount,
// CPF, Pix key, name or the notification text.
func TestPushPayloadHasNoAmountCPFOrPixKey(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	e.register(t, "cust-1", tokA, "")

	const (
		cpf    = "123.456.789-09"
		pixKey = "maria.silva@exemplo.com.br"
	)
	err := e.svc.HandleEvent(ctx, event(t, "pix.transfer.received", map[string]any{
		"account_id": e.acc, "amount_minor": 123456, "counterparty_name": "Maria Silva " + cpf + " " + pixKey,
		"cpf": cpf, "pix_key": pixKey}))
	if err != nil {
		t.Fatal(err)
	}
	if n := e.svc.DeliverPushOnce(ctx); n != 1 {
		t.Fatalf("sent = %d", n)
	}
	sent := e.sender.Sent()
	list, _, _ := e.svc.List(ctx, "cust-1", false, uuid.Nil, 10)
	if len(sent) != 1 || len(list) != 1 {
		t.Fatalf("sent %d, listed %d", len(sent), len(list))
	}
	if !strings.Contains(list[0].Body, "1.234,56") || !strings.Contains(list[0].Body, cpf) {
		t.Fatalf("test premise: the in-app text should carry the amount and CPF, got %q", list[0].Body)
	}

	raw, _ := json.Marshal(sent[0].Message)
	for _, secret := range []string{"1.234,56", "1234,56", "123456", "R$", cpf, "12345678909", pixKey, "maria", "Maria", "Pix"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("push payload %s contains %q", raw, secret)
		}
	}
	if sent[0].Message.Title != domain.PushTitle || sent[0].Message.DeepLink != "digitalbank://notifications/"+list[0].ID.String() {
		t.Errorf("message = %+v", sent[0].Message)
	}
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	if len(fields) != 2 || fields["title"] == nil || fields["deep_link"] == nil {
		t.Errorf("a push is exactly {title, deep_link}, got %s", raw)
	}
}

func TestLogoutRevokesThatSessionsTokens(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	phone := e.register(t, "cust-1", tokA, "session-1")
	tablet := e.register(t, "cust-1", tokB, "session-2")
	e.pix(t) // queued for both

	ended := event(t, "identity.session.ended", map[string]any{"customer_id": "cust-1", "session_id": "session-1"})
	for range 2 { // Kafka may redeliver
		if err := e.svc.HandleEvent(ctx, ended); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := e.svc.ListDevices(ctx, "cust-1")
	if len(list) != 1 || list[0].ID != tablet.ID {
		t.Fatalf("after logout of session-1 the devices are %+v (phone was %v)", list, phone.ID)
	}
	if n := e.svc.DeliverPushOnce(ctx); n != 1 || e.attempts(tokA) != 0 || e.attempts(tokB) != 1 {
		t.Fatalf("sent %d, calls %d/%d: the queued push to the logged-out phone must be dropped", n, e.attempts(tokA), e.attempts(tokB))
	}
	if st := e.jobStatus(t, tokA); st != "CANCELLED" {
		t.Fatalf("job of the revoked device = %s", st)
	}

	// Another customer's session id changes nothing.
	_ = e.svc.HandleEvent(ctx, event(t, "identity.session.ended", map[string]any{"customer_id": "cust-9", "session_id": "session-2"}))
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 1 {
		t.Fatal("a session of another customer revoked this customer's device")
	}
}

func TestClosingTheLastAccountRevokesTokens(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	e.register(t, "cust-1", tokA, "")

	// Another account is still open: the customer keeps their pushes.
	if err := e.svc.HandleEvent(ctx, event(t, "account.closed", map[string]any{"account_id": e.acc})); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 1 {
		t.Fatal("tokens revoked although the customer has another open account")
	}

	e.accts.open["cust-1"] = false
	if err := e.svc.HandleEvent(ctx, event(t, "account.closed", map[string]any{"account_id": e.acc})); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 0 {
		t.Fatalf("tokens must be revoked when the last account closes: %+v", list)
	}
	e.svc.DeliverPushOnce(ctx)
	if e.attempts(tokA) != 0 {
		t.Fatal("pushed to a customer without accounts")
	}
}

// A token another customer still has live cannot be taken over, and the refusal
// looks like any unusable token.
func TestPushTokenOfAnotherLiveCustomerIsNotTakenOver(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	mine := e.register(t, "cust-1", tokA, "session-1")

	_, _, err := e.svc.RegisterDevice(ctx, "cust-2", "ios", tokA, "session-9")
	if !errors.Is(err, domain.ErrInvalidArgument) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrTooManyDevices) {
		t.Fatalf("registering another customer's live token = %v, want a plain invalid argument", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "exist") || strings.Contains(strings.ToLower(err.Error()), "already") {
		t.Fatalf("the refusal says the token exists: %v", err)
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-2"); len(list) != 0 {
		t.Fatalf("cust-2 got a device: %+v", list)
	}
	e.pix(t)
	if n := e.svc.DeliverPushOnce(ctx); n != 1 || e.attempts(tokA) != 1 {
		t.Fatal("the owner must keep receiving pushes after the attempt")
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 1 || list[0].ID != mine.ID {
		t.Fatalf("owner's devices = %+v", list)
	}

	// Once the owner signed out of that session the token is free to move.
	_ = e.svc.HandleEvent(ctx, event(t, "identity.session.ended", map[string]any{"customer_id": "cust-1", "session_id": "session-1"}))
	moved, created, err := e.svc.RegisterDevice(ctx, "cust-2", "ios", tokA, "session-9")
	if err != nil || !created || moved.ID != mine.ID {
		t.Fatalf("after the owner's logout: %+v created=%v err=%v", moved, created, err)
	}
}

// Two partial updates at the same time both stick.
func TestPushPreferencesConcurrentPartialUpdatesKeepBoth(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	off := false
	for i := range 25 {
		customer := "cust-race-" + strings.Repeat("x", i)
		var wg sync.WaitGroup
		for _, set := range []func() error{
			func() error { _, err := e.svc.UpdatePushPreferences(ctx, customer, &off, nil, nil); return err },
			func() error { _, err := e.svc.UpdatePushPreferences(ctx, customer, nil, nil, &off); return err },
		} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := set(); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		p, err := e.svc.PushPreferences(ctx, customer)
		if err != nil || p.Transactions || p.Billing || !p.Security {
			t.Fatalf("round %d: a concurrent update was lost: %+v %v", i, p, err)
		}
	}
}

// Security pushes cannot be switched off.
func TestPushSecurityIsAlwaysOn(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	e.register(t, "cust-1", tokA, "")
	off, on := false, true

	if _, err := e.svc.UpdatePushPreferences(ctx, "cust-1", nil, &off, nil); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("turning security off = %v, want invalid argument", err)
	}
	if _, err := e.svc.UpdatePushPreferences(ctx, "cust-1", &off, &off, &off); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("a mixed update that turns security off = %v", err)
	}
	if p, _ := e.svc.PushPreferences(ctx, "cust-1"); !p.Security || !p.Transactions || !p.Billing {
		t.Fatalf("a refused update must change nothing: %+v", p)
	}
	if p, err := e.svc.UpdatePushPreferences(ctx, "cust-1", &off, &on, &off); err != nil || !p.Security || p.Transactions || p.Billing {
		t.Fatalf("security true is accepted: %+v %v", p, err)
	}
	// The database refuses it too, whoever writes.
	if _, err := e.pool.Exec(ctx, `UPDATE push_category_preferences SET security = false WHERE customer_id = 'cust-1'`); err == nil {
		t.Fatal("the table accepted security = false")
	}
	// With every other group off, a block still reaches the phone.
	if err := e.svc.HandleEvent(ctx, event(t, "account.blocked", map[string]any{"account_id": e.acc})); err != nil {
		t.Fatal(err)
	}
	if n := e.svc.DeliverPushOnce(ctx); n != 1 {
		t.Fatalf("security push sent = %d, want 1", n)
	}
}

// The attempt is counted when the job is claimed: a worker that dies during the
// send still used it, and the job cannot be tried forever.
func TestPushAttemptIsCountedAtClaim(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	store := newStore(t, e.pool)
	e.register(t, "cust-1", tokA, "")
	e.pix(t)

	now := e.clock.Now()
	lease := 2 * time.Minute
	for want := 1; want <= domain.MaxPushAttempts; want++ {
		jobs, err := store.ClaimPushJobs(ctx, now, lease, 10)
		if err != nil || len(jobs) != 1 || jobs[0].Attempts != want {
			t.Fatalf("claim %d: %d jobs, %v (attempts %v)", want, len(jobs), err, jobs)
		}
		// Nobody finishes the job (the process died): it is due again after the lease.
		if again, _ := store.ClaimPushJobs(ctx, now, lease, 10); len(again) != 0 {
			t.Fatal("a leased job was claimed twice")
		}
		now = now.Add(lease + time.Second)
	}
	if jobs, err := store.ClaimPushJobs(ctx, now, lease, 10); err != nil || len(jobs) != 0 {
		t.Fatalf("a job that used every attempt was claimed again: %v %v", jobs, err)
	}
	if st := e.jobStatus(t, tokA); st != "FAILED" {
		t.Fatalf("job = %s, want FAILED", st)
	}
}

// Old finished pushes and revoked devices are purged; live ones never are.
func TestPushRetentionPurgesOldRevokedDevicesAndFinishedJobs(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	live := e.register(t, "cust-1", tokA, "")
	dead := e.register(t, "cust-1", tokB, "")
	e.pix(t)
	e.svc.DeliverPushOnce(ctx) // both sent
	if err := e.svc.RevokeDevice(ctx, "cust-1", dead.ID); err != nil {
		t.Fatal(err)
	}
	e.pix(t) // a pending push for the live device only

	count := func(q string, args ...any) int {
		var n int
		if err := e.pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	rules := pgstore.PushRetention(30 * 24 * time.Hour)

	// Too recent: nothing goes.
	if _, err := platformpg.ApplyRetentionAt(ctx, e.pool, rules, time.Now().Add(29*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM push_devices`) != 2 || count(`SELECT count(*) FROM push_jobs`) != 3 {
		t.Fatal("something recent was purged")
	}

	if _, err := platformpg.ApplyRetentionAt(ctx, e.pool, rules, time.Now().Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM push_devices WHERE id = $1`, dead.ID) != 0 {
		t.Fatal("the old revoked device was kept")
	}
	if count(`SELECT count(*) FROM push_devices WHERE id = $1`, live.ID) != 1 {
		t.Fatal("a live device was purged")
	}
	if count(`SELECT count(*) FROM push_jobs WHERE status <> 'PENDING'`) != 0 {
		t.Fatal("old finished jobs were kept")
	}
	if count(`SELECT count(*) FROM push_jobs WHERE status = 'PENDING' AND device_id = $1`, live.ID) != 1 {
		t.Fatal("a pending job was purged")
	}
}
