package grpcapi

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	backofficev1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/backoffice/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls/mtlstest"
)

// Every method of the service, against every caller: pix-service reaches only
// what it needs, the others keep what they had.
func TestCallerPolicyPerMethod(t *testing.T) {
	pixMay := map[string]bool{"ListApprovals": true}
	everything := func(string) bool { return true }
	nothing := func(string) bool { return false }
	as := func(name string) func() context.Context {
		return func() context.Context { return mtlstest.WithIdentity(context.Background(), name) }
	}
	callers := []struct {
		name string
		ctx  func() context.Context
		may  func(method string) bool
	}{
		{"pix-service", as("pix-service"), func(m string) bool { return pixMay[m] }},
		{"api-gateway", as("api-gateway"), everything},
		// Connected by ALLOWED_CALLERS in some environment, but not listed: refused everything.
		{"dev-client", as("dev-client"), nothing},
		{"transaction-service", as("transaction-service"), nothing},
		{"card-service", as("card-service"), nothing},
		{"someone-new", as("someone-new"), nothing},
		{"no identity (mTLS off)", context.Background, everything},
	}
	handler := func(context.Context, any) (any, error) { return "ok", nil }
	policy := CallerPolicy()

	if len(backofficev1.BackOfficeService_ServiceDesc.Methods) < 5 {
		t.Fatal("service descriptor lists no methods: the test would check nothing")
	}
	for _, c := range callers {
		for _, m := range backofficev1.BackOfficeService_ServiceDesc.Methods {
			t.Run(c.name+"/"+m.MethodName, func(t *testing.T) {
				_, err := policy(c.ctx(), nil, &grpc.UnaryServerInfo{FullMethod: servicePrefix + m.MethodName}, handler)
				if c.may(m.MethodName) {
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					return
				}
				if status.Code(err) != codes.PermissionDenied {
					t.Fatalf("err = %v, want PermissionDenied", err)
				}
			})
		}
	}
	// A method that is added later is refused to everybody until someone lists it.
	for _, who := range []string{"pix-service", "api-gateway"} {
		if _, err := policy(as(who)(), nil, &grpc.UnaryServerInfo{FullMethod: servicePrefix + "SomethingNew"}, handler); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s: new method err = %v", who, err)
		}
	}
	// Health checks and reflection are not the back office's methods: mtls.Authorize decides.
	if _, err := policy(as("dev-client")(), nil, &grpc.UnaryServerInfo{FullMethod: "/grpc.health.v1.Health/Check"}, handler); err != nil {
		t.Fatalf("health check refused: %v", err)
	}
}

// The case QA reproduced: DecideApproval is how a second analyst is made, so
// only the gateway (which authenticates the analyst) may call it, and the
// refusal must happen before the approval is even looked up.
func TestOnlyTheGatewayDecidesApprovals(t *testing.T) {
	for _, who := range []string{"dev-client", "pix-service", "card-service", "credit-service", "backoffice-service"} {
		s := &Server{} // a nil app would panic if the handler were reached
		_, err := CallerPolicy()(mtlstest.WithIdentity(context.Background(), who), &backofficev1.DecideApprovalRequest{Id: "00000000-0000-0000-0000-000000000001", Approve: true, ApproverId: "mallory"},
			&grpc.UnaryServerInfo{FullMethod: backofficev1.BackOfficeService_DecideApproval_FullMethodName},
			func(ctx context.Context, req any) (any, error) {
				return s.DecideApproval(ctx, req.(*backofficev1.DecideApprovalRequest))
			})
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s: err = %v, want PermissionDenied", who, err)
		}
	}
	_ = status.Code
}
