// Package products supplies account closure checks from savings and credit.
package products

import (
	"context"
	creditv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/credit/v1"
	savingsv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/savings/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/account-service/internal/ports"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Checker struct {
	Savings savingsv1.SavingsServiceClient
	Credit  creditv1.CreditServiceClient
}

func (p Checker) Blockers(ctx context.Context, id uuid.UUID) ([]ports.ClosureBlocker, error) {
	out := []ports.ClosureBlocker{}
	boxes, err := p.Savings.ListBoxes(ctx, &savingsv1.ListBoxesRequest{AccountId: id.String()})
	if err != nil {
		return nil, err
	}
	saved := ports.ClosureBlocker{Code: "SAVINGS"}
	for _, b := range boxes.GetBoxes() {
		if b.GetBalance().GetMinorUnits() != 0 {
			saved.Count++
			saved.Minor += b.GetBalance().GetMinorUnits()
			saved.IDs = append(saved.IDs, b.GetId())
		}
	}
	if saved.Count > 0 {
		out = append(out, saved)
	}
	line, err := p.Credit.GetCreditLine(ctx, &creditv1.GetCreditLineRequest{AccountId: id.String()})
	if status.Code(err) == codes.NotFound {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if used := line.GetLine().GetUsed().GetMinorUnits(); used != 0 {
		out = append(out, ports.ClosureBlocker{Code: "CREDIT_DEBT", Minor: used})
	}
	invoices, err := p.Credit.ListInvoices(ctx, &creditv1.ListInvoicesRequest{AccountId: id.String()})
	if err != nil {
		return nil, err
	}
	for _, inv := range invoices.GetInvoices() {
		if inv.GetStatus() != "PAID" && inv.GetRemaining().GetMinorUnits() > 0 {
			out = append(out, ports.ClosureBlocker{Code: "UNPAID_INVOICE", Count: 1, Minor: inv.GetRemaining().GetMinorUnits(), IDs: []string{inv.GetId()}, Reason: inv.GetStatus()})
		}
	}
	return out, nil
}
