// Package grpcapi exposes cards over gRPC (bank.card.v1).
package grpcapi

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	cardv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/card/v1"
	commonv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/common/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/card-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/card-service/internal/domain"
)

type Server struct {
	cardv1.UnimplementedCardServiceServer
	app *application.Service
}

func NewServer(app *application.Service) *Server { return &Server{app: app} }

var kinds = map[cardv1.CardKind]domain.Kind{cardv1.CardKind_CARD_KIND_PHYSICAL: domain.Physical, cardv1.CardKind_CARD_KIND_VIRTUAL: domain.Virtual,
	cardv1.CardKind_CARD_KIND_TEMPORARY: domain.Temporary}

var channels = map[cardv1.Channel]domain.Channel{
	cardv1.Channel_CHANNEL_ONLINE: domain.Online, cardv1.Channel_CHANNEL_CHIP: domain.Chip, cardv1.Channel_CHANNEL_CONTACTLESS: domain.Contactless,
}

func parseID(v string) (uuid.UUID, error) {
	id, err := uuid.Parse(v)
	if err != nil {
		return uuid.Nil, grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", "ids must be UUIDs")
	}
	return id, nil
}

func cardPB(c domain.Card) *cardv1.Card {
	out := &cardv1.Card{
		Id: c.ID.String(), AccountId: c.AccountID.String(), StatusReason: c.StatusReason, Last4: c.Last4,
		ExpiryMonth: int32(c.ExpiryMonth), ExpiryYear: int32(c.ExpiryYear), HolderName: c.HolderName,
		Controls:  &cardv1.Controls{Online: c.Controls.Online, International: c.Controls.International, Contactless: c.Controls.Contactless, Frozen: c.Controls.Frozen},
		CreatedAt: timestamppb.New(c.CreatedAt),
		ValidUntil: func() *timestamppb.Timestamp {
			if c.ValidUntil == nil {
				return nil
			}
			return timestamppb.New(*c.ValidUntil)
		}(),
		Status: map[domain.Status]cardv1.CardStatus{
			domain.Active: cardv1.CardStatus_CARD_STATUS_ACTIVE, domain.Blocked: cardv1.CardStatus_CARD_STATUS_BLOCKED,
			domain.Cancelled: cardv1.CardStatus_CARD_STATUS_CANCELLED,
		}[c.Status],
	}
	for k, v := range kinds {
		if v == c.Kind {
			out.Kind = k
		}
	}
	return out
}

func authPB(a domain.Authorization) *cardv1.Authorization {
	st := map[domain.AuthStatus]cardv1.AuthorizationStatus{
		domain.Approved: cardv1.AuthorizationStatus_AUTHORIZATION_STATUS_APPROVED,
		domain.Declined: cardv1.AuthorizationStatus_AUTHORIZATION_STATUS_DECLINED,
		// Still being cleaned up: the network has already been told "declined".
		domain.PendingReversal: cardv1.AuthorizationStatus_AUTHORIZATION_STATUS_DECLINED,
		domain.Cleared:         cardv1.AuthorizationStatus_AUTHORIZATION_STATUS_CLEARED,
		domain.Reversed:        cardv1.AuthorizationStatus_AUTHORIZATION_STATUS_REVERSED,
	}[a.Status]
	out := &cardv1.Authorization{
		Id: a.ID.String(), NetworkReference: a.NetworkReference, Status: st, ResponseCode: a.Code, Reason: a.Reason,
		Amount:        &commonv1.Money{MinorUnits: a.Purchase.Amount.Minor(), Currency: string(a.Purchase.Amount.Currency())},
		ClearedAmount: &commonv1.Money{MinorUnits: a.Cleared, Currency: string(a.Purchase.Amount.Currency())},
		MerchantName:  a.Purchase.MerchantName, Mcc: a.Purchase.MCC, Country: a.Purchase.Country,
		CreatedAt: timestamppb.New(a.CreatedAt), Function: cardv1.Function_FUNCTION_DEBIT,
	}
	if a.Purchase.Function == domain.Credit {
		out.Function = cardv1.Function_FUNCTION_CREDIT
	}
	if a.CardID != uuid.Nil {
		out.CardId = a.CardID.String()
	}
	if a.TokenID != uuid.Nil {
		out.TokenId = a.TokenID.String()
	}
	for k, v := range channels {
		if v == a.Purchase.Channel {
			out.Channel = k
		}
	}
	out.RefundedAmount = brl(a.Refunded)
	out.Installments = int32(max(a.Purchase.Installments, 1)) //nolint:gosec // 1..12
	return out
}

func brl(minor int64) *commonv1.Money { return &commonv1.Money{MinorUnits: minor, Currency: "BRL"} }

var (
	disputeReasons = map[cardv1.DisputeReason]domain.DisputeReason{
		cardv1.DisputeReason_DISPUTE_REASON_NOT_RECOGNIZED: domain.DisputeNotRecognized,
		cardv1.DisputeReason_DISPUTE_REASON_NOT_RECEIVED:   domain.DisputeNotReceived,
		cardv1.DisputeReason_DISPUTE_REASON_DUPLICATE:      domain.DisputeDuplicate,
		cardv1.DisputeReason_DISPUTE_REASON_WRONG_AMOUNT:   domain.DisputeWrongAmount,
		cardv1.DisputeReason_DISPUTE_REASON_CANCELLED:      domain.DisputeCancelled,
	}
	disputeStatuses = map[cardv1.DisputeStatus]domain.DisputeStatus{
		cardv1.DisputeStatus_DISPUTE_STATUS_OPEN: domain.DisputeOpen,
		cardv1.DisputeStatus_DISPUTE_STATUS_WON:  domain.DisputeWon,
		cardv1.DisputeStatus_DISPUTE_STATUS_LOST: domain.DisputeLost,
	}
	disputeStages = map[cardv1.DisputeCaseStage]domain.CaseStage{
		cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_CHARGEBACK_DECIDED: domain.StageChargebackDecided,
		cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_REPRESENTMENT:      domain.StageRepresentment,
		cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_ARBITRATION:        domain.StageArbitration,
		cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_FINAL:              domain.StageFinal,
	}
	disputeOutcomes = map[cardv1.DisputeFinalOutcome]domain.FinalOutcome{
		cardv1.DisputeFinalOutcome_DISPUTE_FINAL_OUTCOME_WON:  domain.OutcomeWon,
		cardv1.DisputeFinalOutcome_DISPUTE_FINAL_OUTCOME_LOST: domain.OutcomeLost,
	}
)

func disputePB(d domain.Dispute) *cardv1.Dispute {
	out := &cardv1.Dispute{Id: d.ID.String(), AuthorizationId: d.AuthorizationID.String(), CardId: d.CardID.String(),
		AccountId: d.AccountID.String(), Amount: brl(d.Amount), Description: d.Description, DecidedBy: d.DecidedBy,
		DecisionReason: d.DecisionReason, CreatedAt: timestamppb.New(d.CreatedAt), MerchantName: d.MerchantName,
		PurchasedAt: timestamppb.New(d.PurchasedAt), RepresentmentBy: d.RepresentmentBy,
		RepresentmentReason: d.RepresentmentReason, ArbitrationBy: d.ArbitrationBy,
		ArbitrationReason: d.ArbitrationReason, FinalDecidedBy: d.FinalDecidedBy,
		FinalDecisionReason: d.FinalDecisionReason, Version: d.Version}
	for k, v := range disputeReasons {
		if v == d.Reason {
			out.Reason = k
		}
	}
	for k, v := range disputeStatuses {
		if v == d.Status {
			out.Status = k
		}
	}
	for k, v := range disputeStages {
		if v == d.CaseStage {
			out.CaseStage = k
		}
	}
	for k, v := range disputeOutcomes {
		if v == d.FinalOutcome {
			out.FinalOutcome = k
		}
	}
	if d.DecidedAt != nil {
		out.DecidedAt = timestamppb.New(*d.DecidedAt)
	}
	if d.RepresentmentAt != nil {
		out.RepresentmentAt = timestamppb.New(*d.RepresentmentAt)
	}
	if d.ArbitratedAt != nil {
		out.ArbitratedAt = timestamppb.New(*d.ArbitratedAt)
	}
	if d.FinalDecidedAt != nil {
		out.FinalDecidedAt = timestamppb.New(*d.FinalDecidedAt)
	}
	return out
}

func evidencePB(e domain.DisputeEvidence) *cardv1.DisputeEvidence {
	return &cardv1.DisputeEvidence{
		Id:         e.ID.String(),
		DisputeId:  e.DisputeID.String(),
		Filename:   e.Filename,
		MimeType:   e.MimeType,
		SizeBytes:  e.SizeBytes,
		Sha256:     e.SHA256,
		UploadedBy: e.UploadedBy,
		CreatedAt:  timestamppb.New(e.CreatedAt),
	}
}

func refundPB(r domain.Refund) *cardv1.Refund {
	return &cardv1.Refund{Id: r.ID.String(), AuthorizationId: r.AuthorizationID.String(), Amount: brl(r.Amount),
		Source: string(r.Source), Status: string(r.Status), FailureReason: r.FailureReason, CreatedAt: timestamppb.New(r.CreatedAt)}
}

func positive(m *commonv1.Money, optional bool) (int64, error) {
	if m == nil && optional {
		return 0, nil
	}
	if m.GetCurrency() != "BRL" || m.GetMinorUnits() <= 0 {
		return 0, grpcserver.Error(codes.InvalidArgument, "INVALID_AMOUNT", "amount must be a positive BRL value")
	}
	return m.GetMinorUnits(), nil
}

func (s *Server) Refund(ctx context.Context, req *cardv1.RefundRequest) (*cardv1.RefundResponse, error) {
	id, err := parseID(req.GetAuthorizationId())
	if err != nil {
		return nil, err
	}
	amount, err := positive(req.GetAmount(), false)
	if err != nil {
		return nil, err
	}
	r, err := s.app.Refund(ctx, id, req.GetRefundReference(), amount)
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.RefundResponse{Refund: refundPB(r)}, nil
}

func (s *Server) ListAuthorizations(ctx context.Context, req *cardv1.ListAuthorizationsRequest) (*cardv1.ListAuthorizationsResponse, error) {
	card, err := parseID(req.GetCardId())
	if err != nil {
		return nil, err
	}
	list, err := s.app.Purchases(ctx, card, int(req.GetLimit()))
	if err != nil {
		return nil, toStatus(err)
	}
	out := &cardv1.ListAuthorizationsResponse{}
	for _, p := range list {
		a := authPB(p.Authorization)
		if p.Dispute != nil {
			a.Dispute = disputePB(*p.Dispute)
		}
		out.Authorizations = append(out.Authorizations, a)
	}
	return out, nil
}

func (s *Server) OpenDispute(ctx context.Context, req *cardv1.OpenDisputeRequest) (*cardv1.OpenDisputeResponse, error) {
	id, err := parseID(req.GetAuthorizationId())
	if err != nil {
		return nil, err
	}
	amount, err := positive(req.GetAmount(), true)
	if err != nil {
		return nil, err
	}
	var card uuid.UUID
	if req.GetCardId() != "" {
		if card, err = parseID(req.GetCardId()); err != nil {
			return nil, err
		}
	}
	d, err := s.app.OpenDispute(ctx, card, id, disputeReasons[req.GetReason()], amount, req.GetDescription())
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.OpenDisputeResponse{Dispute: disputePB(d)}, nil
}

func (s *Server) GetDispute(ctx context.Context, req *cardv1.GetDisputeRequest) (*cardv1.GetDisputeResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	d, err := s.app.Dispute(ctx, id)
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.GetDisputeResponse{Dispute: disputePB(d)}, nil
}

func (s *Server) ListDisputes(ctx context.Context, req *cardv1.ListDisputesRequest) (*cardv1.ListDisputesResponse, error) {
	var account uuid.UUID
	if req.GetAccountId() != "" {
		var err error
		if account, err = parseID(req.GetAccountId()); err != nil {
			return nil, err
		}
	}
	list, err := s.app.Disputes(ctx, account, disputeStatuses[req.GetStatus()], disputeStages[req.GetCaseStage()], int(req.GetLimit()))
	if err != nil {
		return nil, toStatus(err)
	}
	out := &cardv1.ListDisputesResponse{}
	for _, d := range list {
		out.Disputes = append(out.Disputes, disputePB(d))
	}
	return out, nil
}

func (s *Server) DecideDispute(ctx context.Context, req *cardv1.DecideDisputeRequest) (*cardv1.DecideDisputeResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	d, err := s.app.DecideDispute(ctx, id, req.GetAnalystId(), req.GetWon(), req.GetReason())
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.DecideDisputeResponse{Dispute: disputePB(d)}, nil
}

func requireStaffContext(ctx context.Context, reqAnalyst string) (caller, analyst string, err error) {
	md, _ := metadata.FromIncomingContext(ctx)
	peer, hasPeer := mtls.PeerIdentity(ctx)
	first := func(k string) string {
		if vals := md.Get(k); len(vals) > 0 {
			return strings.TrimSpace(vals[0])
		}
		return ""
	}
	staffID := first("x-staff-id")
	mfa := first("x-staff-mfa")
	audited := first("x-audit-recorded")

	if hasPeer {
		if mfa != "true" {
			return "", "", grpcserver.Error(codes.PermissionDenied, "MFA_REQUIRED", "verified staff MFA is required")
		}
		if audited != "true" {
			return "", "", grpcserver.Error(codes.FailedPrecondition, "AUDIT_REQUIRED", "backoffice audit must be recorded before mutation or download")
		}
		if staffID == "" {
			return "", "", grpcserver.Error(codes.PermissionDenied, "STAFF_ONLY", "verified staff actor is required")
		}
		if reqAnalyst != "" && reqAnalyst != staffID {
			return "", "", grpcserver.Error(codes.PermissionDenied, "FORGED_ACTOR", "analyst_id does not match authenticated staff actor")
		}
		return peer + ":" + staffID, staffID, nil
	}

	if mfa == "false" {
		return "", "", grpcserver.Error(codes.PermissionDenied, "MFA_REQUIRED", "verified staff MFA is required")
	}
	if audited == "false" {
		return "", "", grpcserver.Error(codes.FailedPrecondition, "AUDIT_REQUIRED", "backoffice audit must be recorded before mutation or download")
	}
	if staffID != "" && reqAnalyst != "" && staffID != reqAnalyst {
		return "", "", grpcserver.Error(codes.PermissionDenied, "FORGED_ACTOR", "analyst_id does not match authenticated staff actor")
	}
	if reqAnalyst == "" {
		reqAnalyst = staffID
	}
	if reqAnalyst == "" {
		return "", "", grpcserver.Error(codes.PermissionDenied, "STAFF_ONLY", "verified staff actor is required")
	}
	return "staff:" + reqAnalyst, reqAnalyst, nil
}

func (s *Server) SubmitRepresentment(ctx context.Context, req *cardv1.SubmitRepresentmentRequest) (*cardv1.SubmitRepresentmentResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	caller, analyst, err := requireStaffContext(ctx, req.GetAnalystId())
	if err != nil {
		return nil, err
	}
	inputs := make([]domain.DisputeEvidenceInput, len(req.GetEvidence()))
	for i, ev := range req.GetEvidence() {
		inputs[i] = domain.DisputeEvidenceInput{
			Filename: ev.GetFilename(),
			MimeType: ev.GetMimeType(),
			Content:  ev.GetContent(),
		}
	}
	d, evs, err := s.app.SubmitRepresentment(ctx, caller, req.GetIdempotencyKey(), id, analyst, req.GetReason(), inputs)
	if err != nil {
		return nil, toStatus(err)
	}
	outEv := make([]*cardv1.DisputeEvidence, len(evs))
	for i, ev := range evs {
		outEv[i] = evidencePB(ev)
	}
	return &cardv1.SubmitRepresentmentResponse{Dispute: disputePB(d), Evidence: outEv}, nil
}

func (s *Server) StartArbitration(ctx context.Context, req *cardv1.StartArbitrationRequest) (*cardv1.StartArbitrationResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	caller, analyst, err := requireStaffContext(ctx, req.GetAnalystId())
	if err != nil {
		return nil, err
	}
	d, err := s.app.StartArbitration(ctx, caller, req.GetIdempotencyKey(), id, analyst, req.GetReason())
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.StartArbitrationResponse{Dispute: disputePB(d)}, nil
}

func (s *Server) DecideArbitration(ctx context.Context, req *cardv1.DecideArbitrationRequest) (*cardv1.DecideArbitrationResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	caller, analyst, err := requireStaffContext(ctx, req.GetAnalystId())
	if err != nil {
		return nil, err
	}
	d, err := s.app.DecideArbitration(ctx, caller, req.GetIdempotencyKey(), id, analyst, req.GetWon(), req.GetReason())
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.DecideArbitrationResponse{Dispute: disputePB(d)}, nil
}

func (s *Server) ListDisputeEvidence(ctx context.Context, req *cardv1.ListDisputeEvidenceRequest) (*cardv1.ListDisputeEvidenceResponse, error) {
	id, err := parseID(req.GetDisputeId())
	if err != nil {
		return nil, err
	}
	if _, _, err := requireStaffContext(ctx, ""); err != nil {
		return nil, err
	}
	list, next, err := s.app.ListDisputeEvidence(ctx, id, int(req.GetLimit()), req.GetCursor())
	if err != nil {
		return nil, toStatus(err)
	}
	out := make([]*cardv1.DisputeEvidence, len(list))
	for i, ev := range list {
		out[i] = evidencePB(ev)
	}
	return &cardv1.ListDisputeEvidenceResponse{Evidence: out, NextCursor: next}, nil
}

func (s *Server) GetDisputeEvidence(ctx context.Context, req *cardv1.GetDisputeEvidenceRequest) (*cardv1.GetDisputeEvidenceResponse, error) {
	disputeID, err := parseID(req.GetDisputeId())
	if err != nil {
		return nil, err
	}
	evidenceID, err := parseID(req.GetEvidenceId())
	if err != nil {
		return nil, err
	}
	if _, _, err := requireStaffContext(ctx, ""); err != nil {
		return nil, err
	}
	ev, err := s.app.GetDisputeEvidence(ctx, disputeID, evidenceID)
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.GetDisputeEvidenceResponse{Metadata: evidencePB(ev), Content: ev.Content}, nil
}

func (s *Server) IssueCard(ctx context.Context, req *cardv1.IssueCardRequest) (*cardv1.IssueCardResponse, error) {
	account, err := parseID(req.GetAccountId())
	if err != nil {
		return nil, err
	}
	c, err := s.app.Issue(ctx, req.GetIdempotencyKey(), account, kinds[req.GetKind()])
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.IssueCardResponse{Card: cardPB(c)}, nil
}

func (s *Server) GetCard(ctx context.Context, req *cardv1.GetCardRequest) (*cardv1.GetCardResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	c, err := s.app.Card(ctx, id)
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.GetCardResponse{Card: s.withUsage(ctx, c)}, nil
}

func (s *Server) ListCards(ctx context.Context, req *cardv1.ListCardsRequest) (*cardv1.ListCardsResponse, error) {
	account, err := parseID(req.GetAccountId())
	if err != nil {
		return nil, err
	}
	list, err := s.app.Cards(ctx, account)
	if err != nil {
		return nil, toStatus(err)
	}
	resp := &cardv1.ListCardsResponse{}
	for _, c := range list {
		resp.Cards = append(resp.Cards, s.withUsage(ctx, c))
	}
	return resp, nil
}

func (s *Server) BlockCard(ctx context.Context, req *cardv1.BlockCardRequest) (*cardv1.BlockCardResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	c, err := s.app.Block(ctx, id, req.GetReason())
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.BlockCardResponse{Card: cardPB(c)}, nil
}

func (s *Server) UnblockCard(ctx context.Context, req *cardv1.UnblockCardRequest) (*cardv1.UnblockCardResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	c, err := s.app.Unblock(ctx, id)
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.UnblockCardResponse{Card: cardPB(c)}, nil
}

func (s *Server) UpdateControls(ctx context.Context, req *cardv1.UpdateControlsRequest) (*cardv1.UpdateControlsResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	var c domain.Card
	if req.Controls != nil {
		if req.Frozen != nil || req.AllowOnline != nil || req.AllowInternational != nil || req.AllowContactless != nil || req.MonthlySpendLimitCents != nil {
			return nil, grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", "cannot mix replacement and partial controls")
		}
		ctl := req.GetControls()
		c, err = s.app.UpdateControls(ctx, id, domain.Controls{Online: ctl.GetOnline(), International: ctl.GetInternational(), Contactless: ctl.GetContactless()})
	} else {
		account, parseErr := parseID(req.GetAccountId())
		if parseErr != nil || account == uuid.Nil {
			return nil, grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", "owner account is required")
		}
		c, err = s.app.PatchControls(ctx, id, account, domain.ControlsPatch{Frozen: req.Frozen, Online: req.AllowOnline, International: req.AllowInternational, Contactless: req.AllowContactless, MonthlySpendLimitCents: req.MonthlySpendLimitCents})
	}
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.UpdateControlsResponse{Card: s.withUsage(ctx, c)}, nil
}

// withUsage is the card with this month's spending, when it has a limit.
func (s *Server) withUsage(ctx context.Context, c domain.Card) *cardv1.Card {
	out := cardPB(c)
	if c.MonthlyLimit > 0 {
		out.MonthlyLimit = brl(c.MonthlyLimit)
		if used, err := s.app.MonthUsed(ctx, c.ID); err == nil {
			out.MonthUsed = brl(used)
		}
	}
	return out
}

func (s *Server) SetMonthlyLimit(ctx context.Context, req *cardv1.SetMonthlyLimitRequest) (*cardv1.SetMonthlyLimitResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	if c := req.GetAmount().GetCurrency(); c != "" && c != "BRL" {
		return nil, grpcserver.Error(codes.InvalidArgument, "INVALID_AMOUNT", "amount must be in BRL")
	}
	c, err := s.app.SetMonthlyLimit(ctx, id, req.GetAmount().GetMinorUnits())
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.SetMonthlyLimitResponse{Card: s.withUsage(ctx, c)}, nil
}

func (s *Server) RevealCardDetails(ctx context.Context, req *cardv1.RevealCardDetailsRequest) (*cardv1.RevealCardDetailsResponse, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	d, err := s.app.Reveal(ctx, id)
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.RevealCardDetailsResponse{Pan: d.PAN, ExpiryMonth: int32(d.ExpiryMonth), ExpiryYear: int32(d.ExpiryYear), Cvv: d.CVV}, nil
}

func tokenPB(t domain.Token) *cardv1.CardToken {
	return &cardv1.CardToken{Id: t.ID.String(), CardId: t.CardID.String(), Wallet: string(t.Wallet),
		DeviceName: t.DeviceName, Status: string(t.Status), Last4: t.Last4, CreatedAt: timestamppb.New(t.CreatedAt)}
}

func (s *Server) TokenizeCard(ctx context.Context, req *cardv1.TokenizeCardRequest) (*cardv1.TokenizeCardResponse, error) {
	id, err := parseID(req.GetCardId())
	if err != nil {
		return nil, err
	}
	t, pan, err := s.app.Tokenize(ctx, id, domain.Wallet(req.GetWallet()), req.GetDeviceName())
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.TokenizeCardResponse{Token: tokenPB(t), TokenPan: pan}, nil
}

func (s *Server) ListTokens(ctx context.Context, req *cardv1.ListTokensRequest) (*cardv1.ListTokensResponse, error) {
	id, err := parseID(req.GetCardId())
	if err != nil {
		return nil, err
	}
	list, err := s.app.Tokens(ctx, id)
	if err != nil {
		return nil, toStatus(err)
	}
	resp := &cardv1.ListTokensResponse{}
	for _, t := range list {
		resp.Tokens = append(resp.Tokens, tokenPB(t))
	}
	return resp, nil
}

func (s *Server) UpdateToken(ctx context.Context, req *cardv1.UpdateTokenRequest) (*cardv1.UpdateTokenResponse, error) {
	card, err := parseID(req.GetCardId())
	if err != nil {
		return nil, err
	}
	token, err := parseID(req.GetTokenId())
	if err != nil {
		return nil, err
	}
	t, err := s.app.UpdateToken(ctx, card, token, req.GetAction())
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.UpdateTokenResponse{Token: tokenPB(t)}, nil
}

func (s *Server) Authorize(ctx context.Context, req *cardv1.AuthorizeRequest) (*cardv1.AuthorizeResponse, error) {
	amount, err := money.New(req.GetAmount().GetMinorUnits(), money.Currency(req.GetAmount().GetCurrency()))
	if err != nil {
		return nil, grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", err.Error())
	}
	a, err := s.app.Authorize(ctx, req.GetPan(), domain.Purchase{
		NetworkReference: req.GetNetworkReference(), ExpiryMonth: int(req.GetExpiryMonth()), ExpiryYear: int(req.GetExpiryYear()),
		CVV: req.GetCvv(), Amount: amount, MerchantName: req.GetMerchantName(), MCC: req.GetMcc(),
		Country: req.GetCountry(), Channel: channels[req.GetChannel()],
		Function:     map[cardv1.Function]domain.Function{cardv1.Function_FUNCTION_CREDIT: domain.Credit}[req.GetFunction()],
		Installments: int(req.GetInstallments()),
	})
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.AuthorizeResponse{Authorization: authPB(a)}, nil
}

func (s *Server) Clear(ctx context.Context, req *cardv1.ClearRequest) (*cardv1.ClearResponse, error) {
	id, err := parseID(req.GetAuthorizationId())
	if err != nil {
		return nil, err
	}
	var amount *money.Money
	if req.GetAmount() != nil {
		m, err := money.New(req.GetAmount().GetMinorUnits(), money.Currency(req.GetAmount().GetCurrency()))
		if err != nil {
			return nil, grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", err.Error())
		}
		amount = &m
	}
	a, err := s.app.Clear(ctx, id, amount)
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.ClearResponse{Authorization: authPB(a)}, nil
}

func (s *Server) Reverse(ctx context.Context, req *cardv1.ReverseRequest) (*cardv1.ReverseResponse, error) {
	id, err := parseID(req.GetAuthorizationId())
	if err != nil {
		return nil, err
	}
	a, err := s.app.Reverse(ctx, id)
	if err != nil {
		return nil, toStatus(err)
	}
	return &cardv1.ReverseResponse{Authorization: authPB(a)}, nil
}

func toStatus(err error) error {
	if r, ok := domain.AsRefused(err); ok {
		return grpcserver.Error(codes.FailedPrecondition, r.Reason, r.Msg)
	}
	switch {
	case errors.Is(err, application.ErrIdempotencyKeyRequired):
		return grpcserver.Error(codes.InvalidArgument, "IDEMPOTENCY_KEY_REQUIRED", err.Error())
	case errors.Is(err, application.ErrIdempotencyConflict):
		return grpcserver.Error(codes.AlreadyExists, "IDEMPOTENCY_CONFLICT", err.Error())
	case errors.Is(err, domain.ErrInvalidArgument):
		return grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", err.Error())
	case errors.Is(err, domain.ErrNotFound):
		return grpcserver.Error(codes.NotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, domain.ErrInvalidTransition):
		return grpcserver.Error(codes.FailedPrecondition, "INVALID_TRANSITION", err.Error())
	case errors.Is(err, domain.ErrAccountNotActive):
		return grpcserver.Error(codes.FailedPrecondition, "ACCOUNT_NOT_ACTIVE", err.Error())
	case errors.Is(err, domain.ErrInvalidState):
		return grpcserver.Error(codes.FailedPrecondition, "INVALID_STATE", err.Error())
	}
	if st, ok := status.FromError(err); ok && st.Code() != codes.Unknown {
		return grpcserver.Error(codes.Unavailable, "RETRY_LATER", "downstream unavailable: "+st.Message())
	}
	return grpcserver.Error(codes.Internal, "INTERNAL", "internal error")
}
