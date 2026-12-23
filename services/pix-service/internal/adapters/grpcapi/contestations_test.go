package grpcapi

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls/mtlstest"
)

func TestWhoMayDecideAContestation(t *testing.T) {
	lookup := func(big bool) func() (bool, error) { return func() (bool, error) { return big, nil } }
	denied := func(err error) bool { return status.Code(err) == codes.PermissionDenied }

	cases := []struct {
		caller string
		big    bool
		denied bool
	}{
		{"api-gateway", false, false}, // one analyst, below the threshold
		{"api-gateway", true, true},   // above it only the back office decides
		{"backoffice-service", false, false},
		{"backoffice-service", true, false}, // the application checks its approval
		{"dev-client", false, true},
		{"dev-client", true, true},
		{"card-service", false, true},
	}
	for _, tc := range cases {
		err := decideAllowed(mtlstest.WithIdentity(context.Background(), tc.caller), lookup(tc.big))
		if denied(err) != tc.denied || (!tc.denied && err != nil) {
			t.Errorf("%s (above threshold %v): err = %v, want denied=%v", tc.caller, tc.big, err, tc.denied)
		}
	}
	// No identity (mTLS off in local runs): nothing to check.
	if err := decideAllowed(context.Background(), lookup(true)); err != nil {
		t.Errorf("without mTLS: %v", err)
	}
	// A failed lookup for the gateway is an error, never an implicit yes.
	boom := errors.New("boom")
	if err := decideAllowed(mtlstest.WithIdentity(context.Background(), "api-gateway"), func() (bool, error) { return false, boom }); !errors.Is(err, boom) {
		t.Errorf("lookup failure = %v", err)
	}
}
