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
	pixMay := map[string]bool{"ListApprovals": true, "RecordAudit": true}
	callers := []struct {
		name string
		ctx  func() context.Context
		may  func(method string) bool
	}{
		{"pix-service", func() context.Context { return mtlstest.WithIdentity(context.Background(), "pix-service") }, func(m string) bool { return pixMay[m] }},
		{"api-gateway", func() context.Context { return mtlstest.WithIdentity(context.Background(), "api-gateway") }, func(string) bool { return true }},
		{"transaction-service", func() context.Context { return mtlstest.WithIdentity(context.Background(), "transaction-service") }, func(string) bool { return true }},
		{"no identity (mTLS off)", context.Background, func(string) bool { return true }},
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
	// A method that is added later is refused to pix-service until someone lists it.
	if _, err := policy(mtlstest.WithIdentity(context.Background(), "pix-service"), nil, &grpc.UnaryServerInfo{FullMethod: servicePrefix + "SomethingNew"}, handler); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("new method err = %v", err)
	}
}
