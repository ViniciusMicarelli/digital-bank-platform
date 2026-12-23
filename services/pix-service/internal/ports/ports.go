// Package ports declares the Pix service's dependencies.
package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
)

type Store interface {
	ScheduleStore
	ContestationStore

	// InsertKey stores k if the value is free and the account has room.
	InsertKey(ctx context.Context, k domain.Key, event outbox.Message) error
	DeleteKey(ctx context.Context, account, keyID uuid.UUID, event func(domain.Key) (outbox.Message, error)) error
	Keys(ctx context.Context, account uuid.UUID) ([]domain.Key, error)
	KeyByValue(ctx context.Context, value string) (domain.Key, error)

	// CreateTransfer inserts t unless its idempotency key (or E2E id) exists;
	// then it returns the stored transfer and its fingerprint.
	CreateTransfer(ctx context.Context, t domain.Transfer) (existing *domain.Transfer, fingerprint []byte, err error)
	// CreateRefund locks the original transfer, runs check on it, inserts the
	// refund and reserves its amount, atomically.
	CreateRefund(ctx context.Context, refund domain.Transfer, check func(original domain.Transfer) error) (existing *domain.Transfer, fingerprint []byte, err error)

	InsertQRCode(ctx context.Context, q domain.QRCode) error
	QRCode(ctx context.Context, txid string) (domain.QRCode, error)
	// ClaimQRCode reserves a charge for a transfer (domain.ErrQRUnavailable if taken or expired).
	ClaimQRCode(ctx context.Context, txid string, transfer uuid.UUID) error
	Transfer(ctx context.Context, id uuid.UUID) (domain.Transfer, error)
	TransferByKey(ctx context.Context, idempotencyKey string) (domain.Transfer, error)
	// Transfers lists an account's transfers, newest first, before the cursor
	// (zero values: from the newest). direction "" means both.
	Transfers(ctx context.Context, account uuid.UUID, direction domain.Direction, beforeAt time.Time, beforeID uuid.UUID, limit int) ([]domain.Transfer, error)
	Acquire(ctx context.Context, id uuid.UUID, d time.Duration) (domain.Transfer, bool, error)
	Release(ctx context.Context, id uuid.UUID) error
	SaveTransfer(ctx context.Context, t domain.Transfer, events ...outbox.Message) error
	// CompleteInternal saves a completed same-bank transfer and inserts the
	// receiver's incoming record, in one transaction (idempotent).
	CompleteInternal(ctx context.Context, t, incoming domain.Transfer, events ...outbox.Message) error
	Unfinished(ctx context.Context, before time.Time, limit int) ([]uuid.UUID, error)

	// Contacts: favorites first, then recent receivers, at most limit.
	Contacts(ctx context.Context, account uuid.UUID, limit int) ([]domain.Contact, error)
	// SaveFavorite upserts a favorite; a refusal (TOO_MANY_FAVORITES) past the maximum.
	SaveFavorite(ctx context.Context, account uuid.UUID, c domain.Contact) error
	RemoveFavorite(ctx context.Context, account uuid.UUID, key string) error
}

// ScheduleRun records one execution of a schedule.
type ScheduleRun struct {
	Occurrence int
	Date       time.Time
	TransferID uuid.UUID
	Status     string // the transfer status, or FAILED / MANDATE_REVOKED
	Reason     string
}

// Schedules and Pix Automático mandates.
type ScheduleStore interface {
	// InsertSchedule stores s unless its idempotency key exists; then it returns the stored one.
	InsertSchedule(ctx context.Context, s domain.Schedule) (*domain.Schedule, error)
	Schedule(ctx context.Context, id uuid.UUID) (domain.Schedule, error)
	Schedules(ctx context.Context, account uuid.UUID) ([]domain.Schedule, error)
	SaveScheduleStatus(ctx context.Context, s domain.Schedule) error
	// ProcessDueSchedules locks each due schedule (FOR UPDATE SKIP LOCKED, so
	// replicas never run the same one), calls run, then stores the run record
	// and the schedule's new state in the same transaction.
	ProcessDueSchedules(ctx context.Context, today time.Time, limit int, run func(*domain.Schedule) (ScheduleRun, error)) (int, error)
	ScheduleRuns(ctx context.Context, id uuid.UUID) ([]ScheduleRun, error)

	InsertMandate(ctx context.Context, m domain.Mandate) error
	Mandate(ctx context.Context, id uuid.UUID) (domain.Mandate, error)
	MandatesByAccount(ctx context.Context, account uuid.UUID) ([]domain.Mandate, error)
	// UpdateMandate locks the mandate, applies change and saves it; when it
	// ends REVOKED, the mandate's pending charges are cancelled too.
	UpdateMandate(ctx context.Context, id uuid.UUID, change func(*domain.Mandate) error) (domain.Mandate, error)
	// ChargeMandate locks the mandate, lets charge validate it and build the
	// schedule, and stores both. A retried charge (same schedule key)
	// returns the stored schedule without charging again.
	ChargeMandate(ctx context.Context, id uuid.UUID, scheduleKey string, charge func(*domain.Mandate) (domain.Schedule, error)) (domain.Schedule, error)
}

// Holder is the owner of one of our accounts.
type Holder struct {
	Name     string
	Document string
	Active   bool
	// CustomerID owns the account (uuid.Nil when unknown): the monthly
	// contestation limit counts the customer, not each account.
	CustomerID uuid.UUID
}

type Accounts interface {
	Holder(ctx context.Context, account uuid.UUID) (Holder, error)
}

// TxResult is the outcome of a transaction-service call.
type TxResult struct {
	ID            uuid.UUID
	Status        string // PENDING, RESERVED, COMPLETED, COMPENSATING, FAILED
	FailureReason string
	// Amount is what the transaction ended up moving or holding (a MED block
	// holds only what was available).
	Amount money.Money
}

type Transactions interface {
	Transfer(ctx context.Context, key string, from, to uuid.UUID, amount money.Money, description string, metadata map[string]string) (TxResult, error)
	ReserveOutgoing(ctx context.Context, key string, from uuid.UUID, amount money.Money, description string, metadata map[string]string) (TxResult, error)
	Complete(ctx context.Context, id uuid.UUID) (TxResult, error)
	Compensate(ctx context.Context, id uuid.UUID, reason string) (TxResult, error)
	// BlockForMED holds what the receiver still has available, up to amount,
	// for a contested Pix; capture it to return it to the payer.
	BlockForMED(ctx context.Context, key string, receiver, payer uuid.UUID, amount money.Money, description string, metadata map[string]string) (TxResult, error)
	CreditIncoming(ctx context.Context, key string, to uuid.UUID, amount money.Money, description string, metadata map[string]string) (TxResult, error)
}

// Directory is the Central Bank's key directory (DICT) for keys held at other banks.
type Directory interface {
	Lookup(ctx context.Context, key string) (domain.Party, error)
}

// SPI is the Central Bank's settlement system. Send is idempotent on the E2E id
// and returns *domain.RejectedError when the receiving bank refuses.
type SPI interface {
	Send(ctx context.Context, endToEndID string, receiver domain.Party, key string, amount money.Money) error
}

// JWK is a public key in RFC 7517 form.
type JWK struct{ Kid, Kty, Crv, X, Alg string }

// QRFetcher retrieves the signed payload of a dynamic QR code from the
// receiver's bank (location is the URL without scheme), together with that
// bank's public keys.
type QRFetcher interface {
	Fetch(ctx context.Context, location string) (jws string, keys []JWK, err error)
}

// MED is the simulated counterpart of the Central Bank's refund mechanism for
// a receiver at ANOTHER bank: it blocks (part of) a Pix there. Block is
// idempotent on the end-to-end id.
type MED interface {
	Block(ctx context.Context, endToEndID string, amount money.Money) (blocked money.Money, err error)
}

// ContestationEffects are the writes that must commit with a contestation's
// new state, atomically.
type ContestationEffects struct {
	Events []outbox.Message
	// ReleaseReserved gives room back on the receiver's incoming Pix
	// (refunded_amount decreases).
	ReleaseReserved int64
	// Return is the completed refund of the blocked money (and the payer's
	// incoming record), for a receiver that is our customer.
	Return, ReturnMirror *domain.Transfer
}

type ContestationStore interface {
	// CreateContestation checks the idempotency key, the monthly limit and the
	// one-active-per-Pix rule under a lock on the payer, reserves room on the
	// receiver's incoming Pix and inserts c, atomically. A known key returns
	// the stored contestation and its fingerprint.
	CreateContestation(ctx context.Context, c domain.Contestation, rules domain.ContestationRules, now time.Time, event outbox.Message) (existing *domain.Contestation, fingerprint []byte, err error)
	ContestationByKey(ctx context.Context, key string) (domain.Contestation, []byte, error)
	Contestation(ctx context.Context, id uuid.UUID) (domain.Contestation, error)
	// UpdateContestation locks the row, lets change decide the next state and
	// its effects, and stores both in one transaction.
	UpdateContestation(ctx context.Context, id uuid.UUID, change func(c *domain.Contestation) (ContestationEffects, error)) (domain.Contestation, error)
	// ContestationsFor lists a payer's (receiver false) or a receiver's
	// contestations, newest first.
	ContestationsFor(ctx context.Context, account uuid.UUID, receiver bool, limit int) ([]domain.Contestation, error)
	// ContestationQueue lists contestations in the given statuses, oldest first.
	ContestationQueue(ctx context.Context, statuses []domain.ContestationStatus, limit int) ([]domain.Contestation, error)
	// UnfinishedContestations returns those with an effect waiting (not
	// touched since before) or whose analysis deadline has passed, least
	// recently attempted first. One that failed is not offered again until
	// base * 2^attempts (at most max) has passed since its last attempt, and
	// one parked for manual review never is.
	UnfinishedContestations(ctx context.Context, before, now time.Time, base, max time.Duration, limit int) ([]uuid.UUID, error)
	// RecordContestationAttempt counts a failed attempt to finish id and
	// returns how many in a row have failed.
	RecordContestationAttempt(ctx context.Context, id uuid.UUID, now time.Time) (int, error)
	// MonthlyContestationCount is how many contestations the payer opened since
	// monthStart: the customer's (all their accounts share one limit) and, for
	// rows that still have no customer, the account's.
	MonthlyContestationCount(ctx context.Context, account, customer uuid.UUID, monthStart time.Time) (int, error)
	// ContestationAccountsWithoutCustomer lists, in id order, up to limit payer
	// accounts after the cursor that have contestations with no
	// payer_customer_id yet (uuid.Nil starts from the beginning).
	ContestationAccountsWithoutCustomer(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error)
	// SetContestationCustomer fills payer_customer_id of the account's
	// contestations that lack it, in batches, and returns how many it filled.
	SetContestationCustomer(ctx context.Context, account, customer uuid.UUID, batch int) (int, error)
	// ContestationBacklog counts the contestations parked for manual review and
	// the undecided BLOCKED ones whose analysis deadline is within `within`.
	ContestationBacklog(ctx context.Context, now time.Time, within time.Duration) (manualReview, nearDeadline int, err error)
	// LockContestation serializes everything that decides or settles one
	// contestation across instances (a database advisory lock held until the
	// returned release is called). It waits up to wait for the holder; wait <= 0
	// means do not wait. A holder that does not leave in time is domain.ErrBusy.
	LockContestation(ctx context.Context, id uuid.UUID, wait time.Duration) (release func(), err error)
	// ParkContestation takes id out of the recovery scan until a person looks at it.
	ParkContestation(ctx context.Context, id uuid.UUID, now time.Time, reason string) error
}

// ContestationApproval is a four-eyes approval granted for a decision.
type ContestationApproval struct {
	RequestedBy string // the analyst who proposed the decision
	ApprovedBy  string // the different analyst who approved it
}

// Approvals checks, at its source (the back office), that a second analyst
// really approved a decision: the names that arrive in a request are not proof.
type Approvals interface {
	// ContestationApproval returns the approved request to decide the
	// contestation as d, or domain.ErrApprovalRequired when there is none.
	ContestationApproval(ctx context.Context, contestation uuid.UUID, d domain.Decision) (ContestationApproval, error)
}
