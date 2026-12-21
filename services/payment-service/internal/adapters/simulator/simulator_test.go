package simulator

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/services/payment-service/internal/domain"
)

type fakePayees struct {
	name, doc string
	ok        bool
	err       error
	calls     int
}

func (f *fakePayees) SandboxPayee(_ context.Context, _ string) (string, string, bool, error) {
	f.calls++
	return f.name, f.doc, f.ok, f.err
}

func boleto(bank, free string) domain.Boleto {
	return domain.Boleto{Barcode: "barcode-" + free, BankCode: bank, FreeField: free}
}

func wantRefusal(t *testing.T, err error, reason string) {
	t.Helper()
	r, ok := domain.AsRefused(err)
	if !ok || r.Reason != reason {
		t.Fatalf("err = %v, want refusal %s", err, reason)
	}
}

func TestLookupAlreadyPaid(t *testing.T) {
	p := &fakePayees{ok: true, name: "X", doc: "Y"}
	_, err := NewRegistry(p).Lookup(context.Background(), boleto("341", "0000012345678901234567890"))
	wantRefusal(t, err, "BOLETO_ALREADY_PAID")
	if p.calls != 0 {
		t.Fatalf("SandboxPayees called %d times", p.calls)
	}
}

func TestLookupSandboxPayee(t *testing.T) {
	p := &fakePayees{ok: true, name: "LOJA TESTE LTDA", doc: "**.123.456/0001-**"}
	got, err := NewRegistry(p).Lookup(context.Background(), boleto("341", "1234567890123456789012345"))
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Payee{Name: "LOJA TESTE LTDA", DocumentMasked: "**.123.456/0001-**", BankName: "Itaú Unibanco S.A."}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestLookupGenericPayee(t *testing.T) {
	got, err := NewRegistry(&fakePayees{}).Lookup(context.Background(), boleto("341", "1234567890123456789012345"))
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Payee{Name: "BENEFICIARIO 123456", DocumentMasked: "**.***.***/0001-**", BankName: "Itaú Unibanco S.A."}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestLookupUnknownBank(t *testing.T) {
	got, err := NewRegistry(&fakePayees{}).Lookup(context.Background(), boleto("999", "1234567890123456789012345"))
	if err != nil {
		t.Fatal(err)
	}
	if got.BankName != "Banco 999" {
		t.Fatalf("BankName = %q", got.BankName)
	}
}

func TestLookupPropagatesPayeesError(t *testing.T) {
	boom := errors.New("db down")
	_, err := NewRegistry(&fakePayees{err: boom}).Lookup(context.Background(), boleto("341", "1234567890123456789012345"))
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if _, ok := domain.AsRefused(err); ok {
		t.Fatal("infrastructure error became a business refusal")
	}
}

func TestSettle(t *testing.T) {
	c := NewClearing()
	ctx := context.Background()
	wantRefusal(t, c.Settle(ctx, uuid.New(), boleto("341", "9999912345678901234567890"), 100), "SETTLEMENT_REJECTED")
	if err := c.Settle(ctx, uuid.New(), boleto("341", "1234567890123456789012345"), 100); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestSettleIdempotentPerPayment(t *testing.T) {
	c := NewClearing()
	ctx := context.Background()
	rejected := boleto("341", "9999912345678901234567890")
	ok := boleto("341", "1234567890123456789012345")

	id := uuid.New()
	wantRefusal(t, c.Settle(ctx, id, rejected, 100), "SETTLEMENT_REJECTED")
	wantRefusal(t, c.Settle(ctx, id, ok, 100), "SETTLEMENT_REJECTED") // same payment, other boleto

	id2 := uuid.New()
	if err := c.Settle(ctx, id2, ok, 100); err != nil {
		t.Fatal(err)
	}
	if err := c.Settle(ctx, id2, rejected, 100); err != nil {
		t.Fatalf("second call = %v, want nil", err)
	}
}
