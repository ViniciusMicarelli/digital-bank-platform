package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/account/v1"
	commonv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/common/v1"
	identityv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/identity/v1"
	paymentv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/payment/v1"
	pixv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/pix/v1"
	savingsv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/savings/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/api-gateway/internal/auth"
)

type closureAccountsFake struct {
	accountv1.AccountServiceClient
	mu          sync.Mutex
	accounts    []*accountv1.Account
	blockers    []*accountv1.ClosureBlocker
	closureKey  string
	closeReason string
	closeCalls  int
}

func (f *closureAccountsFake) ListAccounts(_ context.Context, in *accountv1.ListAccountsRequest, _ ...grpc.CallOption) (*accountv1.ListAccountsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*accountv1.Account
	for _, a := range f.accounts {
		if a.GetCustomerId() == in.GetCustomerId() {
			out = append(out, a)
		}
	}
	return &accountv1.ListAccountsResponse{Accounts: out}, nil
}

func (f *closureAccountsFake) GetAccount(_ context.Context, in *accountv1.GetAccountRequest, _ ...grpc.CallOption) (*accountv1.GetAccountResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.accounts {
		if a.GetId() == in.GetId() {
			return &accountv1.GetAccountResponse{Account: a}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "account")
}

func (f *closureAccountsFake) GetClosureEligibility(_ context.Context, in *accountv1.GetClosureEligibilityRequest, _ ...grpc.CallOption) (*accountv1.GetClosureEligibilityResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.accounts {
		if a.GetId() == in.GetAccountId() {
			return &accountv1.GetClosureEligibilityResponse{
				Account:  a,
				CanClose: a.GetStatus() == accountv1.AccountStatus_ACCOUNT_STATUS_ACTIVE && len(f.blockers) == 0,
				Blockers: f.blockers,
			}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "account")
}

func (f *closureAccountsFake) CloseAccount(_ context.Context, in *accountv1.CloseAccountRequest, _ ...grpc.CallOption) (*accountv1.CloseAccountResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeCalls++
	for _, a := range f.accounts {
		if a.GetId() == in.GetId() {
			if a.GetStatus() == accountv1.AccountStatus_ACCOUNT_STATUS_CLOSED {
				if in.GetIdempotencyKey() == "" || f.closureKey != in.GetIdempotencyKey() || f.closeReason != in.GetReason() {
					return nil, grpcserver.Error(codes.AlreadyExists, "IDEMPOTENCY_CONFLICT", "idempotency key conflict")
				}
				return &accountv1.CloseAccountResponse{Account: a}, nil
			}
			a.Status = accountv1.AccountStatus_ACCOUNT_STATUS_CLOSED
			a.ClosedAt = timestamppb.Now()
			f.closureKey = in.GetIdempotencyKey()
			f.closeReason = in.GetReason()
			return &accountv1.CloseAccountResponse{Account: a}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "account")
}

type closureSavingsFake struct {
	savingsv1.SavingsServiceClient
	boxes  []*savingsv1.Box
	closed []string
}

func (f *closureSavingsFake) ListBoxes(_ context.Context, _ *savingsv1.ListBoxesRequest, _ ...grpc.CallOption) (*savingsv1.ListBoxesResponse, error) {
	return &savingsv1.ListBoxesResponse{Boxes: f.boxes}, nil
}

func (f *closureSavingsFake) CloseBox(_ context.Context, in *savingsv1.CloseBoxRequest, _ ...grpc.CallOption) (*savingsv1.CloseBoxResponse, error) {
	f.closed = append(f.closed, in.GetId())
	return &savingsv1.CloseBoxResponse{}, nil
}

type closurePaymentsFake struct {
	paymentv1.PaymentServiceClient
	payments  []*paymentv1.BoletoPayment
	cancelled []string
}

func (f *closurePaymentsFake) ListBoletoPayments(_ context.Context, _ *paymentv1.ListBoletoPaymentsRequest, _ ...grpc.CallOption) (*paymentv1.ListBoletoPaymentsResponse, error) {
	return &paymentv1.ListBoletoPaymentsResponse{Payments: f.payments}, nil
}

func (f *closurePaymentsFake) CancelBoletoPayment(_ context.Context, in *paymentv1.CancelBoletoPaymentRequest, _ ...grpc.CallOption) (*paymentv1.CancelBoletoPaymentResponse, error) {
	f.cancelled = append(f.cancelled, in.GetId())
	return &paymentv1.CancelBoletoPaymentResponse{}, nil
}

type closurePixFake struct {
	pixv1.PixServiceClient
	schedules []*pixv1.Schedule
	mandates  []*pixv1.Mandate
	cancelled []string
	revoked   []string
}

func (f *closurePixFake) ListSchedules(_ context.Context, _ *pixv1.ListSchedulesRequest, _ ...grpc.CallOption) (*pixv1.ListSchedulesResponse, error) {
	return &pixv1.ListSchedulesResponse{Schedules: f.schedules}, nil
}

func (f *closurePixFake) CancelSchedule(_ context.Context, in *pixv1.CancelScheduleRequest, _ ...grpc.CallOption) (*pixv1.CancelScheduleResponse, error) {
	f.cancelled = append(f.cancelled, in.GetScheduleId())
	return &pixv1.CancelScheduleResponse{}, nil
}

func (f *closurePixFake) ListMandates(_ context.Context, _ *pixv1.ListMandatesRequest, _ ...grpc.CallOption) (*pixv1.ListMandatesResponse, error) {
	return &pixv1.ListMandatesResponse{Mandates: f.mandates}, nil
}

func (f *closurePixFake) RevokeMandate(_ context.Context, in *pixv1.RevokeMandateRequest, _ ...grpc.CallOption) (*pixv1.RevokeMandateResponse, error) {
	f.revoked = append(f.revoked, in.GetMandateId())
	return &pixv1.RevokeMandateResponse{}, nil
}

type closureIdentityFake struct {
	identityv1.IdentityServiceClient
	sign       func(string) string
	closedCust []string
}

func (f *closureIdentityFake) CloseCustomer(_ context.Context, in *identityv1.CloseCustomerRequest, _ ...grpc.CallOption) (*identityv1.CloseCustomerResponse, error) {
	f.closedCust = append(f.closedCust, in.GetCustomerId())
	return &identityv1.CloseCustomerResponse{}, nil
}

func newClosureHarness(t *testing.T, accounts []*accountv1.Account, blockers []*accountv1.ClosureBlocker) (harness, *closureAccountsFake, *closureSavingsFake, *closurePaymentsFake, *closurePixFake, *closureIdentityFake) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	signFor := func(aud string) func(string) string {
		return func(sub string) string {
			tk := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
				"iss": auth.Issuer, "aud": aud, "sub": sub,
				"exp": time.Now().Add(time.Minute).Unix(),
			})
			tk.Header["kid"] = "k1"
			s, _ := tk.SignedString(priv)
			return s
		}
	}
	sign := signFor(auth.Audience)
	accFake := &closureAccountsFake{accounts: accounts, blockers: blockers}
	savFake := &closureSavingsFake{boxes: []*savingsv1.Box{{Id: "box-empty", Balance: &commonv1.Money{MinorUnits: 0, Currency: "BRL"}}}}
	payFake := &closurePaymentsFake{payments: []*paymentv1.BoletoPayment{{Id: "bol-1", Status: "SCHEDULED"}}}
	pixFake := &closurePixFake{
		schedules: []*pixv1.Schedule{{Id: "sched-1", Status: "ACTIVE"}},
		mandates:  []*pixv1.Mandate{{Id: "man-1", PayerAccountId: "11111111-1111-1111-1111-111111111111", Status: "ACTIVE"}},
	}
	idFake := &closureIdentityFake{sign: sign}
	jwk := auth.JWK{Kid: "k1", Kty: "OKP", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(pub)}
	verifier := auth.NewVerifier(func(context.Context) ([]auth.JWK, error) { return []auth.JWK{jwk}, nil })

	api := New(Clients{
		Identity: idFake,
		Accounts: accFake,
		Savings:  savFake,
		Payments: payFake,
		Pix:      pixFake,
	}, verifier, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{})
	srv := httptest.NewServer(api.Handler())
	t.Cleanup(srv.Close)
	return harness{srv: srv, sign: sign, stepUp: signFor(auth.StepUpAudience), account: "11111111-1111-1111-1111-111111111111"}, accFake, savFake, payFake, pixFake, idFake
}

func TestMeClosureEligibilityAndClose(t *testing.T) {
	acc := &accountv1.Account{
		Id:         "11111111-1111-1111-1111-111111111111",
		CustomerId: "ana",
		HolderName: "Ana",
		Currency:   "BRL",
		Status:     accountv1.AccountStatus_ACCOUNT_STATUS_ACTIVE,
	}
	blockers := []*accountv1.ClosureBlocker{
		{Code: "BALANCE", Amount: &commonv1.Money{MinorUnits: 1000, Currency: "BRL"}},
		{Code: "UNPAID_INVOICE", Count: 1, Amount: &commonv1.Money{MinorUnits: 5000, Currency: "BRL"}, Ids: []string{"inv-1"}, Reason: "OVERDUE"},
	}
	h, accFake, savFake, payFake, pixFake, idFake := newClosureHarness(t, []*accountv1.Account{acc}, blockers)

	// Eligibility reports blockers and will_cancel counts.
	resp, body := h.do(t, "GET", "/v1/accounts/me/closure-eligibility", "ana", "", nil)
	if resp.StatusCode != 200 || body["can_close"] != false {
		t.Fatalf("eligibility = %d %v", resp.StatusCode, body)
	}
	gotBlockers := body["blockers"].([]any)
	if len(gotBlockers) != 2 {
		t.Fatalf("expected 2 blockers, got %v", gotBlockers)
	}

	// Missing step-up token -> 403 STEP_UP_REQUIRED.
	resp, body = h.do(t, "POST", "/v1/accounts/me/close", "ana", `{}`, map[string]string{"Idempotency-Key": "close-key-1"})
	if resp.StatusCode != 403 || errCode(body) != "STEP_UP_REQUIRED" {
		t.Fatalf("missing step-up = %d %v", resp.StatusCode, body)
	}

	// Missing Idempotency-Key -> 400 IDEMPOTENCY_KEY_REQUIRED.
	resp, body = h.do(t, "POST", "/v1/accounts/me/close", "ana", `{}`, map[string]string{"X-Step-Up-Token": h.stepUp("ana")})
	if resp.StatusCode != 400 || errCode(body) != "IDEMPOTENCY_KEY_REQUIRED" {
		t.Fatalf("missing idem key = %d %v", resp.StatusCode, body)
	}

	// Blockers present -> 409 CLOSURE_BLOCKED.
	headers := map[string]string{
		"X-Step-Up-Token": h.stepUp("ana"),
		"Idempotency-Key": "close-key-1",
	}
	resp, body = h.do(t, "POST", "/v1/accounts/me/close", "ana", `{"reason":"Mudei de banco"}`, headers)
	if resp.StatusCode != 409 || errCode(body) != "CLOSURE_BLOCKED" {
		t.Fatalf("blocked close = %d %v", resp.StatusCode, body)
	}

	// Clear blockers and close -> 200 CLOSED, cancels schedules/boxes/mandates and closes customer in identity-service.
	accFake.mu.Lock()
	accFake.blockers = nil
	accFake.mu.Unlock()
	resp, body = h.do(t, "POST", "/v1/accounts/me/close", "ana", `{"reason":"Mudei de banco"}`, headers)
	if resp.StatusCode != 200 || body["status"] != "CLOSED" {
		t.Fatalf("close = %d %v", resp.StatusCode, body)
	}
	if len(savFake.closed) != 1 || len(payFake.cancelled) != 1 || len(pixFake.cancelled) != 1 || len(pixFake.revoked) != 1 || len(idFake.closedCust) != 1 {
		t.Fatalf("cleanup not complete: sav=%v pay=%v pix=%v man=%v id=%v", savFake.closed, payFake.cancelled, pixFake.cancelled, pixFake.revoked, idFake.closedCust)
	}

	// Idempotent retry with same key and reason -> 200 CLOSED.
	resp, body = h.do(t, "POST", "/v1/accounts/me/close", "ana", `{"reason":"Mudei de banco"}`, headers)
	if resp.StatusCode != 200 || body["status"] != "CLOSED" {
		t.Fatalf("idempotent retry = %d %v", resp.StatusCode, body)
	}

	// Retry with different Idempotency-Key -> 409 IDEMPOTENCY_CONFLICT.
	headers["Idempotency-Key"] = "close-key-2"
	resp, body = h.do(t, "POST", "/v1/accounts/me/close", "ana", `{"reason":"Mudei de banco"}`, headers)
	if resp.StatusCode != 409 || errCode(body) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("conflict retry = %d %v", resp.StatusCode, body)
	}

	// Non-GET operation on CLOSED account via owned() -> 403 ACCOUNT_CLOSED.
	resp, body = h.do(t, "PUT", "/v1/accounts/11111111-1111-1111-1111-111111111111/budgets/food", "ana", `{"limit":"100.00"}`, nil)
	if resp.StatusCode != 403 || errCode(body) != "ACCOUNT_CLOSED" {
		t.Fatalf("operation after close = %d %v", resp.StatusCode, body)
	}
}
