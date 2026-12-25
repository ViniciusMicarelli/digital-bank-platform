package ports

import (
	"context"
	"errors"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

var ErrPasskey = errors.New("invalid, expired or already used passkey ceremony")

type PasskeyChallenge struct {
	ID, Analyst, Kind string
	Session           webauthn.SessionData
	ExpiresAt         time.Time
}
type Passkey struct {
	Credential webauthn.Credential
	CreatedAt  time.Time
}

// PasskeyStore persists ceremonies across replicas. Take consumes even failed
// attempts. Credential mutations and their audit record must be atomic.
type PasskeyStore interface {
	PutChallenge(context.Context, PasskeyChallenge) error
	TakeChallenge(context.Context, string) (PasskeyChallenge, error)
	Passkeys(context.Context, string) ([]Passkey, error)
	RegisterPasskey(context.Context, string, webauthn.Credential, time.Time) error
	UsePasskey(context.Context, string, webauthn.Credential, webauthn.Credential, time.Time) error
	DeletePasskey(context.Context, string, string, time.Time) error
}
