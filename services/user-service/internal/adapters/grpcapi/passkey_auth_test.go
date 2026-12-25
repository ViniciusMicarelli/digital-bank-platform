package grpcapi

import (
	"context"
	"testing"

	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls/mtlstest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPasskeyWorkloadAuthorization(t *testing.T) {
	interceptor := AuthorizePasskeys()
	for _, method := range []string{userv1.UserService_BeginPasskeyRegistration_FullMethodName, userv1.UserService_FinishPasskeyRegistration_FullMethodName, userv1.UserService_ListPasskeys_FullMethodName, userv1.UserService_DeletePasskey_FullMethodName, userv1.UserService_BeginPasskeyLogin_FullMethodName, userv1.UserService_FinishPasskeyLogin_FullMethodName} {
		for _, caller := range []string{"api-gateway", "identity-service", "account-service", "dev-client", ""} {
			expected := "api-gateway"
			if method == userv1.UserService_FinishPasskeyLogin_FullMethodName {
				expected = "identity-service"
			}
			called := false
			ctx := context.Background()
			if caller != "" {
				ctx = mtlstest.WithIdentity(ctx, caller)
			}
			_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, func(context.Context, any) (any, error) { called = true; return nil, nil })
			if caller == expected {
				if err != nil || !called {
					t.Fatalf("allowed %s %s: %v", caller, method, err)
				}
			} else if status.Code(err) != codes.PermissionDenied || called {
				t.Fatalf("unauthorized %s %s: %v", caller, method, err)
			}
		}
	}
}

func TestIdentityCannotUseOtherUserRPCs(t *testing.T) {
	_, err := AuthorizePasskeys()(mtlstest.WithIdentity(context.Background(), "identity-service"), nil, &grpc.UnaryServerInfo{FullMethod: userv1.UserService_GetIdentity_FullMethodName}, func(context.Context, any) (any, error) {
		t.Fatal("identity called customer identity endpoint")
		return nil, nil
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("allowed identity service broader user access: %v", err)
	}
}
