package domain

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Fraud contestation of a sent Pix with a precautionary block: a SIMULATION of
// the Central Bank's MED. The deadlines, the monthly limit and the four-eyes
// threshold below are configurable defaults of this project, not the official
// rules.

type ContestationStatus string

const (
	// ContestationRequested: the intent is recorded, the block has not been confirmed.
	ContestationRequested ContestationStatus = "REQUESTED"
	// ContestationBlocked: money is held on the receiver; waiting for the analysis.
	ContestationBlocked ContestationStatus = "BLOCKED"
	// The *ING states are a decision whose side effect is not finished yet. A
	// recovery worker completes them, so a crash leaves no orphan hold.
	ContestationAccepting ContestationStatus = "ACCEPTING"
	ContestationRejecting ContestationStatus = "REJECTING"
	ContestationExpiring  ContestationStatus = "EXPIRING"

	ContestationReturned       ContestationStatus = "RETURNED"
	ContestationRejected       ContestationStatus = "REJECTED"
	ContestationExpired        ContestationStatus = "EXPIRED"
	ContestationNotRecoverable ContestationStatus = "NOT_RECOVERABLE"
)

// Terminal reports whether nothing else can happen to the contestation.
func (s ContestationStatus) Terminal() bool {
	switch s {
	case ContestationReturned, ContestationRejected, ContestationExpired, ContestationNotRecoverable:
		return true
	}
	return false
}

type ContestationReason string

const (
	ReasonScam            ContestationReason = "SCAM"             // golpe
	ReasonAccountTakeover ContestationReason = "ACCOUNT_TAKEOVER" // conta invadida
)

type Decision string

const (
	DecisionAccept Decision = "ACCEPT"
	DecisionReject Decision = "REJECT"
	DecisionExpire Decision = "EXPIRE"
)

var (
	ErrNotContestable      = errors.New("pix cannot be contested")
	ErrContestationWindow  = errors.New("contestation window is closed")
	ErrContestationActive  = errors.New("pix already has an active contestation")
	ErrContestationLimit   = errors.New("monthly contestation limit reached")
	ErrContestationDecided = errors.New("contestation was already decided differently")
	ErrContestationExpired = errors.New("contestation analysis deadline has passed")
	ErrContestationState   = errors.New("contestation is not waiting for a decision")
	ErrSameAnalyst         = errors.New("the second analyst must be a different person")
	// ErrContestationRejected: the analysts already reviewed this Pix and
	// found no fraud. Only an expired contestation (nobody analysed it) or the
	// passing of ContestationRules.RejectCooldown lets it be contested again.
	ErrContestationRejected = errors.New("this Pix contestation was already rejected")
	// ErrApprovalRequired: a decision above the four-eyes threshold needs an
	// approval granted by a second analyst, checked at the source.
	ErrApprovalRequired = errors.New("a valid second-analyst approval is required")
)

// Rules are the configurable parameters of the simulation.
type ContestationRules struct {
	OpenWindow     time.Duration // how long after the Pix it may be contested
	AnalysisWindow time.Duration // how long the block waits for a decision
	MonthlyLimit   int           // contestations a payer may open per calendar month
	FourEyesAbove  int64         // minor units: above this a second analyst must approve
	// RejectCooldown is how long after a rejection the same Pix may be
	// contested again. Zero (the default): never, a rejection is final. An
	// expired contestation can always be followed by another.
	RejectCooldown time.Duration
}

// DefaultContestationRules mirror the figures of the phase brief: 80 days to
// open, 7 days to analyse, 5 per month, four-eyes above R$ 10.000,00.
func DefaultContestationRules() ContestationRules {
	return ContestationRules{
		OpenWindow: 80 * 24 * time.Hour, AnalysisWindow: 7 * 24 * time.Hour,
		MonthlyLimit: 5, FourEyesAbove: 1_000_000,
	}
}

type Contestation struct {
	ID                  uuid.UUID
	IdempotencyKey      string
	TransferID          uuid.UUID
	EndToEndID          string
	PayerAccountID      uuid.UUID
	PayerCustomerID     uuid.UUID // Nil: unknown; the monthly limit then counts the account
	ReceiverAccountID   uuid.UUID // Nil: receiver at another bank
	IncomingTransferID  uuid.UUID
	Amount              int64
	Reason              ContestationReason
	Description         string
	Status              ContestationStatus
	ReservedAmount      int64 // room reserved on the receiver's incoming Pix for the block
	BlockedAmount       int64
	UnrecoverableAmount int64
	ReturnedAmount      int64
	BlockTransactionID  uuid.UUID
	ReturnTransferID    uuid.UUID
	AnalysisDeadlineAt  time.Time
	Decision            Decision
	DecisionReason      string
	DecidedBy           string
	ApprovedBy          string
	DecidedAt           time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// NewContestation validates the request against a completed outgoing Pix
// the payer sent.
func NewContestation(idemKey string, transfer Transfer, reason ContestationReason, description string, rules ContestationRules, now time.Time) (Contestation, error) {
	switch {
	case idemKey == "":
		return Contestation{}, fmt.Errorf("%w: idempotency key is required", ErrInvalidArgument)
	case transfer.Direction != Outgoing || transfer.Status != StatusCompleted:
		return Contestation{}, fmt.Errorf("%w: only a completed Pix you sent can be contested", ErrNotContestable)
	case transfer.RefundOf != uuid.Nil:
		return Contestation{}, fmt.Errorf("%w: a refund cannot be contested", ErrNotContestable)
	case reason != ReasonScam && reason != ReasonAccountTakeover:
		return Contestation{}, fmt.Errorf("%w: reason must be SCAM or ACCOUNT_TAKEOVER", ErrInvalidArgument)
	case len([]rune(description)) > 280:
		return Contestation{}, fmt.Errorf("%w: description longer than 280 characters", ErrInvalidArgument)
	case now.Sub(transfer.CreatedAt) > rules.OpenWindow:
		return Contestation{}, fmt.Errorf("%w: the Pix is older than %d days", ErrContestationWindow, int(rules.OpenWindow.Hours()/24))
	}
	c := Contestation{
		ID: uuid.Must(uuid.NewV7()), IdempotencyKey: idemKey, TransferID: transfer.ID,
		EndToEndID: transfer.EndToEndID, PayerAccountID: transfer.AccountID,
		ReceiverAccountID: transfer.InternalAccountID, Amount: transfer.Amount.Minor(),
		Reason: reason, Description: description, Status: ContestationRequested,
	}
	return c, nil
}

// Fingerprint identifies the request for idempotency checks.
func (c Contestation) Fingerprint() []byte {
	h := sha256.New()
	h.Write(c.PayerAccountID[:])
	h.Write(c.TransferID[:])
	h.Write([]byte(c.Reason))
	h.Write([]byte{0})
	h.Write([]byte(c.Description))
	_ = binary.Write(h, binary.BigEndian, c.Amount)
	return h.Sum(nil)
}

// Internal reports whether the receiver is a customer of this bank.
func (c Contestation) Internal() bool { return c.ReceiverAccountID != uuid.Nil }

// NeedsSecondAnalyst: big amounts are decided by two different analysts.
func (c Contestation) NeedsSecondAnalyst(rules ContestationRules) bool {
	return c.Amount > rules.FourEyesAbove
}

// Blocked records the outcome of the precautionary block: held is what could
// be blocked (0: nothing was left to block, the whole amount is
// non-recoverable and the contestation ends).
func (c *Contestation) Blocked(held int64, rules ContestationRules, now time.Time) error {
	if c.Status != ContestationRequested {
		return fmt.Errorf("%w: status %s", ErrContestationState, c.Status)
	}
	if held < 0 || held > c.Amount {
		return fmt.Errorf("%w: blocked %d of %d", ErrInvalidArgument, held, c.Amount)
	}
	c.BlockedAmount, c.UnrecoverableAmount = held, c.Amount-held
	if held == 0 {
		c.Status = ContestationNotRecoverable
		return nil
	}
	c.Status = ContestationBlocked
	c.AnalysisDeadlineAt = now.Add(rules.AnalysisWindow)
	return nil
}

// Decide records an analyst's decision. It is idempotent: repeating the same
// decision is a no-op, a different one after the first fails. A decision at or
// after the deadline is refused: expiry always wins, so the outcome never
// depends on who got there first.
func (c *Contestation) Decide(d Decision, reason, by, approvedBy string, rules ContestationRules, now time.Time) error {
	if d != DecisionAccept && d != DecisionReject {
		return fmt.Errorf("%w: decision must be ACCEPT or REJECT", ErrInvalidArgument)
	}
	if c.Decision == DecisionExpire {
		return ErrContestationExpired
	}
	if c.Decision != "" {
		if c.Decision == d {
			return nil
		}
		return ErrContestationDecided
	}
	if c.Status != ContestationBlocked {
		return fmt.Errorf("%w: status %s", ErrContestationState, c.Status)
	}
	if !now.Before(c.AnalysisDeadlineAt) {
		return ErrContestationExpired
	}
	switch {
	case by == "":
		return fmt.Errorf("%w: analyst is required", ErrInvalidArgument)
	case d == DecisionReject && reason == "":
		return fmt.Errorf("%w: a reason is required to reject", ErrInvalidArgument)
	case len([]rune(reason)) > 280:
		return fmt.Errorf("%w: reason longer than 280 characters", ErrInvalidArgument)
	case c.NeedsSecondAnalyst(rules) && approvedBy == "":
		return fmt.Errorf("%w: amounts above the threshold need a second analyst", ErrSameAnalyst)
	case approvedBy != "" && approvedBy == by:
		return ErrSameAnalyst
	}
	c.Decision, c.DecisionReason, c.DecidedBy, c.ApprovedBy, c.DecidedAt = d, reason, by, approvedBy, now
	c.Status = ContestationAccepting
	if d == DecisionReject {
		c.Status = ContestationRejecting
	}
	return nil
}

// Expire starts the release of a block nobody decided in time. Before the
// deadline it does nothing.
func (c *Contestation) Expire(now time.Time) (bool, error) {
	if c.Decision == DecisionExpire {
		return true, nil
	}
	if c.Status != ContestationBlocked || c.Decision != "" {
		return false, nil
	}
	if now.Before(c.AnalysisDeadlineAt) {
		return false, nil
	}
	c.Decision, c.DecisionReason, c.DecidedAt = DecisionExpire, "ANALYSIS_DEADLINE", now
	c.Status = ContestationExpiring
	return true, nil
}

// Settled closes a decision once its money movement is done.
func (c *Contestation) Settled() error {
	switch c.Status {
	case ContestationAccepting:
		c.Status, c.ReturnedAmount = ContestationReturned, c.BlockedAmount
	case ContestationRejecting:
		c.Status = ContestationRejected
	case ContestationExpiring:
		c.Status = ContestationExpired
	default:
		return fmt.Errorf("%w: status %s", ErrContestationState, c.Status)
	}
	return nil
}

// Pending reports a decision waiting for its side effect.
func (c Contestation) Pending() bool {
	switch c.Status {
	case ContestationRequested, ContestationAccepting, ContestationRejecting, ContestationExpiring:
		return true
	}
	return false
}
