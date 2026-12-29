package products_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/common/v1"
	creditv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/credit/v1"
	savingsv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/savings/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/adapters/products"
)

type fakeSavings struct {
	savingsv1.SavingsServiceClient
	boxes []*savingsv1.Box
	err   error
}

func (f fakeSavings) ListBoxes(_ context.Context, _ *savingsv1.ListBoxesRequest, _ ...grpc.CallOption) (*savingsv1.ListBoxesResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &savingsv1.ListBoxesResponse{Boxes: f.boxes}, nil
}

type fakeCredit struct {
	creditv1.CreditServiceClient
	line        *creditv1.CreditLine
	lineErr     error
	invoices    []*creditv1.Invoice
	invoicesErr error
}

func (f fakeCredit) GetCreditLine(_ context.Context, _ *creditv1.GetCreditLineRequest, _ ...grpc.CallOption) (*creditv1.GetCreditLineResponse, error) {
	if f.lineErr != nil {
		return nil, f.lineErr
	}
	return &creditv1.GetCreditLineResponse{Line: f.line}, nil
}

func (f fakeCredit) ListInvoices(_ context.Context, _ *creditv1.ListInvoicesRequest, _ ...grpc.CallOption) (*creditv1.ListInvoicesResponse, error) {
	if f.invoicesErr != nil {
		return nil, f.invoicesErr
	}
	return &creditv1.ListInvoicesResponse{Invoices: f.invoices}, nil
}

func TestCheckerBlockers(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()

	// No credit line (NotFound) and only empty savings box -> no blockers.
	c := products.Checker{
		Savings: fakeSavings{boxes: []*savingsv1.Box{{Id: "b0", Balance: &commonv1.Money{MinorUnits: 0, Currency: "BRL"}}}},
		Credit:  fakeCredit{lineErr: status.Error(codes.NotFound, "no line")},
	}
	got, err := c.Blockers(ctx, id)
	if err != nil || len(got) != 0 {
		t.Fatalf("expected 0 blockers, got %+v, err=%v", got, err)
	}

	// Non-empty savings, credit debt, and unpaid invoice are all reported.
	c = products.Checker{
		Savings: fakeSavings{boxes: []*savingsv1.Box{
			{Id: "b1", Balance: &commonv1.Money{MinorUnits: 2500, Currency: "BRL"}},
			{Id: "b2", Balance: &commonv1.Money{MinorUnits: 0, Currency: "BRL"}},
		}},
		Credit: fakeCredit{
			line: &creditv1.CreditLine{Used: &commonv1.Money{MinorUnits: 3000, Currency: "BRL"}},
			invoices: []*creditv1.Invoice{
				{Id: "inv-paid", Status: "PAID", Remaining: &commonv1.Money{MinorUnits: 0, Currency: "BRL"}},
				{Id: "inv-open", Status: "OVERDUE", Remaining: &commonv1.Money{MinorUnits: 3000, Currency: "BRL"}},
			},
		},
	}
	got, err = c.Blockers(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Code != "SAVINGS" || got[1].Code != "CREDIT_DEBT" || got[2].Code != "UNPAID_INVOICE" {
		t.Fatalf("unexpected blockers: %+v", got)
	}

	// Service error aborts (fail-closed).
	c = products.Checker{
		Savings: fakeSavings{err: errors.New("savings down")},
		Credit:  fakeCredit{},
	}
	if _, err := c.Blockers(ctx, id); err == nil {
		t.Fatal("expected error when savings fails")
	}
}
