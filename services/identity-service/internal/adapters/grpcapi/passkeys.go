package grpcapi

import (
	"context"

	identityv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/identity/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/domain"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *Server) LoginPasskey(ctx context.Context, r *identityv1.LoginPasskeyRequest) (*identityv1.LoginPasskeyResponse, error) {
	id, pair, err := s.app.LoginPasskey(ctx, r.GetCeremonyId(), r.GetCredentialJson(), domain.Device{UserAgent: r.GetUserAgent(), IP: r.GetIp()})
	if err != nil {
		if status.Code(err) != codes.Unknown {
			return nil, err
		}
		return nil, toStatus(err)
	}
	return &identityv1.LoginPasskeyResponse{CustomerId: id.String(), Tokens: pairPB(pair)}, nil
}
