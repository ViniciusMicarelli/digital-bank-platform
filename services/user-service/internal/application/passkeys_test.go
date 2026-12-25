package application

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/ports"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/testpasskey"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/migrations"
	"github.com/google/uuid"
)

func TestPasskeyConfiguration(t *testing.T) {
	for _, in := range []struct {
		rp      string
		origins []string
	}{{"", nil}, {"localhost", nil}, {"localhost", []string{""}}, {"bank.example", []string{"http://bank.example"}}, {"bank.example", []string{"https://bank.example/other"}}} {
		if _, err := NewPasskeys(nil, in.rp, in.origins); err == nil {
			t.Fatalf("accepted invalid config: %#v", in)
		}
	}
	if _, err := NewPasskeys(nil, "localhost", []string{"http://localhost:8081"}); err != nil {
		t.Fatal(err)
	}
}

// Unit test the expiry, purpose and actor checks without I/O or an authenticator.
type challengeOnly struct {
	ports.PasskeyStore
	ch   ports.PasskeyChallenge
	used bool
}

func (m *challengeOnly) TakeChallenge(context.Context, string) (ports.PasskeyChallenge, error) {
	if m.used {
		return m.ch, ports.ErrPasskey
	}
	m.used = true
	return m.ch, nil
}
func TestPasskeyCeremonyBinding(t *testing.T) {
	for _, tc := range []struct {
		name, actor, kind string
		expires           time.Time
		register          bool
	}{
		{"expired", "", "LOGIN", time.Now().Add(-time.Second), false},
		{"wrong purpose", "", "REGISTER", time.Now().Add(time.Minute), false},
		{"wrong actor", uuid.NewString(), "REGISTER", time.Now().Add(time.Minute), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &challengeOnly{ch: ports.PasskeyChallenge{Analyst: "", Kind: tc.kind, ExpiresAt: tc.expires}}
			s, _ := NewPasskeys(m, "localhost", []string{"http://localhost:8081"})
			for range 2 {
				if _, err := s.Finish(context.Background(), tc.actor, uuid.NewString(), []byte(`{}`), tc.register); !errors.Is(err, ports.ErrPasskey) {
					t.Fatalf("got %v", err)
				}
			}
		})
	}
}
func TestPasskeyLifecycleOffline(t *testing.T) {
	pool := pgtest.NewDB(t, migrations.FS, ".")
	store := pgstore.NewPasskeyStore(pool)
	s, err := NewPasskeys(store, "localhost", []string{"http://localhost:8081"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	actor := uuid.NewString()
	auth := testpasskey.New(t, actor)
	o, err := s.Begin(ctx, actor, true)
	if err != nil {
		t.Fatal(err)
	}
	body := auth.Registration(t, o.Options)
	if got, err := s.Finish(ctx, actor, o.ID, body, true); err != nil || got != actor {
		t.Fatalf("register: %s %v", got, err)
	}
	if _, err = s.Finish(ctx, actor, o.ID, body, true); !errors.Is(err, ports.ErrPasskey) {
		t.Fatalf("registration replay: %v", err)
	}
	keys, err := s.List(ctx, actor)
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys: %v %v", keys, err)
	}
	for _, tc := range []struct {
		name   string
		mutate func()
		flags  byte
	}{
		{"wrong origin", func() { auth.Origin = "https://evil.example" }, 0x05},
		{"wrong RP", func() { auth.RP = "evil.example" }, 0x05},
		{"UV absent", func() {}, 0x01},
		{"wrong user", func() { auth.Actor = uuid.NewString() }, 0x05},
		{"wrong key", func() { auth.ID = []byte("unknown") }, 0x05},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := *auth
			defer func() { *auth = saved }()
			tc.mutate()
			login, err := s.Begin(ctx, "", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Finish(ctx, "", login.ID, auth.Assertion(t, login.Options, 1, tc.flags), false); !errors.Is(err, ports.ErrPasskey) {
				t.Fatalf("accepted invalid assertion: %v", err)
			}
			if _, err := s.Finish(ctx, "", login.ID, auth.Assertion(t, login.Options, 1, 0x05), false); !errors.Is(err, ports.ErrPasskey) {
				t.Fatalf("failure did not consume challenge: %v", err)
			}
		})
	}
	login, err := s.Begin(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	assertion := auth.Assertion(t, login.Options, 1, 0x05)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := s.Finish(ctx, "", login.ID, assertion, false); err == nil {
				successes.Add(1)
			} else if !errors.Is(err, ports.ErrPasskey) {
				t.Errorf("concurrent finish: %v", err)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("challenge winners: %d", successes.Load())
	}
	// A fresh challenge cannot be completed with the previous assertion.
	next, err := s.Begin(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Finish(ctx, "", next.ID, assertion, false); !errors.Is(err, ports.ErrPasskey) {
		t.Fatalf("wrong challenge: %v", err)
	}
	// Counter rollback is rejected even on a fresh correctly signed assertion.
	next, err = s.Begin(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Finish(ctx, "", next.ID, auth.Assertion(t, next.Options, 1, 0x05), false); !errors.Is(err, ports.ErrPasskey) {
		t.Fatalf("counter rollback: %v", err)
	}
	// Expiry is server-enforced and consumes the challenge.
	next, err = s.Begin(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE staff_passkey_challenges SET expires_at=now()-interval '1 second' WHERE id=$1`, next.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Finish(ctx, "", next.ID, auth.Assertion(t, next.Options, 2, 0x05), false); !errors.Is(err, ports.ErrPasskey) {
		t.Fatalf("expired challenge: %v", err)
	}
	if err = s.Delete(ctx, uuid.NewString(), keysID(keys[0])); !errors.Is(err, ports.ErrPasskey) {
		t.Fatalf("other analyst removed key: %v", err)
	}
	if err = s.Delete(ctx, actor, keysID(keys[0])); err != nil {
		t.Fatal(err)
	}
	next, err = s.Begin(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Finish(ctx, "", next.ID, auth.Assertion(t, next.Options, 2, 0x05), false); !errors.Is(err, ports.ErrPasskey) {
		t.Fatalf("deleted key login: %v", err)
	}
	var n int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM staff_passkey_audit WHERE analyst_id=$1`, actor).Scan(&n); err != nil || n != 3 {
		t.Fatalf("atomic lifecycle audit count: %d %v", n, err)
	}
}

func keysID(k ports.Passkey) string { return base64.RawURLEncoding.EncodeToString(k.Credential.ID) }
