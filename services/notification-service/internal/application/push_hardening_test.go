package application_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/domain"
)

// ---- DB-57: tokens encrypted at rest ----

func TestPushTokenIsEncryptedAtRestAndStillWorks(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	d := e.register(t, "cust-1", tokA, "")
	if d.Token != tokA {
		t.Fatalf("the device returned %q, want the clear token", d.Token)
	}

	var plain *string
	var enc, idx []byte
	if err := e.pool.QueryRow(ctx, `SELECT token, token_enc, token_idx FROM push_devices WHERE id = $1`, d.ID).Scan(&plain, &enc, &idx); err != nil {
		t.Fatal(err)
	}
	if plain != nil {
		t.Fatal("the clear token was stored")
	}
	if len(enc) == 0 || len(idx) != 32 || bytes.Contains(enc, []byte(tokA)) || bytes.Contains(idx, []byte(tokA)) {
		t.Fatalf("token not protected: enc=%d idx=%d", len(enc), len(idx))
	}
	// A dump of every column of the table holds no token.
	var leaks int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM push_devices d WHERE d::text LIKE '%' || $1 || '%'`, tokA).Scan(&leaks); err != nil || leaks != 0 {
		t.Fatalf("token found in the stored row (%d, %v)", leaks, err)
	}

	// Same token again is the same device (found through the blind index) ...
	again, created, err := e.svc.RegisterDevice(ctx, "cust-1", "ios", tokA, "s2")
	if err != nil || created || again.ID != d.ID {
		t.Fatalf("re-register: %v created=%v same=%v", err, created, again.ID == d.ID)
	}
	// ... and it is still sent to with the clear token.
	e.pix(t)
	if n := e.svc.DeliverPushOnce(ctx); n < 1 || e.attempts(tokA) == 0 {
		t.Fatalf("push not delivered through the encrypted token (sent %d, calls %d)", n, e.attempts(tokA))
	}
	if list, err := e.svc.ListDevices(ctx, "cust-1"); err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
}

func TestPushTokenCiphertextIsBoundToItsRowAndKey(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	a := e.register(t, "cust-1", tokA, "")
	b := e.register(t, "cust-1", tokB, "")

	// Copying one row's ciphertext to another row must not decrypt (the claim
	// below proves it: that row's push fails instead of going to the wrong token).
	if _, err := e.pool.Exec(ctx, `UPDATE push_devices SET token_enc = (SELECT token_enc FROM push_devices WHERE id = $1) WHERE id = $2`, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	e.pix(t)
	e.svc.DeliverPushOnce(ctx)
	if e.attempts(tokB) != 0 {
		t.Fatal("a push was sent for a token that cannot be decrypted")
	}

	// The same database with another key-encryption key cannot read the data key.
	if _, err := pgstore.NewTokenCrypto(ctx, e.pool, bytes.Repeat([]byte{9}, 32)); err == nil {
		t.Fatal("data keys were unwrapped with the wrong key-encryption key")
	}
}

// One row that cannot be decrypted fails its own job only: everybody else's
// pushes go out, and the owner can still list and re-register.
func TestUnreadableTokenDoesNotStopTheQueue(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	acc2 := uuid.New()
	e.accts.owners[acc2] = "cust-2"
	e.accts.open["cust-2"] = true
	bad := e.register(t, "cust-1", tokA, "")
	e.register(t, "cust-2", tokB, "")
	e.pix(t)
	if err := e.svc.HandleEvent(ctx, event(t, "pix.transfer.received", map[string]any{"account_id": acc2, "amount_minor": 1, "counterparty_name": "x"})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE push_devices SET token_enc = '\x0102030405'::bytea || token_enc WHERE id = $1`, bad.ID); err != nil {
		t.Fatal(err)
	}

	if n := e.svc.DeliverPushOnce(ctx); n == 0 || e.attempts(tokB) == 0 {
		t.Fatalf("the other customer's push was not sent (sent %d, calls %d)", n, e.attempts(tokB))
	}
	if e.attempts(tokA) != 0 {
		t.Fatal("a push was sent for an unreadable token")
	}
	var status, lastErr string
	if err := e.pool.QueryRow(ctx, `SELECT status, last_error FROM push_jobs WHERE device_id = $1 ORDER BY created_at LIMIT 1`, bad.ID).Scan(&status, &lastErr); err != nil {
		t.Fatal(err)
	}
	if status != "FAILED" || lastErr != domain.PushErrProvider {
		t.Fatalf("broken job = %s/%s, want FAILED/%s", status, lastErr, domain.PushErrProvider)
	}
	// The next sweep does not trip over it again.
	e.svc.DeliverPushOnce(ctx)

	if list, err := e.svc.ListDevices(ctx, "cust-1"); err != nil || len(list) != 1 {
		t.Fatalf("owner's list: %v %v", list, err)
	}
	if d, created, err := e.svc.RegisterDevice(ctx, "cust-1", "ios", tokA, "s"); err != nil || created || d.ID != bad.ID {
		t.Fatalf("owner's re-register: %v created=%v", err, created)
	}
	// Registering the same token again sealed it anew: the row repaired itself.
	e.pix(t)
	e.svc.DeliverPushOnce(ctx)
	if e.attempts(tokA) == 0 {
		t.Fatal("the repaired device did not receive pushes")
	}
}

func TestExistingClearTokensAreMigrated(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	store := newStore(t, e.pool)
	id, other := uuid.New(), uuid.New()
	// Rows written by the previous version: clear token, nothing else.
	for i, tok := range map[uuid.UUID]string{id: tokA, other: tokB} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO push_devices (id, user_id, platform, token) VALUES ($1, 'cust-1', 'ios', $2)`, i, tok); err != nil {
			t.Fatal(err)
		}
	}
	// Before the conversion they still work: found by token, sent to.
	if d, created, err := e.svc.RegisterDevice(ctx, "cust-1", "ios", tokA, ""); err != nil || created || d.ID != id {
		t.Fatalf("legacy row not found: %v created=%v", err, created)
	}

	// Registering a legacy token again already sealed that row (see self-repair), so one is left.
	n, err := store.EncryptExistingTokens(ctx, 1) // batch of one: exercises the loop
	if err != nil || n != 1 {
		t.Fatalf("converted %d (%v), want 1", n, err)
	}
	if n, err := store.EncryptExistingTokens(ctx, 10); err != nil || n != 0 {
		t.Fatalf("second run converted %d (%v), want 0", n, err)
	}
	var clear int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM push_devices WHERE token IS NOT NULL OR token_enc IS NULL OR token_idx IS NULL`).Scan(&clear); err != nil || clear != 0 {
		t.Fatalf("%d rows still hold a clear token (%v)", clear, err)
	}
	if d, created, err := e.svc.RegisterDevice(ctx, "cust-1", "ios", tokA, ""); err != nil || created || d.ID != id || d.Token != tokA {
		t.Fatalf("converted row not found by its token: %v created=%v", err, created)
	}
	if list, err := e.svc.ListDevices(ctx, "cust-1"); err != nil || len(list) != 2 {
		t.Fatalf("list: %v %v", list, err)
	}
}

func TestPushTokenIsStillUniquePerInstall(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	e.register(t, "cust-1", tokA, "")
	// Another customer cannot take a live token (the blind index finds it).
	if _, _, err := e.svc.RegisterDevice(ctx, "cust-2", "ios", tokA, ""); !errors.Is(err, domain.ErrTokenNotAccepted) {
		t.Fatalf("err = %v, want ErrTokenNotAccepted", err)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM push_devices`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d (%v)", n, err)
	}
}

// ---- DB-57: last_error holds a code, nothing else ----

func TestPushLastErrorKeepsOnlyACode(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	secretErr := "APNs 400 BadDeviceToken " + tokA + " user=Maria CPF 123.456.789-09 {\"reason\":\"raw\"}"
	e.sender.Fail = func(domain.PushDevice) error { return errors.New(secretErr) }
	e.register(t, "cust-1", tokA, "")
	e.pix(t)
	e.svc.DeliverPushOnce(ctx)

	var lastErr string
	if err := e.pool.QueryRow(ctx, `SELECT last_error FROM push_jobs LIMIT 1`).Scan(&lastErr); err != nil {
		t.Fatal(err)
	}
	if lastErr != domain.PushErrProvider {
		t.Fatalf("last_error = %q, want %q", lastErr, domain.PushErrProvider)
	}

	// The database refuses anything that is not a known code.
	if _, err := e.pool.Exec(ctx, `UPDATE push_jobs SET last_error = $1`, secretErr); err == nil {
		t.Fatal("free text was accepted in last_error")
	}
	// And so does the store, which maps unknown text to a code instead of failing.
	if got := domain.SafePushError(secretErr); got != domain.PushErrProvider {
		t.Fatalf("SafePushError = %q", got)
	}
}

func TestPushErrorCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{domain.ErrInvalidToken, domain.PushErrInvalidToken},
		{context.DeadlineExceeded, domain.PushErrTimeout},
		{context.Canceled, domain.PushErrCanceled},
		{errors.New("boom " + tokA), domain.PushErrProvider},
	} {
		if got := domain.PushErrorCode(c.err); got != c.want || strings.Contains(got, tokA) {
			t.Errorf("PushErrorCode(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestPushInvalidTokenAndGiveUpStoreCodes(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	e.register(t, "cust-1", "invalid-token-eeeeeeeeeee", "")
	e.pix(t)
	e.svc.DeliverPushOnce(ctx)
	var got string
	if err := e.pool.QueryRow(ctx, `SELECT last_error FROM push_jobs WHERE status = 'REVOKED' LIMIT 1`).Scan(&got); err != nil || got != domain.PushErrInvalidToken {
		t.Fatalf("revoked job last_error = %q (%v)", got, err)
	}

	// A job abandoned after its last attempt (the worker died) says so with a code.
	store := newStore(t, e.pool)
	e.register(t, "cust-1", tokB, "")
	e.pix(t)
	now := e.clock.Now()
	for range domain.MaxPushAttempts {
		if _, err := store.ClaimPushJobs(ctx, now, time.Minute, 10); err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Minute)
	}
	if _, err := store.ClaimPushJobs(ctx, now, time.Minute, 10); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT last_error FROM push_jobs j JOIN push_devices d ON d.id = j.device_id
		WHERE j.status = 'FAILED' AND d.user_id = 'cust-1' AND d.token_idx = $1`, store.TokenLookup(tokB)).Scan(&got); err != nil || got != domain.PushErrWorkerStopped {
		t.Fatalf("abandoned job last_error = %q (%v)", got, err)
	}
}

// ---- DB-57: jitter in the backoff ----

func TestPushBackoffJitterStaysInsideTheWindow(t *testing.T) {
	for attempt := 1; attempt <= 12; attempt++ {
		base := domain.PushBackoff(attempt)
		lo, hi := domain.PushBackoffJitter(attempt, 0), domain.PushBackoffJitter(attempt, 1)
		if lo != base/2 || hi != base {
			t.Fatalf("attempt %d: window [%v, %v], want [%v, %v]", attempt, lo, hi, base/2, base)
		}
		if hi > time.Hour {
			t.Fatalf("attempt %d: %v is over the cap", attempt, hi)
		}
		for _, f := range []float64{-1, 0.3, 0.999, 7} { // out-of-range input is clamped
			if d := domain.PushBackoffJitter(attempt, f); d < lo || d > hi {
				t.Fatalf("attempt %d f=%v: %v outside [%v, %v]", attempt, f, d, lo, hi)
			}
		}
	}
	seen := map[time.Duration]bool{}
	for range 50 {
		seen[domain.PushBackoffJitter(3, domain.RandomJitter())] = true
	}
	if len(seen) < 10 {
		t.Fatalf("the real jitter produced only %d distinct waits", len(seen))
	}
}

func TestPushRetryUsesJitterSoFailuresDoNotRetryTogether(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	e.sender.Fail = func(domain.PushDevice) error { return errors.New("provider down") }
	e.register(t, "cust-1", tokA, "")
	e.register(t, "cust-1", tokB, "")
	e.pix(t)

	f := []float64{0, 1} // the first device waits half, the second the whole wait
	i := 0
	e.svc.WithJitter(func() float64 { v := f[i%2]; i++; return v })
	e.svc.DeliverPushOnce(ctx)

	next := func(tok string) time.Time {
		var at time.Time
		if err := e.pool.QueryRow(ctx, `SELECT j.next_attempt_at FROM push_jobs j JOIN push_devices d ON d.id = j.device_id WHERE d.token_idx = $1`,
			newStore(t, e.pool).TokenLookup(tok)).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	a, b := next(tokA), next(tokB)
	if gap := a.Sub(b); gap == 0 {
		t.Fatal("two failures of the same sweep are due at the same instant")
	}
	for _, at := range []time.Time{a, b} {
		if w := at.Sub(e.clock.Now()); w < domain.PushBackoff(1)/2-time.Millisecond || w > domain.PushBackoff(1)+time.Millisecond {
			t.Fatalf("retry in %v, outside [%v, %v]", w, domain.PushBackoff(1)/2, domain.PushBackoff(1))
		}
	}
}

// A rolling deploy: an old replica registers, in clear, a token the new code
// already stored encrypted. The conversion must not abort.
func TestConversionMergesDuplicateTokens(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	store := newStore(t, e.pool)
	insertLegacy := func(id uuid.UUID, customer, token string, revoked bool) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, `INSERT INTO push_devices (id, user_id, platform, token, revoked_at) VALUES ($1, $2, 'ios', $3, CASE WHEN $4 THEN now() END)`,
			id, customer, token, revoked); err != nil {
			t.Fatal(err)
		}
	}
	state := func(id uuid.UUID) (revoked, hasIdx, clear bool) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL, token_idx IS NOT NULL, token IS NOT NULL FROM push_devices WHERE id = $1`, id).Scan(&revoked, &hasIdx, &clear); err != nil {
			t.Fatal(err)
		}
		return
	}

	// 1. The encrypted row is active: the late clear row is retired and its pushes are cancelled.
	live := e.register(t, "cust-1", tokA, "")
	dup := uuid.New()
	insertLegacy(dup, "cust-1", tokA, false)
	if _, err := e.pool.Exec(ctx, `INSERT INTO push_jobs (id, notification_id, device_id) SELECT $1, n.id, $2 FROM notifications n LIMIT 1`, uuid.New(), dup); err != nil {
		// no notification yet: create one through an event
		e.pix(t)
		if _, err := e.pool.Exec(ctx, `INSERT INTO push_jobs (id, notification_id, device_id) SELECT $1, n.id, $2 FROM notifications n LIMIT 1`, uuid.New(), dup); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := store.EncryptExistingTokens(ctx, 10); err != nil || n != 1 {
		t.Fatalf("conversion with a duplicate: n=%d err=%v", n, err)
	}
	if rev, idx, clear := state(dup); !rev || idx || clear {
		t.Fatalf("duplicate: revoked=%v idx=%v clear=%v, want revoked, no idx, no clear token", rev, idx, clear)
	}
	if rev, idx, _ := state(live.ID); rev || !idx {
		t.Fatalf("the live row lost its token (revoked=%v idx=%v)", rev, idx)
	}
	var pending int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM push_jobs WHERE device_id = $1 AND status = 'PENDING'`, dup).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("the retired duplicate still has %d pending pushes (%v)", pending, err)
	}
	if again, created, err := e.svc.RegisterDevice(ctx, "cust-1", "ios", tokA, ""); err != nil || created || again.ID != live.ID {
		t.Fatalf("the token no longer resolves to the live device: %v created=%v", err, created)
	}

	// 2. The encrypted row is revoked and the late clear row is live: the live one keeps the token.
	old := e.register(t, "cust-1", tokB, "")
	if err := e.svc.RevokeDevice(ctx, "cust-1", old.ID); err != nil {
		t.Fatal(err)
	}
	fresh := uuid.New()
	insertLegacy(fresh, "cust-1", tokB, false)
	if n, err := store.EncryptExistingTokens(ctx, 10); err != nil || n != 1 {
		t.Fatalf("second conversion: n=%d err=%v", n, err)
	}
	if rev, idx, _ := state(fresh); rev || !idx {
		t.Fatalf("the live legacy row did not get the token (revoked=%v idx=%v)", rev, idx)
	}
	if rev, idx, _ := state(old.ID); !rev || idx {
		t.Fatalf("the revoked row kept the token (revoked=%v idx=%v)", rev, idx)
	}
	if again, created, err := e.svc.RegisterDevice(ctx, "cust-1", "ios", tokB, ""); err != nil || created || again.ID != fresh {
		t.Fatalf("the token does not resolve to the live device: %v created=%v", err, created)
	}
	// Nothing is left in clear and a rerun has nothing to do.
	if n, err := store.EncryptExistingTokens(ctx, 10); err != nil || n != 0 {
		t.Fatalf("rerun: n=%d err=%v", n, err)
	}
}

// Two live customers with the same token: the one registered most recently holds
// the phone now, whichever row happens to be the encrypted one.
func TestConversionKeepsTheMostRecentlyRegisteredCustomer(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	store := newStore(t, e.pool)
	owner := func(token string) (customer string, revoked bool) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT user_id, revoked_at IS NOT NULL FROM push_devices WHERE token_idx = $1`, store.TokenLookup(token)).Scan(&customer, &revoked); err != nil {
			t.Fatal(err)
		}
		return
	}
	revokedCount := func(customer string) (n int) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM push_devices WHERE user_id = $1 AND revoked_at IS NOT NULL AND token_idx IS NULL AND token IS NULL`, customer).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}

	// cust-1 encrypted first, then an old replica registers cust-2 in clear: cust-2 wins.
	first := e.register(t, "cust-1", tokA, "")
	e.pix(t) // a pending push of cust-1's device, which must be cancelled
	if _, err := e.pool.Exec(ctx, `INSERT INTO push_devices (id, user_id, platform, token, updated_at) VALUES ($1, 'cust-2', 'ios', $2, now() + interval '1 second')`, uuid.New(), tokA); err != nil {
		t.Fatal(err)
	}
	if n, err := store.EncryptExistingTokens(ctx, 10); err != nil || n != 1 {
		t.Fatalf("conversion: n=%d err=%v", n, err)
	}
	if c, rev := owner(tokA); c != "cust-2" || rev {
		t.Fatalf("token owner = %s revoked=%v, want cust-2 active", c, rev)
	}
	var revoked bool
	if err := e.pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM push_devices WHERE id = $1`, first.ID).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("cust-1's device revoked=%v (%v), want true", revoked, err)
	}
	var pending int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM push_jobs WHERE device_id = $1 AND status = 'PENDING'`, first.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("cust-1's retired device still has %d pending pushes (%v)", pending, err)
	}
	if list, _ := e.svc.ListDevices(ctx, "cust-1"); len(list) != 0 {
		t.Fatalf("cust-1 still lists %d devices", len(list))
	}

	// The reverse: the clear row is the older registration, so the encrypted one stays.
	second := e.register(t, "cust-1", tokB, "")
	if _, err := e.pool.Exec(ctx, `INSERT INTO push_devices (id, user_id, platform, token, updated_at) VALUES ($1, 'cust-2', 'ios', $2, now() - interval '1 hour')`, uuid.New(), tokB); err != nil {
		t.Fatal(err)
	}
	if n, err := store.EncryptExistingTokens(ctx, 10); err != nil || n != 1 {
		t.Fatalf("second conversion: n=%d err=%v", n, err)
	}
	if c, rev := owner(tokB); c != "cust-1" || rev {
		t.Fatalf("token owner = %s revoked=%v, want cust-1 active", c, rev)
	}
	_ = second
	if got := revokedCount("cust-2"); got != 1 {
		t.Fatalf("cust-2's older duplicate: %d retired rows, want 1", got)
	}
}
