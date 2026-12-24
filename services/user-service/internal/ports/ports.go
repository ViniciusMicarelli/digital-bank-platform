// Package ports declares the user service's dependencies.
package ports

import (
	"context"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
)

type Store interface {
	Profile(ctx context.Context, customer string) (domain.Profile, error)
	// Save upserts the profile; a CPF already verified or in verification
	// for another customer is refused (DOCUMENT_IN_USE).
	Save(ctx context.Context, p domain.Profile, events ...outbox.Message) error
	// Pending lists customers whose verification waits for the bureau.
	Pending(ctx context.Context, before time.Time, limit int) ([]string, error)
	// InReview lists the customers waiting for an analyst, oldest first.
	InReview(ctx context.Context, limit int) ([]string, error)
}

// Bureau checks a person against credit bureaus / government records.
type Bureau interface {
	Check(ctx context.Context, p domain.Profile) (domain.BureauDecision, string, error)
}

// ConsentStore keeps the simulated data-sharing consents (DB-48). Methods that
// change state do it in one transaction with the audit event and outbox event.
type ConsentStore interface {
	Apps(ctx context.Context) ([]domain.App, error)
	// Create grants a consent; replayed is true when the key was used before
	// with the same request (the first result is returned).
	Create(ctx context.Context, customer, key string, req domain.NewConsentRequest, tokenOf func(id string) string, now time.Time) (c domain.Consent, replayed bool, err error)
	List(ctx context.Context, customer, status string, now time.Time) ([]domain.Consent, error)
	Get(ctx context.Context, customer, id string) (domain.Consent, error)
	Events(ctx context.Context, customer, id string) ([]domain.ConsentEvent, error)
	Revoke(ctx context.Context, customer, id, key string, now time.Time) (domain.Consent, error)
	// Authorize checks the token and scope and records the access, atomically.
	Authorize(ctx context.Context, token, scope string, now time.Time) (domain.Consent, error)
	ExpireDue(ctx context.Context, now time.Time, limit int) (int, error)
	NotifyAccesses(ctx context.Context, limit int) (int, error)
}
