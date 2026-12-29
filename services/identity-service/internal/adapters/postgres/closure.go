package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/inbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// HandleAccountEvent durably recovers a closure if the gateway stopped after
// account-service committed CLOSED. Duplicate delivery cannot reopen sessions.
func (s *Store) HandleAccountEvent(ctx context.Context, ev outbox.Event) error {
	if ev.Type != "account.closed" {
		return nil
	}
	var payload struct {
		CustomerID string `json:"customer_id"`
	}
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		return err
	}
	id, err := uuid.Parse(payload.CustomerID)
	if err != nil {
		return fmt.Errorf("closure customer: %w", err)
	}
	return pg.Redact(inbox.Handle(ctx, s.pool, "identity-service.accounts", ev, func(tx pgx.Tx) error {
		// Lock in the same order as login, serializing token issuance with revocation.
		var customer uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT customer_id FROM credentials WHERE customer_id=$1 FOR UPDATE`, id).Scan(&customer); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE credentials SET closed=true, updated_at=now() WHERE customer_id=$1`, id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id FROM sessions WHERE customer_id=$1 AND revoked_at IS NULL FOR UPDATE`, id)
		if err != nil {
			return err
		}
		sessions, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		unit := &txStore{tx: tx}
		for _, session := range sessions {
			if err := unit.RevokeFamily(ctx, session); err != nil {
				return err
			}
			event, err := outbox.NewEvent(ctx, "identity-service", "identity.session.ended", map[string]string{"customer_id": id.String(), "session_id": session.String()})
			if err != nil {
				return err
			}
			if err := unit.Publish(ctx, outbox.Message{Topic: "bank.identity.events", Key: id.String(), Event: event}); err != nil {
				return err
			}
		}
		return nil
	}))
}
