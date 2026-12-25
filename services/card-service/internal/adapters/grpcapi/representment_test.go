package grpcapi

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	cardv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/card/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls/mtlstest"
)

func TestCallerPolicyDB49(t *testing.T) {
	policy := CallerPolicy()
	next := func(ctx context.Context, req any) (any, error) { return "ok", nil }

	for _, fullMethod := range []string{
		method("SubmitRepresentment"),
		method("StartArbitration"),
		method("DecideArbitration"),
		method("ListDisputeEvidence"),
		method("GetDisputeEvidence"),
	} {
		// Unauthenticated/plaintext dev mode passes CallerPolicy.
		if _, err := policy(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: fullMethod}, next); err != nil {
			t.Fatalf("%s without mTLS: %v", fullMethod, err)
		}
		// api-gateway mTLS peer is allowed.
		gwCtx := mtlstest.WithIdentity(context.Background(), "api-gateway")
		if _, err := policy(gwCtx, nil, &grpc.UnaryServerInfo{FullMethod: fullMethod}, next); err != nil {
			t.Fatalf("%s as api-gateway: %v", fullMethod, err)
		}
		// Other services (e.g. payment-service) are refused.
		otherCtx := mtlstest.WithIdentity(context.Background(), "payment-service")
		if _, err := policy(otherCtx, nil, &grpc.UnaryServerInfo{FullMethod: fullMethod}, next); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s as payment-service: got %v, want PermissionDenied", fullMethod, err)
		}
	}

	// Existing methods remain governed by ALLOWED_CALLERS, not restricted to api-gateway.
	otherCtx := mtlstest.WithIdentity(context.Background(), "payment-service")
	if _, err := policy(otherCtx, nil, &grpc.UnaryServerInfo{FullMethod: method("GetCard")}, next); err != nil {
		t.Fatalf("GetCard as payment-service: %v", err)
	}
}

func TestRequireStaffContext(t *testing.T) {
	gw := mtlstest.WithIdentity(context.Background(), "api-gateway")

	// Missing MFA under mTLS -> PermissionDenied.
	mdNoMFA := metadata.NewIncomingContext(gw, metadata.Pairs("x-staff-id", "analyst-1", "x-audit-recorded", "true"))
	if _, _, err := requireStaffContext(mdNoMFA, "analyst-1"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("missing MFA: got %v", err)
	}

	// Missing audit under mTLS -> FailedPrecondition.
	mdNoAudit := metadata.NewIncomingContext(gw, metadata.Pairs("x-staff-id", "analyst-1", "x-staff-mfa", "true"))
	if _, _, err := requireStaffContext(mdNoAudit, "analyst-1"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("missing audit: got %v", err)
	}

	// Forged actor -> PermissionDenied.
	mdValid := metadata.NewIncomingContext(gw, metadata.Pairs("x-staff-id", "analyst-1", "x-staff-mfa", "true", "x-audit-recorded", "true"))
	if _, _, err := requireStaffContext(mdValid, "mallory"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("forged actor: got %v", err)
	}

	// Valid staff context succeeds.
	caller, actor, err := requireStaffContext(mdValid, "analyst-1")
	if err != nil || caller != "api-gateway:analyst-1" || actor != "analyst-1" {
		t.Fatalf("valid context: caller=%q actor=%q err=%v", caller, actor, err)
	}

	// Invalid UUID on SubmitRepresentment returns InvalidArgument.
	s := NewServer(nil)
	if _, err := s.SubmitRepresentment(mdValid, &cardv1.SubmitRepresentmentRequest{Id: "not-a-uuid"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid uuid: got %v", err)
	}
	_ = uuid.Nil
}
