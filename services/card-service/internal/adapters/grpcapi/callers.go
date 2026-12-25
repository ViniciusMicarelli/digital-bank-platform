package grpcapi

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls"
)

const servicePrefix = "/bank.card.v1.CardService/"

func method(name string) string { return servicePrefix + name }

// backofficeOnlyMethods restricts DB-49 representment, arbitration and evidence
// RPCs to api-gateway (the only service allowed to terminate staff/MFA sessions).
var backofficeOnlyMethods = map[string]bool{
	method("SubmitRepresentment"): true,
	method("StartArbitration"):    true,
	method("DecideArbitration"):   true,
	method("ListDisputeEvidence"): true,
	method("GetDisputeEvidence"):  true,
}

// CallerPolicy enforces that DB-49 backoffice-only RPCs are only called by
// api-gateway when mTLS peer identity is present. Existing card/network RPCs
// remain governed by ALLOWED_CALLERS.
func CallerPolicy() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		if backofficeOnlyMethods[info.FullMethod] {
			if name, ok := mtls.PeerIdentity(ctx); ok && name != "api-gateway" {
				return nil, grpcserver.Error(codes.PermissionDenied, "CALLER_NOT_ALLOWED", name+" may not call this method")
			}
		}
		return next(ctx, req)
	}
}
