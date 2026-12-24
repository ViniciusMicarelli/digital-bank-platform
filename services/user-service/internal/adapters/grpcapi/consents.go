package grpcapi

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
)

func pbApp(a domain.App) *userv1.ConsentApp {
	return &userv1.ConsentApp{Id: a.ID, Name: a.Name, Description: a.Description, Scopes: a.Scopes}
}

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func (s *Server) pbConsent(c domain.Consent, token string) *userv1.Consent {
	return &userv1.Consent{Id: c.ID, CustomerId: c.CustomerID, App: pbApp(c.App), AccountId: c.AccountID, Scopes: c.Scopes,
		Status: c.StatusAt(s.consents.Now()), CreatedAt: timestamppb.New(c.CreatedAt), ExpiresAt: timestamppb.New(c.ExpiresAt),
		RevokedAt: ts(c.RevokedAt), LastAccessAt: ts(c.LastAccessAt), AccessCount: c.AccessCount, Token: token}
}

func (s *Server) needConsents() error {
	if s.consents == nil {
		return grpcserver.Error(codes.Unimplemented, "CONSENTS_DISABLED", "consents are not enabled")
	}
	return nil
}

func (s *Server) ListConsentApps(ctx context.Context, _ *userv1.ListConsentAppsRequest) (*userv1.ListConsentAppsResponse, error) {
	if err := s.needConsents(); err != nil {
		return nil, err
	}
	apps, err := s.consents.Apps(ctx)
	if err != nil {
		return nil, consentStatus(err)
	}
	out := &userv1.ListConsentAppsResponse{}
	for _, a := range apps {
		out.Apps = append(out.Apps, pbApp(a))
	}
	return out, nil
}

func (s *Server) CreateConsent(ctx context.Context, req *userv1.CreateConsentRequest) (*userv1.CreateConsentResponse, error) {
	if err := s.needConsents(); err != nil {
		return nil, err
	}
	if err := need(req.GetCustomerId()); err != nil {
		return nil, err
	}
	c, token, err := s.consents.Create(ctx, req.GetCustomerId(), req.GetIdempotencyKey(), domain.NewConsentRequest{
		AppID: req.GetAppId(), AccountID: req.GetAccountId(), Scopes: append([]string(nil), req.GetScopes()...), ExpiresInDays: int(req.GetExpiresInDays())})
	if err != nil {
		return nil, consentStatus(err)
	}
	return &userv1.CreateConsentResponse{Consent: s.pbConsent(c, token)}, nil
}

func (s *Server) ListConsents(ctx context.Context, req *userv1.ListConsentsRequest) (*userv1.ListConsentsResponse, error) {
	if err := s.needConsents(); err != nil {
		return nil, err
	}
	if err := need(req.GetCustomerId()); err != nil {
		return nil, err
	}
	list, err := s.consents.List(ctx, req.GetCustomerId(), req.GetStatus())
	if err != nil {
		return nil, consentStatus(err)
	}
	out := &userv1.ListConsentsResponse{}
	for _, c := range list {
		out.Consents = append(out.Consents, s.pbConsent(c, ""))
	}
	return out, nil
}

func (s *Server) GetConsent(ctx context.Context, req *userv1.GetConsentRequest) (*userv1.GetConsentResponse, error) {
	if err := s.needConsents(); err != nil {
		return nil, err
	}
	if err := need(req.GetCustomerId()); err != nil {
		return nil, err
	}
	c, err := s.consents.Get(ctx, req.GetCustomerId(), req.GetConsentId())
	if err != nil {
		return nil, consentStatus(err)
	}
	return &userv1.GetConsentResponse{Consent: s.pbConsent(c, "")}, nil
}

func (s *Server) ListConsentEvents(ctx context.Context, req *userv1.ListConsentEventsRequest) (*userv1.ListConsentEventsResponse, error) {
	if err := s.needConsents(); err != nil {
		return nil, err
	}
	if err := need(req.GetCustomerId()); err != nil {
		return nil, err
	}
	evs, err := s.consents.Events(ctx, req.GetCustomerId(), req.GetConsentId())
	if err != nil {
		return nil, consentStatus(err)
	}
	out := &userv1.ListConsentEventsResponse{}
	for _, e := range evs {
		out.Events = append(out.Events, &userv1.ConsentEvent{Seq: e.Seq, Action: e.Action, Scope: e.Scope, At: timestamppb.New(e.At)})
	}
	return out, nil
}

func (s *Server) RevokeConsent(ctx context.Context, req *userv1.RevokeConsentRequest) (*userv1.RevokeConsentResponse, error) {
	if err := s.needConsents(); err != nil {
		return nil, err
	}
	if err := need(req.GetCustomerId()); err != nil {
		return nil, err
	}
	c, err := s.consents.Revoke(ctx, req.GetCustomerId(), req.GetConsentId(), req.GetIdempotencyKey())
	if err != nil {
		return nil, consentStatus(err)
	}
	return &userv1.RevokeConsentResponse{Consent: s.pbConsent(c, "")}, nil
}

func (s *Server) AuthorizeConsent(ctx context.Context, req *userv1.AuthorizeConsentRequest) (*userv1.AuthorizeConsentResponse, error) {
	if err := s.needConsents(); err != nil {
		return nil, err
	}
	c, err := s.consents.Authorize(ctx, req.GetToken(), req.GetScope())
	if err != nil {
		var r *domain.RefusedError
		if errors.As(err, &r) {
			switch r.Reason {
			case "INVALID_CONSENT_TOKEN", "CONSENT_REVOKED", "CONSENT_EXPIRED":
				return nil, grpcserver.Error(codes.Unauthenticated, r.Reason, r.Msg)
			case "INSUFFICIENT_SCOPE":
				return nil, grpcserver.Error(codes.PermissionDenied, r.Reason, r.Msg)
			}
		}
		return nil, consentStatus(err)
	}
	return &userv1.AuthorizeConsentResponse{ConsentId: c.ID, CustomerId: c.CustomerID, AccountId: c.AccountID}, nil
}

func consentStatus(err error) error {
	switch {
	case errors.Is(err, domain.ErrIdempotencyConflict):
		return grpcserver.Error(codes.AlreadyExists, "IDEMPOTENCY_CONFLICT", "this Idempotency-Key was used for another request")
	case errors.Is(err, domain.ErrInvalidArgument):
		return grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", err.Error())
	case errors.Is(err, domain.ErrNotFound):
		return grpcserver.Error(codes.NotFound, "NOT_FOUND", "consent not found")
	}
	var r *domain.RefusedError
	if errors.As(err, &r) {
		return grpcserver.Error(codes.FailedPrecondition, r.Reason, r.Msg)
	}
	return grpcserver.Error(codes.Unavailable, "RETRY_LATER", "try again")
}
