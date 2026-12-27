// Package ports declares the notification service's dependencies.
package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/domain"
)

// Delivery is a push or e-mail to send.
type Delivery struct {
	Notification domain.Notification
	Channel      domain.Channel
	Attempts     int
}

type Store interface {
	PushStore
	SetOwner(ctx context.Context, account uuid.UUID, customer string) error
	Owner(ctx context.Context, account uuid.UUID) (string, bool, error)
	Preferences(ctx context.Context, customer string) (domain.Preferences, error)
	SetPreferences(ctx context.Context, customer string, p domain.Preferences) error
	// Save records the notifications of one event exactly once (inbox), with
	// their pending deliveries, and wakes the customers' live streams.
	Save(ctx context.Context, eventID string, ns []domain.Notification) error
	// List returns notifications newest first, before beforeID if set.
	List(ctx context.Context, customer string, unreadOnly bool, beforeID uuid.UUID, limit int) ([]domain.Notification, int, error)
	// After returns notifications newer than afterID, oldest first.
	After(ctx context.Context, customer string, afterID uuid.UUID, limit int) ([]domain.Notification, error)
	Latest(ctx context.Context, customer string) (uuid.UUID, error)
	MarkRead(ctx context.Context, customer string, ids []uuid.UUID) (int, error)
	PendingDeliveries(ctx context.Context, limit int) ([]Delivery, error)
	SetDelivery(ctx context.Context, notification uuid.UUID, ch domain.Channel, status string) error
}

// PushJob is one push to one device, due now.
type PushJob struct {
	ID           uuid.UUID
	Notification domain.Notification
	Device       domain.PushDevice
	// Attempts made, including the one this claim starts.
	Attempts int
}

// PushStore keeps devices, push preferences and the push queue.
type PushStore interface {
	// RegisterDevice is idempotent by token: it returns the existing device
	// (re-activated, and handed to this customer and session) or creates one.
	// ErrTooManyDevices when the customer already has domain.MaxActiveDevices.
	RegisterDevice(ctx context.Context, d domain.PushDevice) (dev domain.PushDevice, created bool, err error)
	// ListDevices returns the customer's active devices, oldest first.
	ListDevices(ctx context.Context, customer string) ([]domain.PushDevice, error)
	// RevokeDevice revokes one of the customer's devices (ErrNotFound when it is
	// someone else's or does not exist; already revoked is fine) and cancels its
	// queued pushes.
	RevokeDevice(ctx context.Context, customer string, id uuid.UUID) error
	// RevokeDeviceByID is RevokeDevice for the system (a dead token).
	RevokeDeviceByID(ctx context.Context, id uuid.UUID, now time.Time) error
	// RevokeSessionDevices revokes the devices registered with a login.
	RevokeSessionDevices(ctx context.Context, customer, session string) (int, error)
	// RevokeCustomerDevices revokes every device of a customer.
	RevokeCustomerDevices(ctx context.Context, customer string) (int, error)

	PushPreferences(ctx context.Context, customer string) (domain.PushPreferences, error)
	// UpdatePushPreferences changes only the groups that are not nil, atomically
	// per column; security is always on.
	UpdatePushPreferences(ctx context.Context, customer string, transactions, billing *bool) (domain.PushPreferences, error)

	// ClaimPushJobs returns up to limit pending jobs due at now for active
	// devices and leases them until now+lease, so replicas do not send twice.
	ClaimPushJobs(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]PushJob, error)
	// FinishPushJob records the outcome. status PENDING reschedules at next.
	FinishPushJob(ctx context.Context, id uuid.UUID, status string, attempts int, next time.Time, lastError string) error
}

type Accounts interface {
	// Customer returns the owner of an account.
	Customer(ctx context.Context, account uuid.UUID) (string, error)
	// HasOpenAccount says whether the customer still has an account that is
	// not closed.
	HasOpenAccount(ctx context.Context, customer string) (bool, error)
}

// PushSender delivers a push to a device. It returns domain.ErrInvalidToken
// when the provider rejects the token for good; any other error is transient.
type PushSender interface {
	SendPush(ctx context.Context, d domain.PushDevice, m domain.PushMessage) error
}

// Sender delivers a push or an e-mail (simulated).
type Sender interface {
	Send(ctx context.Context, ch domain.Channel, n domain.Notification) error
}
