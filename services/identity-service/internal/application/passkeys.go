package application

import (
	"context"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/ports"
	"github.com/google/uuid"
)

// WithPasskeyVerifier accepts only the server-to-server verification adapter,
// never an identity or boolean supplied by the HTTP caller.
func (s *Service) WithPasskeyVerifier(verify func(context.Context, string, []byte) (string, error)) *Service {
	s.verifyPasskey = verify
	return s
}
func (s *Service) LoginPasskey(ctx context.Context, ceremony string, body []byte, device domain.Device) (uuid.UUID, TokenPair, error) {
	if s.verifyPasskey == nil {
		return uuid.Nil, TokenPair{}, domain.ErrInvalidCredentials
	}
	actor, err := s.verifyPasskey(ctx, ceremony, body)
	if err != nil {
		return uuid.Nil, TokenPair{}, err
	}
	id, err := uuid.Parse(actor)
	if err != nil {
		return uuid.Nil, TokenPair{}, domain.ErrInvalidCredentials
	}
	now := s.now()
	var pair TokenPair
	err = s.store.InTx(ctx, func(tx ports.Tx) error {
		c, err := tx.CredentialsForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if c.Role != domain.RoleAnalyst {
			return domain.ErrInvalidCredentials
		}
		if c.Closed {
			return domain.ErrAccountClosed
		}
		if c.Locked(now) {
			return domain.ErrLocked
		}
		session, err := s.openSession(ctx, tx, id, device, now)
		if err != nil {
			return err
		}
		pair, _, err = s.issue(ctx, tx, id, session, c, now, "webauthn")
		if err != nil {
			return err
		}
		ev, err := outbox.NewEvent(ctx, "identity-service", "identity.staff.passkey.login", map[string]string{"analyst_id": id.String(), "session_id": session.String()})
		if err != nil {
			return err
		}
		return tx.Publish(ctx, outbox.Message{Topic: "bank.identity.events", Key: id.String(), Event: ev})
	})
	if err != nil {
		return uuid.Nil, TokenPair{}, err
	}
	return id, pair, nil
}
