package application

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/domain"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func passkeyClaims(t *testing.T, token string) *domain.AccessClaims {
	t.Helper()
	c := &domain.AccessClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(token, c); err != nil {
		t.Fatal(err)
	}
	return c
}
func TestPasskeyStaffSessionAndRefresh(t *testing.T) {
	s, pool, _ := setup(t)
	ctx := context.Background()
	id, err := s.EnsureAnalyst(ctx, "passkey@example.com", password, "Passkey Analyst", "")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.WithPasskeyVerifier(func(_ context.Context, ceremony string, body []byte) (string, error) {
		calls++
		if ceremony != "ceremony" || string(body) != "assertion" {
			return "", domain.ErrInvalidCredentials
		}
		return id.String(), nil
	})
	got, pair, err := s.LoginPasskey(ctx, "ceremony", []byte("assertion"), laptop)
	if err != nil || got != id || calls != 1 {
		t.Fatalf("login: %v %v calls=%d", got, err, calls)
	}
	if sub, err := verify(t, s, pair.AccessToken); err != nil || sub != id.String() {
		t.Fatalf("signature verification: %q %v", sub, err)
	}
	first := passkeyClaims(t, pair.AccessToken)
	if first.Role != domain.RoleAnalyst || !slices.Equal(first.AMR, []string{"webauthn"}) || first.SID == "" {
		t.Fatalf("claims: %+v", first)
	}
	refreshed, err := s.Refresh(ctx, pair.RefreshToken, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	next := passkeyClaims(t, refreshed.AccessToken)
	if !slices.Equal(next.AMR, []string{"webauthn"}) || next.SID != first.SID {
		t.Fatalf("refresh lost authentication method: %+v", next)
	}
	var n int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE payload->>'type'='identity.staff.passkey.login'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("login audit event: %d %v", n, err)
	}
	if err = s.Logout(ctx, refreshed.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Refresh(ctx, refreshed.RefreshToken, ""); !errors.Is(err, domain.ErrRefreshReused) {
		t.Fatalf("logout did not revoke: %v", err)
	}
}
func TestPasskeyRefusesCustomerLockedAndFailedVerification(t *testing.T) {
	s, pool, _ := setup(t)
	ctx := context.Background()
	id, err := s.Register(ctx, "customer@example.com", password, "Customer Example")
	if err != nil {
		t.Fatal(err)
	}
	s.WithPasskeyVerifier(func(context.Context, string, []byte) (string, error) { return id.String(), nil })
	if _, p, err := s.LoginPasskey(ctx, "x", nil, laptop); !errors.Is(err, domain.ErrInvalidCredentials) || p.AccessToken != "" {
		t.Fatalf("customer accepted: %v", err)
	}
	if _, err = pool.Exec(ctx, `UPDATE credentials SET role='ANALYST', locked_until=now()+interval '1 hour' WHERE customer_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, p, err := s.LoginPasskey(ctx, "x", nil, laptop); !errors.Is(err, domain.ErrLocked) || p.AccessToken != "" {
		t.Fatalf("locked analyst accepted: %v", err)
	}
	sentinel := errors.New("verification unavailable")
	s.WithPasskeyVerifier(func(context.Context, string, []byte) (string, error) { return "", sentinel })
	if _, _, err = s.LoginPasskey(ctx, "x", nil, laptop); !errors.Is(err, sentinel) {
		t.Fatalf("verification failure: %v", err)
	}
	var n int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("failed login created session: %d %v", n, err)
	}
	s.WithPasskeyVerifier(func(context.Context, string, []byte) (string, error) { return uuid.NewString(), nil })
	if _, _, err = s.LoginPasskey(ctx, "x", nil, laptop); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown identity: %v", err)
	}
}

func TestPasskeyLoginFailsClosedWithoutAudit(t *testing.T) {
	s, pool, _ := setup(t)
	ctx := context.Background()
	id, err := s.EnsureAnalyst(ctx, "audit@example.com", password, "Audit Analyst", "")
	if err != nil {
		t.Fatal(err)
	}
	s.WithPasskeyVerifier(func(context.Context, string, []byte) (string, error) { return id.String(), nil })
	if _, err = pool.Exec(ctx, `ALTER TABLE outbox ADD CONSTRAINT test_no_login CHECK (payload->>'type' <> 'identity.staff.passkey.login')`); err != nil {
		t.Fatal(err)
	}
	if got, pair, err := s.LoginPasskey(ctx, "x", nil, laptop); err == nil || got != uuid.Nil || pair.AccessToken != "" || pair.RefreshToken != "" {
		t.Fatalf("login returned tokens without audit: %v %v", got, err)
	}
	for _, table := range []string{"sessions", "refresh_tokens"} {
		var n int
		if err = pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s rollback: %d %v", table, n, err)
		}
	}
}
