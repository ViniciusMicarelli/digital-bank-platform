package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// RefusedError is a business refusal (FAILED_PRECONDITION with a reason).
type RefusedError struct{ Reason, Msg string }

func (e *RefusedError) Error() string { return e.Reason + ": " + e.Msg }

func Refuse(reason, msg string) error { return &RefusedError{Reason: reason, Msg: msg} }

// AsRefused unwraps a refusal.
func AsRefused(err error) (*RefusedError, bool) {
	var r *RefusedError
	ok := errors.As(err, &r)
	return r, ok
}

// ReasonFraudSuspected blocks a card whose holder disputed a purchase they
// do not recognize.
const ReasonFraudSuspected = "FRAUD_SUSPECTED"

// DisputeWindow is how long after a purchase it can be disputed.
const DisputeWindow = 90 * 24 * time.Hour

// RefundSource says why money goes back to the customer.
type RefundSource string

const (
	RefundMerchant RefundSource = "MERCHANT"
	RefundDispute  RefundSource = "DISPUTE"
)

type RefundStatus string

const (
	RefundPending   RefundStatus = "PENDING" // the money is on its way (retried)
	RefundCompleted RefundStatus = "COMPLETED"
	RefundFailed    RefundStatus = "FAILED"
)

// Refund gives (part of) a cleared purchase back: to the checking account
// (debit) or as a credit on the invoice (credit).
type Refund struct {
	ID              uuid.UUID
	AuthorizationID uuid.UUID
	AccountID       uuid.UUID
	Function        Function
	MerchantName    string
	Amount          int64
	Source          RefundSource
	Reference       string
	Status          RefundStatus
	FailureReason   string
	CreatedAt       time.Time
}

// Key is the idempotency key of the money movement.
func (r Refund) Key() string { return "card-refund:" + r.ID.String() }

// Refundable is what is left to give back on a purchase, given the amount
// under an open dispute.
func (a Authorization) Refundable(disputed int64) int64 { return max(a.Cleared-a.Refunded-disputed, 0) }

// NewRefund checks a refund against what is left of the purchase.
func NewRefund(a Authorization, amount int64, source RefundSource, reference string, disputed int64, now time.Time) (Refund, error) {
	switch {
	case reference == "":
		return Refund{}, fmt.Errorf("%w: a refund reference is required", ErrInvalidArgument)
	case a.Status != Cleared:
		return Refund{}, Refuse("NOT_CLEARED", "only a cleared purchase can be refunded")
	case amount <= 0:
		return Refund{}, fmt.Errorf("%w: the amount must be positive", ErrInvalidArgument)
	case amount > a.Refundable(disputed):
		return Refund{}, Refuse("REFUND_TOO_LARGE", fmt.Sprintf("at most %d centavos can be refunded", a.Refundable(disputed)))
	}
	return Refund{ID: uuid.Must(uuid.NewV7()), AuthorizationID: a.ID, AccountID: a.AccountID, Function: a.Purchase.Function,
		MerchantName: a.Purchase.MerchantName, Amount: amount, Source: source, Reference: reference, Status: RefundPending, CreatedAt: now}, nil
}

// DisputeReason is why the customer disputes a purchase.
type DisputeReason string

const (
	// DisputeNotRecognized is fraud: the customer did not make the purchase.
	DisputeNotRecognized DisputeReason = "NOT_RECOGNIZED"
	DisputeNotReceived   DisputeReason = "NOT_RECEIVED"
	DisputeDuplicate     DisputeReason = "DUPLICATE"
	DisputeWrongAmount   DisputeReason = "WRONG_AMOUNT"
	DisputeCancelled     DisputeReason = "CANCELLED"
)

var disputeReasons = []DisputeReason{DisputeNotRecognized, DisputeNotReceived, DisputeDuplicate, DisputeWrongAmount, DisputeCancelled}

type DisputeStatus string

const (
	DisputeOpen DisputeStatus = "OPEN"
	DisputeWon  DisputeStatus = "WON"
	DisputeLost DisputeStatus = "LOST"
)

type CaseStage string

const (
	StageNone              CaseStage = ""
	StageChargebackDecided CaseStage = "CHARGEBACK_DECIDED"
	StageRepresentment     CaseStage = "REPRESENTMENT"
	StageArbitration       CaseStage = "ARBITRATION"
	StageFinal             CaseStage = "FINAL"
)

type FinalOutcome string

const (
	OutcomeNone FinalOutcome = ""
	OutcomeWon  FinalOutcome = "WON"
	OutcomeLost FinalOutcome = "LOST"
)

const (
	MaxEvidenceBytesPerFile    = 1 << 20 // 1 MiB
	MaxEvidenceFilesPerDispute = 5       // 5 files
	MaxEvidenceBytesPerDispute = 5 << 20 // 5 MiB
	MaxReasonLength            = 500
)

// Dispute is a customer's chargeback request, decided by an analyst, with
// optional post-chargeback representment and arbitration (DB-49).
type Dispute struct {
	ID                  uuid.UUID
	AuthorizationID     uuid.UUID
	CardID              uuid.UUID
	AccountID           uuid.UUID
	Reason              DisputeReason
	Amount              int64
	Description         string
	Status              DisputeStatus
	DecidedBy           string
	DecisionReason      string
	CreatedAt           time.Time
	DecidedAt           *time.Time
	CaseStage           CaseStage
	FinalOutcome        FinalOutcome
	RepresentmentBy     string
	RepresentmentReason string
	RepresentmentAt     *time.Time
	ArbitrationBy       string
	ArbitrationReason   string
	ArbitratedAt        *time.Time
	FinalDecidedBy      string
	FinalDecisionReason string
	FinalDecidedAt      *time.Time
	Version             int64
	// From the purchase, for display.
	MerchantName string
	PurchasedAt  time.Time
}

func (d Dispute) IsActive() bool {
	return d.Status == DisputeOpen ||
		d.CaseStage == StageChargebackDecided ||
		d.CaseStage == StageRepresentment ||
		d.CaseStage == StageArbitration
}

type DisputeEvidenceInput struct {
	Filename string
	MimeType string
	Content  []byte
}

type DisputeEvidence struct {
	ID         uuid.UUID
	DisputeID  uuid.UUID
	AccountID  uuid.UUID
	Seq        int
	Filename   string
	MimeType   string
	SizeBytes  int64
	SHA256     string
	Content    []byte
	UploadedBy string
	CreatedAt  time.Time
}

type SettlementStatus string

const (
	SettlementPending   SettlementStatus = "PENDING"
	SettlementCompleted SettlementStatus = "COMPLETED"
)

// DisputeSettlement tracks the bank-loss ledger posting on final LOST under Policy 2.
type DisputeSettlement struct {
	ID              uuid.UUID
	DisputeID       uuid.UUID
	AuthorizationID uuid.UUID
	Amount          int64
	Status          SettlementStatus
	LedgerEntryID   string
	FailureReason   string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func (s DisputeSettlement) Key() string { return "card-dispute-loss:" + s.ID.String() }

// NewDispute opens a dispute on a cleared purchase, within the window, for
// at most what was not refunded (all of it by default). open says whether
// the purchase already has an open dispute.
func NewDispute(a Authorization, reason DisputeReason, amount int64, description string, open bool, now time.Time) (Dispute, error) {
	switch {
	case !slices.Contains(disputeReasons, reason):
		return Dispute{}, fmt.Errorf("%w: unknown dispute reason", ErrInvalidArgument)
	case len(description) > 500:
		return Dispute{}, fmt.Errorf("%w: description longer than 500 characters", ErrInvalidArgument)
	case a.Status != Cleared:
		return Dispute{}, Refuse("NOT_CLEARED", "only a cleared purchase can be disputed")
	case now.Sub(a.CreatedAt) > DisputeWindow:
		return Dispute{}, Refuse("DISPUTE_WINDOW_CLOSED", "purchases can be disputed for 90 days")
	case a.Refundable(0) == 0:
		return Dispute{}, Refuse("NOTHING_TO_DISPUTE", "this purchase was fully refunded")
	case open:
		return Dispute{}, Refuse("DISPUTE_ALREADY_OPEN", "this purchase is already being disputed")
	}
	if amount == 0 {
		amount = a.Refundable(0)
	}
	if amount < 0 || amount > a.Refundable(0) {
		return Dispute{}, fmt.Errorf("%w: at most %d centavos can be disputed", ErrInvalidArgument, a.Refundable(0))
	}
	return Dispute{ID: uuid.Must(uuid.NewV7()), AuthorizationID: a.ID, CardID: a.CardID, AccountID: a.AccountID, Reason: reason,
		Amount: amount, Description: strings.TrimSpace(description), Status: DisputeOpen, Version: 1, CreatedAt: now,
		MerchantName: a.Purchase.MerchantName, PurchasedAt: a.CreatedAt}, nil
}

// Decide records the analyst's decision: won refunds the amount, lost needs a reason.
func (d *Dispute) Decide(analyst string, won bool, reason string, now time.Time) error {
	switch {
	case strings.TrimSpace(analyst) == "":
		return fmt.Errorf("%w: analyst_id is required", ErrInvalidArgument)
	case d.Status != DisputeOpen:
		return Refuse("DISPUTE_NOT_OPEN", "this dispute was already decided")
	case !won && strings.TrimSpace(reason) == "":
		return fmt.Errorf("%w: a lost dispute needs a reason", ErrInvalidArgument)
	}
	d.Status, d.DecidedBy, d.DecisionReason, d.DecidedAt = DisputeLost, analyst, strings.TrimSpace(reason), &now
	d.Version++
	if won {
		d.Status = DisputeWon
		d.CaseStage = StageChargebackDecided
	}
	return nil
}

func validateReason(reason string) (string, error) {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return "", fmt.Errorf("%w: reason is required", ErrInvalidArgument)
	}
	if len(trimmed) > MaxReasonLength {
		return "", fmt.Errorf("%w: reason longer than %d characters", ErrInvalidArgument, MaxReasonLength)
	}
	return trimmed, nil
}

// SubmitRepresentment records a merchant challenge against an accepted initial chargeback.
func (d *Dispute) SubmitRepresentment(analyst, reason string, now time.Time) error {
	if strings.TrimSpace(analyst) == "" {
		return fmt.Errorf("%w: analyst_id is required", ErrInvalidArgument)
	}
	r, err := validateReason(reason)
	if err != nil {
		return err
	}
	if d.Status != DisputeWon || d.CaseStage != StageChargebackDecided {
		return Refuse("INVALID_STAGE", "representment requires an accepted chargeback in CHARGEBACK_DECIDED stage")
	}
	d.CaseStage = StageRepresentment
	d.RepresentmentBy = analyst
	d.RepresentmentReason = r
	d.RepresentmentAt = &now
	d.Version++
	return nil
}

// StartArbitration escalates a representment to simulated network arbitration.
func (d *Dispute) StartArbitration(analyst, reason string, now time.Time) error {
	if strings.TrimSpace(analyst) == "" {
		return fmt.Errorf("%w: analyst_id is required", ErrInvalidArgument)
	}
	r, err := validateReason(reason)
	if err != nil {
		return err
	}
	if d.CaseStage != StageRepresentment {
		return Refuse("INVALID_STAGE", "arbitration requires a dispute in REPRESENTMENT stage")
	}
	d.CaseStage = StageArbitration
	d.ArbitrationBy = analyst
	d.ArbitrationReason = r
	d.ArbitratedAt = &now
	d.Version++
	return nil
}

// DecideArbitration records the final network outcome with segregation of duties.
func (d *Dispute) DecideArbitration(analyst string, won bool, reason string, now time.Time) error {
	if strings.TrimSpace(analyst) == "" {
		return fmt.Errorf("%w: analyst_id is required", ErrInvalidArgument)
	}
	r, err := validateReason(reason)
	if err != nil {
		return err
	}
	if d.CaseStage != StageArbitration {
		return Refuse("INVALID_STAGE", "final decision requires a dispute in ARBITRATION stage")
	}
	if analyst == d.DecidedBy || analyst == d.RepresentmentBy || analyst == d.ArbitrationBy {
		return Refuse("SEGREGATION_OF_DUTIES", "final arbitration analyst must differ from the initial decision, representment and arbitration-escalation analysts")
	}
	d.CaseStage = StageFinal
	d.FinalOutcome = OutcomeLost
	if won {
		d.FinalOutcome = OutcomeWon
	}
	d.FinalDecidedBy = analyst
	d.FinalDecisionReason = r
	d.FinalDecidedAt = &now
	d.Version++
	return nil
}

var allowedEvidenceMIME = map[string]string{
	"application/pdf": ".pdf",
	"image/png":       ".png",
	"image/jpeg":      ".jpg",
}

// SanitizeEvidenceFilename normalizes a display filename for safe storage and fingerprinting.
func SanitizeEvidenceFilename(raw string, seq int, mime string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range base {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		ext := allowedEvidenceMIME[mime]
		return fmt.Sprintf("evidence-%d%s", seq, ext)
	}
	if len(cleaned) > 120 {
		cleaned = cleaned[:120]
	}
	return cleaned
}

// ValidateAndBuildEvidence verifies MIME types by content inspection, enforces
// size/count limits, and computes server-side SHA-256 digests.
func ValidateAndBuildEvidence(disputeID, accountID uuid.UUID, analyst string, inputs []DisputeEvidenceInput, existingCount int, existingBytes int64, now time.Time) ([]DisputeEvidence, error) {
	if len(inputs) > MaxEvidenceFilesPerDispute {
		return nil, fmt.Errorf("%w: at most %d evidence files per request", ErrInvalidArgument, MaxEvidenceFilesPerDispute)
	}
	if existingCount+len(inputs) > MaxEvidenceFilesPerDispute {
		return nil, Refuse("EVIDENCE_LIMIT_EXCEEDED", fmt.Sprintf("at most %d evidence files per dispute", MaxEvidenceFilesPerDispute))
	}
	var totalNew int64
	out := make([]DisputeEvidence, 0, len(inputs))
	for i, in := range inputs {
		if len(in.Content) == 0 {
			return nil, fmt.Errorf("%w: evidence[%d] content is empty", ErrInvalidArgument, i)
		}
		if len(in.Content) > MaxEvidenceBytesPerFile {
			return nil, fmt.Errorf("%w: evidence[%d] exceeds 1 MiB limit", ErrInvalidArgument, i)
		}
		totalNew += int64(len(in.Content))
		if existingBytes+totalNew > MaxEvidenceBytesPerDispute {
			return nil, Refuse("EVIDENCE_LIMIT_EXCEEDED", "cumulative evidence size exceeds 5 MiB limit")
		}
		detected := http.DetectContentType(in.Content)
		if _, ok := allowedEvidenceMIME[detected]; !ok {
			return nil, fmt.Errorf("%w: unsupported evidence content type %q", ErrInvalidArgument, detected)
		}
		if declared := strings.ToLower(strings.TrimSpace(in.MimeType)); declared != "" && declared != detected {
			return nil, fmt.Errorf("%w: declared mime_type %q does not match detected %q", ErrInvalidArgument, declared, detected)
		}
		sum := sha256.Sum256(in.Content)
		seq := existingCount + i + 1
		out = append(out, DisputeEvidence{
			ID:         uuid.Must(uuid.NewV7()),
			DisputeID:  disputeID,
			AccountID:  accountID,
			Seq:        seq,
			Filename:   SanitizeEvidenceFilename(in.Filename, seq, detected),
			MimeType:   detected,
			SizeBytes:  int64(len(in.Content)),
			SHA256:     hex.EncodeToString(sum[:]),
			Content:    slices.Clone(in.Content),
			UploadedBy: analyst,
			CreatedAt:  now,
		})
	}
	return out, nil
}
