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
	e.svc = application.New(pgstore.NewStore(pool), e.accts, &fakeSender{}, quiet).WithPush(e.sender).WithClock(e.clock.Now)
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
	err := e.pool.QueryRow(context.Background(), `SELECT j.status FROM push_jobs j JOIN push_devices d ON d.id = j.device_id WHERE d.token = $1`, token).Scan(&s)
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

	// A phone handed to another customer stops belonging to the first one.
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
