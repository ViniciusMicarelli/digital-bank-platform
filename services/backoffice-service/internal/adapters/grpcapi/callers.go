package grpcapi

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls"
)

const servicePrefix = "/bank.backoffice.v1.BackOfficeService/"

func method(name string) string { return servicePrefix + name }

// methodAllowlist says which methods of the back office each workload may call.
// ALLOWED_CALLERS (and the NetworkPolicy) only decide who may connect; this
// decides what they may do. A workload that is not listed here, or a method
// that is not listed for it, is refused: a new method, or a new caller, has to
// be added on purpose.
//
//   - api-gateway runs the staff console: every method, since it is the only
//     door for analysts.
//   - pix-service only confirms a four-eyes approval (ListApprovals). It must
//     never decide approvals, or a compromised pix-service could forge the
//     second analyst of any of them, manual credits included.
//   - dev-client (the e2e client) calls the back office over HTTP through the
//     gateway, not over gRPC, so it has nothing here.
var methodAllowlist = map[string]map[string]bool{
	"api-gateway": {
		method("RecordAudit"): true, method("ListAudit"): true, method("VerifyAudit"): true,
		method("RequestApproval"): true, method("ListApprovals"): true, method("DecideApproval"): true,
	},
	"pix-service": {method("ListApprovals"): true},
}

// CallerPolicy is a unary interceptor that enforces methodAllowlist. Without a
// verified identity (mTLS off, local development) it lets the call through,
// like mtls.Authorize does. Methods of other services on the same server
// (health, reflection) are left to mtls.Authorize.
func CallerPolicy() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		if name, ok := mtls.PeerIdentity(ctx); ok && strings.HasPrefix(info.FullMethod, servicePrefix) && !methodAllowlist[name][info.FullMethod] {
			return nil, grpcserver.Error(codes.PermissionDenied, "CALLER_NOT_ALLOWED", name+" may not call this method")
		}
		return next(ctx, req)
	}
}
