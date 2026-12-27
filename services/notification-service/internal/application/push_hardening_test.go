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
	if list, err := e.svc.ListDevices(ctx, "cust-1"); err != nil || len(list) != 1 || list[0].Token != tokA {
		t.Fatalf("list: %v %v", list, err)
	}
}

func TestPushTokenCiphertextIsBoundToItsRowAndKey(t *testing.T) {
	ctx := context.Background()
	e := newPushEnv(t)
	a := e.register(t, "cust-1", tokA, "")
	b := e.register(t, "cust-1", tokB, "")

	// Copying one row's ciphertext to another row must not decrypt.
	if _, err := e.pool.Exec(ctx, `UPDATE push_devices SET token_enc = (SELECT token_enc FROM push_devices WHERE id = $1) WHERE id = $2`, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ListDevices(ctx, "cust-1"); err == nil {
		t.Fatal("a ciphertext moved to another device was accepted")
	}

	// The same database with another key-encryption key cannot read the data key.
	if _, err := pgstore.NewTokenCrypto(ctx, e.pool, bytes.Repeat([]byte{9}, 32)); err == nil {
		t.Fatal("data keys were unwrapped with the wrong key-encryption key")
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

	n, err := store.EncryptExistingTokens(ctx, 1) // batch of one: exercises the loop
	if err != nil || n != 2 {
		t.Fatalf("converted %d (%v), want 2", n, err)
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
		if w := at.Sub(e.clock.Now()); w < domain.PushBackoff(1)/2 || w > domain.PushBackoff(1)+time.Millisecond {
			t.Fatalf("retry in %v, outside [%v, %v]", w, domain.PushBackoff(1)/2, domain.PushBackoff(1))
		}
	}
}
