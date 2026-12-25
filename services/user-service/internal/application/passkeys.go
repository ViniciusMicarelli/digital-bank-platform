package application

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/ports"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
)

const PasskeyTTL = 2 * time.Minute

type Passkeys struct {
	store ports.PasskeyStore
	wa    *webauthn.WebAuthn
	now   func() time.Time
}
type PasskeyOptions struct {
	ID        string
	Options   []byte
	ExpiresAt time.Time
}
type passkeyUser struct {
	id          string
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return []byte(u.id) }
func (u passkeyUser) WebAuthnName() string                       { return u.id }
func (u passkeyUser) WebAuthnDisplayName() string                { return "Back Office analyst" }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

func NewPasskeys(store ports.PasskeyStore, rp string, origins []string) (*Passkeys, error) {
	if rp == "" || len(origins) == 0 {
		return nil, errors.New("WebAuthn requires RPID and explicit origins")
	}
	for _, origin := range origins {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || (u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "localhost")) {
			return nil, fmt.Errorf("invalid WebAuthn origin")
		}
	}
	wa, err := webauthn.New(&webauthn.Config{RPID: rp, RPDisplayName: "Digital Bank Back Office", RPOrigins: origins,
		AuthenticatorSelection: protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired},
		Timeouts:               webauthn.TimeoutsConfig{Login: webauthn.TimeoutConfig{Enforce: true, Timeout: PasskeyTTL}, Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: PasskeyTTL}}})
	if err != nil {
		return nil, err
	}
	return &Passkeys{store: store, wa: wa, now: time.Now}, nil
}
func (s *Passkeys) user(ctx context.Context, id string) (passkeyUser, error) {
	if _, err := uuid.Parse(id); err != nil {
		return passkeyUser{}, ports.ErrPasskey
	}
	keys, err := s.store.Passkeys(ctx, id)
	u := passkeyUser{id: id}
	for _, k := range keys {
		u.credentials = append(u.credentials, k.Credential)
	}
	return u, err
}
func (s *Passkeys) Begin(ctx context.Context, actor string, register bool) (PasskeyOptions, error) {
	var options any
	var session *webauthn.SessionData
	var err error
	kind := "LOGIN"
	if register {
		kind = "REGISTER"
		var u passkeyUser
		u, err = s.user(ctx, actor)
		if err != nil {
			return PasskeyOptions{}, err
		}
		if len(u.credentials) >= 10 {
			return PasskeyOptions{}, ports.ErrPasskey
		}
		excludes := make([]protocol.CredentialDescriptor, 0, len(u.credentials))
		for _, c := range u.credentials {
			excludes = append(excludes, c.Descriptor())
		}
		options, session, err = s.wa.BeginRegistration(u, webauthn.WithExclusions(excludes))
	} else {
		options, session, err = s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		actor = ""
	}
	if err != nil {
		return PasskeyOptions{}, err
	}
	session.Expires = s.now().Add(PasskeyTTL)
	b, err := json.Marshal(options)
	if err != nil {
		return PasskeyOptions{}, err
	}
	ch := ports.PasskeyChallenge{ID: uuid.NewString(), Analyst: actor, Kind: kind, Session: *session, ExpiresAt: session.Expires}
	if err = s.store.PutChallenge(ctx, ch); err != nil {
		return PasskeyOptions{}, err
	}
	return PasskeyOptions{ID: ch.ID, Options: b, ExpiresAt: ch.ExpiresAt}, nil
}
func (s *Passkeys) Finish(ctx context.Context, actor, id string, body []byte, register bool) (string, error) {
	if _, err := uuid.Parse(id); err != nil {
		return "", ports.ErrPasskey
	}
	ch, err := s.store.TakeChallenge(ctx, id)
	if err != nil {
		return "", err
	}
	kind := "LOGIN"
	if register {
		kind = "REGISTER"
	}
	if ch.Kind != kind || ch.Analyst != actor || !s.now().Before(ch.ExpiresAt) || len(body) > 64<<10 {
		return "", ports.ErrPasskey
	}
	if register {
		u, err := s.user(ctx, actor)
		if err != nil {
			return "", err
		}
		parsed, err := protocol.ParseCredentialCreationResponseBody(bytes.NewReader(body))
		if err != nil {
			return "", ports.ErrPasskey
		}
		credential, err := s.wa.CreateCredential(u, ch.Session, parsed)
		if err != nil {
			return "", ports.ErrPasskey
		}
		if err = s.store.RegisterPasskey(ctx, actor, *credential, s.now()); err != nil {
			return "", err
		}
		return actor, nil
	}
	parsed, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(body))
	if err != nil {
		return "", ports.ErrPasskey
	}
	var previous webauthn.Credential
	user, credential, err := s.wa.ValidatePasskeyLogin(func(rawID, handle []byte) (webauthn.User, error) {
		u, err := s.user(ctx, string(handle))
		if err != nil {
			return nil, err
		}
		for _, c := range u.credentials {
			if bytes.Equal(c.ID, rawID) {
				previous = c
				return u, nil
			}
		}
		return nil, ports.ErrPasskey
	}, ch.Session, parsed)
	if err != nil || credential.Authenticator.CloneWarning {
		return "", ports.ErrPasskey
	}
	actor = string(user.WebAuthnID())
	if err = s.store.UsePasskey(ctx, actor, previous, *credential, s.now()); err != nil {
		return "", err
	}
	return actor, nil
}
func (s *Passkeys) List(ctx context.Context, actor string) ([]ports.Passkey, error) {
	return s.store.Passkeys(ctx, actor)
}
func (s *Passkeys) Delete(ctx context.Context, actor, id string) error {
	b, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || len(b) == 0 || len(b) > 1024 {
		return ports.ErrPasskey
	}
	return s.store.DeletePasskey(ctx, actor, id, s.now())
}
