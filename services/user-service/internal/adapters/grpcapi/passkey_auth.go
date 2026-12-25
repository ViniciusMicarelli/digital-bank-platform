package grpcapi

import (
	"context"
	"strings"

	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// AuthorizePasskeys narrows the service's workload allowlist by RPC. Only the
// gateway may enroll/remove; only identity-service consumes login assertions.
func AuthorizePasskeys() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		caller, verified := mtls.PeerIdentity(ctx)
		if strings.HasPrefix(info.FullMethod, "/bank.user.v1.UserService/") && caller == "identity-service" && info.FullMethod != userv1.UserService_FinishPasskeyLogin_FullMethodName {
			return nil, status.Error(codes.PermissionDenied, "identity-service may only verify passkey logins")
		}
		if strings.HasPrefix(info.FullMethod, "/bank.user.v1.UserService/") && strings.Contains(info.FullMethod, "Passkey") {
			expected := "api-gateway"
			if info.FullMethod == userv1.UserService_FinishPasskeyLogin_FullMethodName {
				expected = "identity-service"
			}
			if !verified || caller != expected {
				return nil, status.Error(codes.PermissionDenied, "workload may not use this passkey operation")
			}
		}
		return handler(ctx, req)
	}
}
