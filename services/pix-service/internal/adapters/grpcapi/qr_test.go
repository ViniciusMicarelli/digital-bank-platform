package grpcapi

import (
	"context"
	"math"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pixv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/pix/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
)

func TestQRExpirySecondsValidatedBeforeConversion(t *testing.T) {
	for _, seconds := range []int64{-1, 365*24*60*60 + 1, math.MaxInt64, math.MinInt64} {
		_, err := NewServer(nil).CreateQrCode(context.Background(), &pixv1.CreateQrCodeRequest{AccountId: uuid.NewString(), ExpiresInSeconds: seconds})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("seconds=%d: %v", seconds, err)
		}
	}
}

func TestQRErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err    error
		code   codes.Code
		reason string
	}{
		{domain.ErrQRUnavailable, codes.FailedPrecondition, "QR_CODE_UNAVAILABLE"},
		{domain.ErrIdempotencyConflict, codes.AlreadyExists, "IDEMPOTENCY_CONFLICT"},
		{domain.ErrBusy, codes.Aborted, "IN_PROGRESS"},
	} {
		st := status.Convert(toStatus(tc.err))
		if st.Code() != tc.code {
			t.Fatalf("%v: %v", tc.err, st)
		}
		found := false
		for _, d := range st.Details() {
			if info, ok := d.(*errdetails.ErrorInfo); ok && info.Reason == tc.reason {
				found = true
			}
		}
		if !found {
			t.Fatalf("%v: missing reason %s", st, tc.reason)
		}
	}
}
