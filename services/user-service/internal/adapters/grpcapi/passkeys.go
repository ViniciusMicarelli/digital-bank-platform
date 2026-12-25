package grpcapi

import (
	"context"
	"encoding/base64"
	"errors"

	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/ports"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (s *Server) WithPasskeys(p *application.Passkeys) *Server { s.passkeys = p; return s }
func passkeyStatus(err error) error {
	if errors.Is(err, ports.ErrPasskey) {
		return grpcserver.Error(codes.Unauthenticated, "PASSKEY_INVALID", "invalid, expired or used passkey ceremony")
	}
	return grpcserver.Error(codes.Internal, "INTERNAL", "passkey service unavailable")
}
func (s *Server) passkeyEnabled() error {
	if s.passkeys == nil {
		return grpcserver.Error(codes.Unavailable, "PASSKEY_DISABLED", "passkeys are not configured")
	}
	return nil
}
func (s *Server) BeginPasskeyRegistration(ctx context.Context, r *userv1.BeginPasskeyRegistrationRequest) (*userv1.BeginPasskeyRegistrationResponse, error) {
	if err := s.passkeyEnabled(); err != nil {
		return nil, err
	}
	o, err := s.passkeys.Begin(ctx, r.GetAnalystId(), true)
	if err != nil {
		return nil, passkeyStatus(err)
	}
	return &userv1.BeginPasskeyRegistrationResponse{CeremonyId: o.ID, OptionsJson: o.Options, ExpiresAt: timestamppb.New(o.ExpiresAt)}, nil
}
func (s *Server) BeginPasskeyLogin(ctx context.Context, _ *userv1.BeginPasskeyLoginRequest) (*userv1.BeginPasskeyLoginResponse, error) {
	if err := s.passkeyEnabled(); err != nil {
		return nil, err
	}
	o, err := s.passkeys.Begin(ctx, "", false)
	if err != nil {
		return nil, passkeyStatus(err)
	}
	return &userv1.BeginPasskeyLoginResponse{CeremonyId: o.ID, OptionsJson: o.Options, ExpiresAt: timestamppb.New(o.ExpiresAt)}, nil
}
func (s *Server) FinishPasskeyRegistration(ctx context.Context, r *userv1.FinishPasskeyRegistrationRequest) (*userv1.FinishPasskeyRegistrationResponse, error) {
	if err := s.passkeyEnabled(); err != nil {
		return nil, err
	}
	if _, err := s.passkeys.Finish(ctx, r.GetAnalystId(), r.GetCeremonyId(), r.GetCredentialJson(), true); err != nil {
		return nil, passkeyStatus(err)
	}
	return &userv1.FinishPasskeyRegistrationResponse{}, nil
}
func (s *Server) FinishPasskeyLogin(ctx context.Context, r *userv1.FinishPasskeyLoginRequest) (*userv1.FinishPasskeyLoginResponse, error) {
	if err := s.passkeyEnabled(); err != nil {
		return nil, err
	}
	actor, err := s.passkeys.Finish(ctx, "", r.GetCeremonyId(), r.GetCredentialJson(), false)
	if err != nil {
		return nil, passkeyStatus(err)
	}
	return &userv1.FinishPasskeyLoginResponse{AnalystId: actor}, nil
}
func (s *Server) ListPasskeys(ctx context.Context, r *userv1.ListPasskeysRequest) (*userv1.ListPasskeysResponse, error) {
	if err := s.passkeyEnabled(); err != nil {
		return nil, err
	}
	list, err := s.passkeys.List(ctx, r.GetAnalystId())
	if err != nil {
		return nil, passkeyStatus(err)
	}
	out := &userv1.ListPasskeysResponse{}
	for _, k := range list {
		out.Credentials = append(out.Credentials, &userv1.PasskeySummary{Id: base64.RawURLEncoding.EncodeToString(k.Credential.ID), CreatedAt: timestamppb.New(k.CreatedAt)})
	}
	return out, nil
}
func (s *Server) DeletePasskey(ctx context.Context, r *userv1.DeletePasskeyRequest) (*userv1.DeletePasskeyResponse, error) {
	if err := s.passkeyEnabled(); err != nil {
		return nil, err
	}
	if err := s.passkeys.Delete(ctx, r.GetAnalystId(), r.GetCredentialId()); err != nil {
		return nil, passkeyStatus(err)
	}
	return &userv1.DeletePasskeyResponse{}, nil
}
