// Package application turns events into notifications, delivers them (in
// the app, by push, by e-mail) and streams them live to connected clients.
package application

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/ports"
)

type Service struct {
	store    ports.Store
	accounts ports.Accounts
	sender   ports.Sender
	push     ports.PushSender
	now      func() time.Time
	jitter   func() float64
	log      *slog.Logger

	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

func New(store ports.Store, accounts ports.Accounts, sender ports.Sender, log *slog.Logger) *Service {
	return &Service{store: store, accounts: accounts, sender: sender, now: time.Now, jitter: domain.RandomJitter, log: log, subs: map[string]map[chan struct{}]struct{}{}}
}

// WithPush sets the push provider; without one, queued pushes wait.
func (s *Service) WithPush(p ports.PushSender) *Service {
	s.push = p
	return s
}

// WithClock replaces the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// WithJitter replaces the random source of the retry backoff (tests).
func (s *Service) WithJitter(f func() float64) *Service {
	s.jitter = f
	return s
}

// HandleEvent is the Kafka handler.
func (s *Service) HandleEvent(ctx context.Context, ev outbox.Event) error {
	if ev.Type == "account.opened" {
		var p struct {
			AccountID  uuid.UUID `json:"account_id"`
			CustomerID string    `json:"customer_id"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		return s.store.SetOwner(ctx, p.AccountID, p.CustomerID)
	}
	if ev.Type == "identity.session.ended" {
		return s.sessionEnded(ctx, ev)
	}
	drafts, err := domain.FromEvent(domain.Event{ID: ev.ID, Type: ev.Type, OccurredAt: ev.OccurredAt, Payload: ev.Payload}, s.now())
	if err != nil || len(drafts) == 0 {
		return err
	}
	ns := make([]domain.Notification, 0, len(drafts))
	for _, d := range drafts {
		customer, err := d.CustomerID, error(nil)
		if customer == "" {
			customer, err = s.customer(ctx, d.AccountID)
		}
		if errors.Is(err, domain.ErrNotFound) {
			s.log.WarnContext(ctx, "notification for an unknown account dropped", "event", ev.Type, "account_id", d.AccountID)
			continue
		}
		if err != nil {
			return err
		}
		prefs, err := s.store.Preferences(ctx, customer)
		if err != nil {
			return err
		}
		if d.OccurredAt.IsZero() {
			d.OccurredAt = s.now()
		}
		channels := prefs.Channels(d)
		if slices.Contains(channels, domain.Push) {
			pp, err := s.store.PushPreferences(ctx, customer)
			if err != nil {
				return err
			}
			if !pp.Allows(domain.GroupOf(d)) { // the customer turned this group off
				channels = slices.DeleteFunc(channels, func(c domain.Channel) bool { return c == domain.Push })
			}
		}
		ns = append(ns, domain.Notification{ID: uuid.Must(uuid.NewV7()), CustomerID: customer, Draft: d, Channels: channels})
	}
	if err := s.store.Save(ctx, ev.ID, ns); err != nil {
		return err
	}
	if ev.Type == "account.closed" {
		return s.accountClosed(ctx, ns)
	}
	return nil
}

// sessionEnded revokes the push tokens registered with a login that ended
// (logout, or the customer ending it). Revoking is idempotent, so Kafka may
// redeliver.
func (s *Service) sessionEnded(ctx context.Context, ev outbox.Event) error {
	var p struct {
		CustomerID string `json:"customer_id"`
		SessionID  string `json:"session_id"`
	}
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return err
	}
	if p.CustomerID == "" || p.SessionID == "" {
		return nil // nothing to revoke; retrying would not help
	}
	n, err := s.store.RevokeSessionDevices(ctx, p.CustomerID, p.SessionID)
	if err == nil && n > 0 {
		s.log.InfoContext(ctx, "push devices revoked on session end", "customer_id", p.CustomerID, "devices", n)
	}
	return err
}

// accountClosed revokes every push token of the customer once their last open
// account is closed: a customer with another account keeps their pushes.
func (s *Service) accountClosed(ctx context.Context, ns []domain.Notification) error {
	seen := map[string]bool{}
	for _, n := range ns {
		if seen[n.CustomerID] {
			continue
		}
		seen[n.CustomerID] = true
		open, err := s.accounts.HasOpenAccount(ctx, n.CustomerID)
		if err != nil {
			return err
		}
		if open {
			continue
		}
		if _, err := s.store.RevokeCustomerDevices(ctx, n.CustomerID); err != nil {
			return err
		}
	}
	return nil
}

// customer finds who owns an account: from account.opened events, or by
// asking account-service when another topic's event arrived first.
func (s *Service) customer(ctx context.Context, account uuid.UUID) (string, error) {
	c, ok, err := s.store.Owner(ctx, account)
	if err != nil || ok {
		return c, err
	}
	if c, err = s.accounts.Customer(ctx, account); err != nil {
		return "", err
	}
	return c, s.store.SetOwner(ctx, account, c)
}

func (s *Service) List(ctx context.Context, customer string, unreadOnly bool, before uuid.UUID, limit int) ([]domain.Notification, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	return s.store.List(ctx, customer, unreadOnly, before, limit)
}

// MarkRead marks ids (all unread when empty) as read.
func (s *Service) MarkRead(ctx context.Context, customer string, ids []uuid.UUID) (int, error) {
	return s.store.MarkRead(ctx, customer, ids)
}

func (s *Service) Preferences(ctx context.Context, customer string) (domain.Preferences, error) {
	return s.store.Preferences(ctx, customer)
}

// ---- push devices ----

// RegisterDevice registers (idempotently, by token) a phone for pushes.
func (s *Service) RegisterDevice(ctx context.Context, customer, platform, token, session string) (domain.PushDevice, bool, error) {
	p, err := domain.ParsePlatform(platform)
	if err != nil {
		return domain.PushDevice{}, false, err
	}
	if err := domain.ValidateToken(token); err != nil {
		return domain.PushDevice{}, false, err
	}
	return s.store.RegisterDevice(ctx, domain.PushDevice{ID: uuid.Must(uuid.NewV7()), CustomerID: customer, Platform: p, Token: token, SessionID: session})
}

func (s *Service) ListDevices(ctx context.Context, customer string) ([]domain.PushDevice, error) {
	return s.store.ListDevices(ctx, customer)
}

func (s *Service) RevokeDevice(ctx context.Context, customer string, id uuid.UUID) error {
	return s.store.RevokeDevice(ctx, customer, id)
}

func (s *Service) PushPreferences(ctx context.Context, customer string) (domain.PushPreferences, error) {
	return s.store.PushPreferences(ctx, customer)
}

// UpdatePushPreferences changes only the groups that are not nil. Security
// pushes are always on: turning them off is refused.
func (s *Service) UpdatePushPreferences(ctx context.Context, customer string, transactions, security, billing *bool) (domain.PushPreferences, error) {
	if security != nil && !*security {
		return domain.PushPreferences{}, domain.ErrSecurityAlwaysOn
	}
	return s.store.UpdatePushPreferences(ctx, customer, transactions, billing)
}

func (s *Service) SetPreferences(ctx context.Context, customer string, p domain.Preferences) error {
	return s.store.SetPreferences(ctx, customer, p)
}

// ---- live stream ----

// Wake signals the subscribers of a customer (called by the listener).
func (s *Service) Wake(customer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs[customer] {
		select {
		case ch <- struct{}{}:
		default: // already signalled
		}
	}
}

func (s *Service) subscribe(customer string) (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	if s.subs[customer] == nil {
		s.subs[customer] = map[chan struct{}]struct{}{}
	}
	s.subs[customer][ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs[customer], ch)
		if len(s.subs[customer]) == 0 {
			delete(s.subs, customer)
		}
		s.mu.Unlock()
	}
}

// Stream sends the customer's new notifications, after afterID (or from now
// when Nil), until ctx ends. It re-reads on every wake-up and every poll
// interval, so a lost NOTIFY only delays a notification.
func (s *Service) Stream(ctx context.Context, customer string, afterID uuid.UUID, poll time.Duration, send func(domain.Notification) error) error {
	wake, unsubscribe := s.subscribe(customer)
	defer unsubscribe()
	if afterID == uuid.Nil {
		latest, err := s.store.Latest(ctx, customer)
		if err != nil {
			return err
		}
		afterID = latest
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		list, err := s.store.After(ctx, customer, afterID, 100)
		if err != nil {
			return err
		}
		for _, n := range list {
			if err := send(n); err != nil {
				return err
			}
			afterID = n.ID
		}
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		case <-t.C:
		}
	}
}

// ---- deliveries ----

// DeliverOnce sends pending pushes and e-mails; failures are retried, up
// to 5 attempts.
func (s *Service) DeliverOnce(ctx context.Context) int {
	pending, err := s.store.PendingDeliveries(ctx, 100)
	if err != nil {
		s.log.ErrorContext(ctx, "pending deliveries", "error", err)
		return 0
	}
	sent := 0
	for _, d := range pending {
		status := "SENT"
		if err := s.sender.Send(ctx, d.Channel, d.Notification); err != nil {
			s.log.WarnContext(ctx, "delivery failed", "notification_id", d.Notification.ID, "channel", d.Channel, "error", err)
			status = "PENDING"
			if d.Attempts+1 >= 5 {
				status = "FAILED"
			}
		} else {
			sent++
		}
		if err := s.store.SetDelivery(ctx, d.Notification.ID, d.Channel, status); err != nil {
			s.log.ErrorContext(ctx, "record delivery", "error", err)
		}
	}
	return sent
}

// pushLease is how long a claimed push job is invisible to other replicas;
// a crash mid-send makes it due again after that.
const pushLease = 2 * time.Minute

// DeliverPushOnce sends the queued pushes that are due. A dead token revokes
// the device; any other failure is retried with backoff, up to
// domain.MaxPushAttempts. It returns how many were sent.
func (s *Service) DeliverPushOnce(ctx context.Context) int {
	if s.push == nil {
		return 0
	}
	now := s.now()
	jobs, err := s.store.ClaimPushJobs(ctx, now, pushLease, 100)
	if err != nil {
		s.log.ErrorContext(ctx, "claim push jobs", "error", err)
		return 0
	}
	sent := 0
	for _, j := range jobs {
		attempts := j.Attempts // counted when the job was claimed
		err := s.push.SendPush(ctx, j.Device, domain.NewPushMessage(j.Notification))
		status, next, msg := "SENT", now, ""
		switch {
		case err == nil:
			sent++
		case errors.Is(err, domain.ErrInvalidToken):
			status, msg = "REVOKED", domain.PushErrorCode(err)
		case attempts >= domain.MaxPushAttempts:
			status, msg = "FAILED", domain.PushErrorCode(err)
			s.log.WarnContext(ctx, "push gave up", "notification_id", j.Notification.ID, "device_id", j.Device.ID, "attempts", attempts)
		default:
			status, next, msg = "PENDING", now.Add(domain.PushBackoffJitter(attempts, s.jitter())), domain.PushErrorCode(err)
			s.log.WarnContext(ctx, "push failed, will retry", "notification_id", j.Notification.ID, "device_id", j.Device.ID, "attempts", attempts, "retry_at", next)
		}
		if err := s.store.FinishPushJob(ctx, j.ID, status, attempts, next, msg); err != nil {
			s.log.ErrorContext(ctx, "record push", "error", err)
		}
		if status == "REVOKED" { // after the job is recorded: revoking cancels the device's other queued pushes
			if err := s.store.RevokeDeviceByID(ctx, j.Device.ID, now); err != nil {
				s.log.ErrorContext(ctx, "revoke dead push token", "device_id", j.Device.ID, "error", err)
			}
		}
	}
	return sent
}

func (s *Service) RunDeliveries(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.DeliverOnce(ctx)
			s.DeliverPushOnce(ctx)
		}
	}
}

// LogSender simulates push and e-mail providers by logging.
type LogSender struct{ Log *slog.Logger }

func (l LogSender) Send(ctx context.Context, ch domain.Channel, n domain.Notification) error {
	l.Log.InfoContext(ctx, "notification delivered (simulated)", "channel", ch, "customer_id", n.CustomerID, "title", n.Title)
	return nil
}
