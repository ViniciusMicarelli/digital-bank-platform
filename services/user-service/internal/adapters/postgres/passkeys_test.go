package postgres

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/ports"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/migrations"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
)

func TestPasskeyMutationAtomicity(t *testing.T) {
	pool := pgtest.NewDB(t, migrations.FS, ".")
	s := NewPasskeyStore(pool)
	ctx := context.Background()
	actor := uuid.NewString()
	now := time.Now()
	c := webauthn.Credential{ID: []byte("credential"), PublicKey: []byte("public-key")}
	id := base64.RawURLEncoding.EncodeToString(c.ID)
	if err := s.RegisterPasskey(ctx, actor, c, now); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterPasskey(ctx, uuid.NewString(), c, now); !errors.Is(err, ports.ErrPasskey) {
		t.Fatalf("credential assigned twice: %v", err)
	}
	next := c
	next.Authenticator.SignCount = 1
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.UsePasskey(ctx, actor, c, next, now); err == nil {
				winners.Add(1)
			} else if !errors.Is(err, ports.ErrPasskey) {
				t.Errorf("update: %v", err)
			}
		})
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("stale credential update winners: %d", winners.Load())
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE staff_passkey_audit RENAME TO unavailable_audit`); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePasskey(ctx, actor, id, now); err == nil {
		t.Fatal("removed credential without audit")
	}
	keys, err := s.Passkeys(ctx, actor)
	if err != nil || len(keys) != 1 || keys[0].Credential.Authenticator.SignCount != 1 {
		t.Fatalf("delete rollback: %+v %v", keys, err)
	}
	changed := next
	changed.Authenticator.SignCount = 2
	if err := s.UsePasskey(ctx, actor, next, changed, now); err == nil {
		t.Fatal("updated credential without audit")
	}
	c.ID = []byte("new-credential")
	if err := s.RegisterPasskey(ctx, actor, c, now); err == nil {
		t.Fatal("registered credential without audit")
	}
	keys, err = s.Passkeys(ctx, actor)
	if err != nil || len(keys) != 1 || keys[0].Credential.Authenticator.SignCount != 1 {
		t.Fatalf("mutation rollback: %+v %v", keys, err)
	}
}
