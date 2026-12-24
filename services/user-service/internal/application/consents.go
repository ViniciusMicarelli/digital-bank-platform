package application

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/secretbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/ports"
)

// Consents runs the simulated data-sharing consents (DB-48; not Open Finance
// Brasil): granting, revoking, authorizing a read, expiry and the aggregated
// access notification.
type Consents struct {
	store    ports.ConsentStore
	tokenKey []byte
	log      *slog.Logger
	now      func() time.Time
}

// NewConsents derives the token key from the service master key.
func NewConsents(store ports.ConsentStore, masterKey []byte, log *slog.Logger) *Consents {
	return &Consents{store: store, tokenKey: secretbox.DeriveKey(masterKey, "consent-token-v1"), log: log, now: time.Now}
}

// Now is the service clock.
func (c *Consents) Now() time.Time { return c.now() }

// SetClock replaces the clock (tests).
func (c *Consents) SetClock(now func() time.Time) { c.now = now }

func (c *Consents) Apps(ctx context.Context) ([]domain.App, error) { return c.store.Apps(ctx) }

func checkKey(key string) error {
	if n := len(strings.TrimSpace(key)); n < 8 || n > 100 {
		return domain.ErrInvalidArgument
	}
	return nil
}

// Create grants a consent and returns it with its token (shown to the
// customer; a replay of the same key returns the same token).
func (c *Consents) Create(ctx context.Context, customer, key string, req domain.NewConsentRequest) (domain.Consent, string, error) {
	if err := checkKey(key); err != nil {
		return domain.Consent{}, "", err
	}
	if err := req.Normalize(); err != nil {
		return domain.Consent{}, "", err
	}
	got, _, err := c.store.Create(ctx, customer, key, req, func(id string) string { return domain.Token(c.tokenKey, id) }, c.now())
	if err != nil {
		return domain.Consent{}, "", err
	}
	return got, domain.Token(c.tokenKey, got.ID), nil
}

func (c *Consents) List(ctx context.Context, customer, status string) ([]domain.Consent, error) {
	if status != "" && status != domain.ConsentActive && status != domain.ConsentRevoked && status != domain.ConsentExpired {
		return nil, domain.ErrInvalidArgument
	}
	return c.store.List(ctx, customer, status, c.now())
}

func (c *Consents) Get(ctx context.Context, customer, id string) (domain.Consent, error) {
	return c.store.Get(ctx, customer, id)
}

func (c *Consents) Events(ctx context.Context, customer, id string) ([]domain.ConsentEvent, error) {
	return c.store.Events(ctx, customer, id)
}

func (c *Consents) Revoke(ctx context.Context, customer, id, key string) (domain.Consent, error) {
	if err := checkKey(key); err != nil {
		return domain.Consent{}, err
	}
	return c.store.Revoke(ctx, customer, id, key, c.now())
}

// Authorize lets an app read scope with its token. Order: token (401), status
// (401), scope (403). The access is recorded in the same transaction.
func (c *Consents) Authorize(ctx context.Context, token, scope string) (domain.Consent, error) {
	if !domain.ValidScope(scope) {
		return domain.Consent{}, domain.ErrInvalidArgument
	}
	return c.store.Authorize(ctx, token, scope, c.now())
}

// ExpireOnce records the expiry of consents past their term.
func (c *Consents) ExpireOnce(ctx context.Context) int {
	total := 0
	for {
		n, err := c.store.ExpireDue(ctx, c.now(), 200)
		if err != nil {
			c.log.ErrorContext(ctx, "expire consents", "error", err)
			return total
		}
		total += n
		if n < 200 {
			return total
		}
	}
}

// NotifyOnce emits the aggregated "app read your data" events.
func (c *Consents) NotifyOnce(ctx context.Context) int {
	total := 0
	for {
		n, err := c.store.NotifyAccesses(ctx, 200)
		if err != nil {
			c.log.ErrorContext(ctx, "consent access summary", "error", err)
			return total
		}
		total += n
		if n < 200 {
			return total
		}
	}
}

// Run runs the expiry job every expiryEvery and the access summary every
// summaryEvery until ctx ends.
func (c *Consents) Run(ctx context.Context, expiryEvery, summaryEvery time.Duration) {
	e, s := time.NewTicker(expiryEvery), time.NewTicker(summaryEvery)
	defer e.Stop()
	defer s.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.C:
			c.ExpireOnce(ctx)
		case <-s.C:
			c.NotifyOnce(ctx)
		}
	}
}
