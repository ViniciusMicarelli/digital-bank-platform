package domain

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrInvalidToken is what a PushSender returns when the provider says the
// token is dead (app uninstalled, token rotated). The device is revoked and
// never tried again.
var ErrInvalidToken = errors.New("push token is no longer valid")

// ErrTokenNotAccepted answers a token another customer still has active. It is
// an invalid argument like any other bad token, so it does not say the token exists.
var ErrTokenNotAccepted = fmt.Errorf("%w: this token cannot be registered", ErrInvalidArgument)

// ErrSecurityAlwaysOn is returned when a customer tries to switch security pushes off.
var ErrSecurityAlwaysOn = fmt.Errorf("%w: security notifications cannot be turned off", ErrInvalidArgument)

// ErrTooManyDevices is returned when a customer has MaxActiveDevices tokens.
var ErrTooManyDevices = errors.New("too many registered devices")

// MaxActiveDevices bounds the active tokens of one customer.
const MaxActiveDevices = 10

type Platform string

const (
	IOS     Platform = "ios"
	Android Platform = "android"
)

// PushGroup is what the customer switches on or off.
type PushGroup string

const (
	GroupTransactions PushGroup = "transactions"
	GroupSecurity     PushGroup = "security"
	GroupBilling      PushGroup = "billing"
)

// PushPreferences: which groups may be pushed.
type PushPreferences struct {
	Transactions, Security, Billing bool
}

// DefaultPushPreferences: everything on.
var DefaultPushPreferences = PushPreferences{Transactions: true, Security: true, Billing: true}

func (p PushPreferences) Allows(g PushGroup) bool {
	switch g {
	case GroupTransactions:
		return p.Transactions
	case GroupSecurity:
		return true // blocks and new devices are always pushed
	case GroupBilling:
		return p.Billing
	}
	return false
}

// GroupOf says which push group a notification belongs to: Pix, transfers and
// card are transactions; credit and boletos are billing; the rest (access,
// profile, account status) is security. A draft may set its own group.
func GroupOf(d Draft) PushGroup {
	if d.Group != "" {
		return d.Group
	}
	switch d.Category {
	case CategoryPix, CategoryTransfer, CategoryCard:
		return GroupTransactions
	case CategoryCredit, CategoryBoleto:
		return GroupBilling
	}
	return GroupSecurity
}

// PushDevice is one app install that can receive pushes.
type PushDevice struct {
	ID         uuid.UUID
	CustomerID string
	Platform   Platform
	Token      string
	SessionID  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	RevokedAt  *time.Time
}

// ParsePlatform accepts ios or android.
func ParsePlatform(s string) (Platform, error) {
	switch p := Platform(strings.ToLower(strings.TrimSpace(s))); p {
	case IOS, Android:
		return p, nil
	}
	return "", fmt.Errorf("%w: platform must be ios or android", ErrInvalidArgument)
}

// ValidateToken checks the shape of a provider token (opaque, no spaces).
func ValidateToken(t string) error {
	if len(t) < 16 || len(t) > 4096 || strings.ContainsAny(t, " \t\r\n") {
		return fmt.Errorf("%w: token must be 16 to 4096 characters without spaces", ErrInvalidArgument)
	}
	return nil
}

// PushMessage is everything a push carries: a generic title and a deep link.
// There is deliberately no body and no free-form field: amounts, CPF, Pix
// keys and names stay in the app, behind the customer's login.
type PushMessage struct {
	Title    string `json:"title"`
	DeepLink string `json:"deep_link"`
}

// PushTitle is the same for every notification.
const PushTitle = "Digital Bank: você tem uma novidade"

// NewPushMessage builds the push for a notification.
func NewPushMessage(n Notification) PushMessage {
	return PushMessage{Title: PushTitle, DeepLink: "digitalbank://notifications/" + n.ID.String()}
}

// Retry policy of a push: MaxPushAttempts tries, with PushBackoff between them.
const (
	MaxPushAttempts = 5
	pushBackoffBase = 30 * time.Second
	pushBackoffMax  = time.Hour
)

// PushBackoff is the wait after the attempt-th failure (1-based): 30s, 1m,
// 2m, 4m, ... up to an hour.
func PushBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := pushBackoffBase
	for i := 1; i < attempt && d < pushBackoffMax; i++ {
		d *= 2
	}
	return min(d, pushBackoffMax)
}

// PushBackoffJitter is PushBackoff with "equal jitter": between half the wait
// and the whole wait, chosen by f in [0, 1). Without it, every push that failed
// in the same provider outage would be retried at the same instant. The wait
// never exceeds PushBackoff, so the cap holds.
func PushBackoffJitter(attempt int, f float64) time.Duration {
	f = min(max(f, 0), 1)
	d := PushBackoff(attempt)
	return d/2 + time.Duration(f*float64(d/2))
}

// RandomJitter is the production source of f for PushBackoffJitter.
func RandomJitter() float64 { return rand.Float64() }

// Codes kept in push_jobs.last_error. Only these are stored: the provider's
// own error text can carry the token, device data or personal data.
const (
	PushErrInvalidToken  = "invalid_token"
	PushErrProvider      = "provider_error"
	PushErrTimeout       = "timeout"
	PushErrCanceled      = "canceled"
	PushErrWorkerStopped = "worker_stopped"
)

// PushErrorCode reduces a send error to one of the fixed codes.
func PushErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrInvalidToken):
		return PushErrInvalidToken
	case errors.Is(err, context.DeadlineExceeded):
		return PushErrTimeout
	case errors.Is(err, context.Canceled):
		return PushErrCanceled
	}
	return PushErrProvider
}

// SafePushError maps any text to a known code ("" stays empty), so nothing
// but a code can reach the database.
func SafePushError(s string) string {
	switch s {
	case "", PushErrInvalidToken, PushErrProvider, PushErrTimeout, PushErrCanceled, PushErrWorkerStopped:
		return s
	}
	return PushErrProvider
}
