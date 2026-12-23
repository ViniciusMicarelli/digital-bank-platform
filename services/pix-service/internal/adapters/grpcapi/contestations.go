package grpcapi

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/common/v1"
	pixv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/pix/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
)

var (
	contestationStatusPB = map[domain.ContestationStatus]pixv1.ContestationStatus{
		domain.ContestationRequested:      pixv1.ContestationStatus_CONTESTATION_STATUS_REQUESTED,
		domain.ContestationBlocked:        pixv1.ContestationStatus_CONTESTATION_STATUS_BLOCKED,
		domain.ContestationAccepting:      pixv1.ContestationStatus_CONTESTATION_STATUS_ACCEPTING,
		domain.ContestationRejecting:      pixv1.ContestationStatus_CONTESTATION_STATUS_REJECTING,
		domain.ContestationExpiring:       pixv1.ContestationStatus_CONTESTATION_STATUS_EXPIRING,
		domain.ContestationReturned:       pixv1.ContestationStatus_CONTESTATION_STATUS_RETURNED,
		domain.ContestationRejected:       pixv1.ContestationStatus_CONTESTATION_STATUS_REJECTED,
		domain.ContestationExpired:        pixv1.ContestationStatus_CONTESTATION_STATUS_EXPIRED,
		domain.ContestationNotRecoverable: pixv1.ContestationStatus_CONTESTATION_STATUS_NOT_RECOVERABLE,
	}
	contestationReasonPB = map[domain.ContestationReason]pixv1.ContestationReason{
		domain.ReasonScam:            pixv1.ContestationReason_CONTESTATION_REASON_SCAM,
		domain.ReasonAccountTakeover: pixv1.ContestationReason_CONTESTATION_REASON_ACCOUNT_TAKEOVER,
	}
	contestationDecisionPB = map[domain.Decision]pixv1.ContestationDecision{
		domain.DecisionAccept: pixv1.ContestationDecision_CONTESTATION_DECISION_ACCEPT,
		domain.DecisionReject: pixv1.ContestationDecision_CONTESTATION_DECISION_REJECT,
		domain.DecisionExpire: pixv1.ContestationDecision_CONTESTATION_DECISION_EXPIRE,
	}
)

func (s *Server) OpenContestation(ctx context.Context, req *pixv1.OpenContestationRequest) (*pixv1.OpenContestationResponse, error) {
	account, err := parseID(req.GetAccountId())
	if err != nil {
		return nil, err
	}
	transfer, err := parseID(req.GetTransferId())
	if err != nil {
		return nil, err
	}
	var reason domain.ContestationReason
	for k, v := range contestationReasonPB {
		if v == req.GetReason() {
			reason = k
		}
	}
	c, err := s.app.OpenContestation(ctx, req.GetIdempotencyKey(), account, transfer, reason, req.GetDescription())
	if err != nil {
		return nil, toStatus(err)
	}
	return &pixv1.OpenContestationResponse{Contestation: s.contestationPB(c)}, nil
}

func (s *Server) GetContestation(ctx context.Context, req *pixv1.GetContestationRequest) (*pixv1.GetContestationResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	c, err := s.app.Contestation(ctx, id)
	if err != nil {
		return nil, toStatus(err)
	}
	if req.GetAccountId() != "" {
		account, err := parseID(req.GetAccountId())
		if err != nil {
			return nil, err
		}
		if c.PayerAccountID != account && c.ReceiverAccountID != account {
			return nil, toStatus(domain.ErrNotFound)
		}
	}
	return &pixv1.GetContestationResponse{Contestation: s.contestationPB(c)}, nil
}

func (s *Server) ListContestations(ctx context.Context, req *pixv1.ListContestationsRequest) (*pixv1.ListContestationsResponse, error) {
	account, err := parseID(req.GetAccountId())
	if err != nil {
		return nil, err
	}
	list, err := s.app.Contestations(ctx, account, req.GetAsReceiver(), int(req.GetLimit()))
	if err != nil {
		return nil, toStatus(err)
	}
	return &pixv1.ListContestationsResponse{Contestations: s.contestationsPB(list)}, nil
}

func (s *Server) ListContestationQueue(ctx context.Context, req *pixv1.ListContestationQueueRequest) (*pixv1.ListContestationQueueResponse, error) {
	var statuses []domain.ContestationStatus
	for _, want := range req.GetStatuses() {
		for k, v := range contestationStatusPB {
			if v == want {
				statuses = append(statuses, k)
			}
		}
	}
	list, err := s.app.ContestationQueue(ctx, statuses, int(req.GetLimit()))
	if err != nil {
		return nil, toStatus(err)
	}
	return &pixv1.ListContestationQueueResponse{Contestations: s.contestationsPB(list)}, nil
}

func (s *Server) DecideContestation(ctx context.Context, req *pixv1.DecideContestationRequest) (*pixv1.DecideContestationResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	var decision domain.Decision
	switch req.GetDecision() {
	case pixv1.ContestationDecision_CONTESTATION_DECISION_ACCEPT:
		decision = domain.DecisionAccept
	case pixv1.ContestationDecision_CONTESTATION_DECISION_REJECT:
		decision = domain.DecisionReject
	default:
		return nil, grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", "decision must be ACCEPT or REJECT")
	}
	if err := s.callerMayDecide(ctx, id); err != nil {
		return nil, err
	}
	c, err := s.app.DecideContestation(ctx, id, decision, req.GetReason(), req.GetDecidedBy(), req.GetApprovedBy())
	if err != nil {
		return nil, toStatus(err)
	}
	return &pixv1.DecideContestationResponse{Contestation: s.contestationPB(c)}, nil
}

// callerMayDecide limits who may decide a contestation. The back office is
// the decision maker: it decides any amount, with the second analyst's
// approval, which the application checks. The gateway only relays decisions
// small enough for one analyst; above the four-eyes threshold they have to go
// through the back office's approvals. With mTLS off (local runs) there is no
// identity to check.
func (s *Server) callerMayDecide(ctx context.Context, id uuid.UUID) error {
	return decideAllowed(ctx, func() (bool, error) {
		c, err := s.app.Contestation(ctx, id)
		if err != nil {
			return false, toStatus(err)
		}
		return c.NeedsSecondAnalyst(s.app.ContestationRules()), nil
	})
}

// decideAllowed is the rule of callerMayDecide; needsSecondAnalyst is only
// asked when the answer depends on it.
func decideAllowed(ctx context.Context, needsSecondAnalyst func() (bool, error)) error {
	caller, ok := mtls.PeerIdentity(ctx)
	if !ok {
		return nil
	}
	switch caller {
	case "backoffice-service":
		return nil
	case "api-gateway":
		big, err := needsSecondAnalyst()
		if err != nil || !big {
			return err
		}
	}
	return grpcserver.Error(codes.PermissionDenied, "CALLER_NOT_ALLOWED", caller+" may not decide this contestation")
}

func (s *Server) contestationsPB(list []domain.Contestation) []*pixv1.Contestation {
	out := make([]*pixv1.Contestation, 0, len(list))
	for _, c := range list {
		out = append(out, s.contestationPB(c))
	}
	return out
}

func (s *Server) contestationPB(c domain.Contestation) *pixv1.Contestation {
	brl := func(minor int64) *commonv1.Money { return &commonv1.Money{MinorUnits: minor, Currency: "BRL"} }
	out := &pixv1.Contestation{
		Id: c.ID.String(), TransferId: c.TransferID.String(), EndToEndId: c.EndToEndID,
		PayerAccountId: c.PayerAccountID.String(), Amount: brl(c.Amount),
		Reason: contestationReasonPB[c.Reason], Description: c.Description,
		Status:  contestationStatusPB[c.Status],
		Blocked: brl(c.BlockedAmount), Unrecoverable: brl(c.UnrecoverableAmount), Returned: brl(c.ReturnedAmount),
		Decision: contestationDecisionPB[c.Decision], DecisionReason: c.DecisionReason,
		DecidedBy: c.DecidedBy, ApprovedBy: c.ApprovedBy,
		CreatedAt: timestamppb.New(c.CreatedAt), UpdatedAt: timestamppb.New(c.UpdatedAt),
		NeedsSecondAnalyst: c.NeedsSecondAnalyst(s.app.ContestationRules()),
	}
	if c.ReceiverAccountID != uuid.Nil {
		out.ReceiverAccountId = c.ReceiverAccountID.String()
	}
	if !c.AnalysisDeadlineAt.IsZero() {
		out.AnalysisDeadlineAt = timestamppb.New(c.AnalysisDeadlineAt)
	}
	if !c.DecidedAt.IsZero() {
		out.DecidedAt = timestamppb.New(c.DecidedAt)
	}
	return out
}
