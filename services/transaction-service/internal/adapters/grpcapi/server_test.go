package grpcapi

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	txv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/transaction/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls/mtlstest"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/transaction-service/internal/domain"
)

// stubSaga serves stored transactions and records what was decided.
type stubSaga struct {
	saga
	txs                  map[uuid.UUID]domain.Transaction
	completed, compensed int
}

func (s *stubSaga) Get(_ context.Context, id uuid.UUID) (domain.Transaction, error) {
	if t, ok := s.txs[id]; ok {
		return t, nil
	}
	return domain.Transaction{}, domain.ErrNotFound
}

func (s *stubSaga) Complete(_ context.Context, id uuid.UUID, _ *money.Money) (domain.Transaction, error) {
	s.completed++
	return s.txs[id], nil
}

func (s *stubSaga) Compensate(_ context.Context, id uuid.UUID, _ string) (domain.Transaction, error) {
	s.compensed++
	return s.txs[id], nil
}

func TestOnlyThePixServiceDecidesAMedHold(t *testing.T) {
	med, plain := uuid.New(), uuid.New()
	app := &stubSaga{txs: map[uuid.UUID]domain.Transaction{
		med:   {ID: med, Type: domain.TypePixMedBlock, Status: domain.StatusReserved},
		plain: {ID: plain, Type: domain.TypePixOut, Status: domain.StatusReserved},
	}}
	srv := &Server{app: app}

	for _, caller := range []string{"dev-client", "backoffice-service", "api-gateway", "card-service"} {
		ctx := mtlstest.WithIdentity(context.Background(), caller)
		_, err := srv.CompleteTransaction(ctx, &txv1.CompleteTransactionRequest{Id: med.String()})
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s captured a MED hold: %v", caller, err)
		}
		_, err = srv.CompensateTransaction(ctx, &txv1.CompensateTransactionRequest{Id: med.String(), Reason: "x"})
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s released a MED hold: %v", caller, err)
		}
	}
	if app.completed != 0 || app.compensed != 0 {
		t.Fatalf("a refused call reached the saga: complete=%d compensate=%d", app.completed, app.compensed)
	}

	pix := mtlstest.WithIdentity(context.Background(), "pix-service")
	if _, err := srv.CompleteTransaction(pix, &txv1.CompleteTransactionRequest{Id: med.String()}); err != nil {
		t.Errorf("pix-service may capture its own hold: %v", err)
	}
	if _, err := srv.CompensateTransaction(pix, &txv1.CompensateTransactionRequest{Id: med.String()}); err != nil {
		t.Errorf("pix-service may release its own hold: %v", err)
	}

	// Other types keep their rules: any allowed workload may settle them.
	other := mtlstest.WithIdentity(context.Background(), "card-service")
	if _, err := srv.CompleteTransaction(other, &txv1.CompleteTransactionRequest{Id: plain.String()}); err != nil {
		t.Errorf("an ordinary hold must stay open to its callers: %v", err)
	}
	// Without mTLS (local runs, tests) there is no identity to check.
	if _, err := srv.CompleteTransaction(context.Background(), &txv1.CompleteTransactionRequest{Id: med.String()}); err != nil {
		t.Errorf("no identity, no check: %v", err)
	}
	if _, err := srv.CompleteTransaction(pix, &txv1.CompleteTransactionRequest{Id: uuid.NewString()}); status.Code(err) != codes.NotFound {
		t.Errorf("unknown transaction: %v", err)
	}
}
