// Package push holds PushSender implementations. Only a fake (sandbox) one
// exists: there is no APNs or FCM integration and no provider key anywhere.
package push

import (
	"context"
	"log/slog"
	"strings"
	"sync"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/ports"
)

// Sandbox tokens that make the fake provider misbehave, so the app and the
// tests can see the retry and revocation paths:
//
//	prefix "invalid" -> the provider rejects the token for good
//	prefix "flaky"   -> every send fails transiently
const (
	InvalidTokenPrefix = "invalid"
	FlakyTokenPrefix   = "flaky"
)

const maxKept = 1000

// Sent is one push the fake provider accepted.
type Sent struct {
	DeviceID string
	Platform domain.Platform
	Message  domain.PushMessage
}

// Fake is a sandbox push provider: it keeps what it "sent" in memory and
// logs it without the token.
type Fake struct {
	Log *slog.Logger

	mu   sync.Mutex
	sent []Sent
	// Fail, when set, decides the outcome of a send before the token rules.
	Fail func(d domain.PushDevice) error
}

var _ ports.PushSender = (*Fake)(nil)

type transientError struct{}

func (transientError) Error() string { return "fake push provider: temporarily unavailable" }

func (f *Fake) SendPush(ctx context.Context, d domain.PushDevice, m domain.PushMessage) error {
	if f.Fail != nil {
		if err := f.Fail(d); err != nil {
			return err
		}
	}
	switch {
	case strings.HasPrefix(d.Token, InvalidTokenPrefix):
		return domain.ErrInvalidToken
	case strings.HasPrefix(d.Token, FlakyTokenPrefix):
		return transientError{}
	}
	f.mu.Lock()
	f.sent = append(f.sent, Sent{DeviceID: d.ID.String(), Platform: d.Platform, Message: m})
	if len(f.sent) > maxKept { // a long-running sandbox must not grow forever
		f.sent = f.sent[len(f.sent)-maxKept:]
	}
	f.mu.Unlock()
	if f.Log != nil {
		f.Log.InfoContext(ctx, "push sent (sandbox)", "device_id", d.ID, "platform", d.Platform, "deep_link", m.DeepLink)
	}
	return nil
}

// Sent returns a copy of what was sent so far.
func (f *Fake) Sent() []Sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Sent(nil), f.sent...)
}
