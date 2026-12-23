package grpcapi

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls"
)

const servicePrefix = "/bank.backoffice.v1.BackOfficeService/"

// methodLimits narrows a caller that ALLOWED_CALLERS lets in to the methods it
// needs. A workload not listed here keeps access to every method, as before.
// pix-service only confirms an approval and writes audit; if it were
// compromised it could not decide approvals (and so could not forge a second
// analyst for a manual credit, a limit or an unblock).
var methodLimits = map[string]map[string]bool{
	"pix-service": {servicePrefix + "ListApprovals": true, servicePrefix + "RecordAudit": true},
}

// CallerPolicy is a unary interceptor that enforces methodLimits. Without a
// verified identity (mTLS off, local development) it lets the call through,
// like mtls.Authorize does.
func CallerPolicy() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		if name, ok := mtls.PeerIdentity(ctx); ok {
			if allowed, limited := methodLimits[name]; limited && !allowed[info.FullMethod] {
				return nil, grpcserver.Error(codes.PermissionDenied, "CALLER_NOT_ALLOWED", name+" may not call this method")
			}
		}
		return next(ctx, req)
	}
}
