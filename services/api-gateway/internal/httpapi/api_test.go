package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/account/v1"
	backofficev1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/backoffice/v1"
	cardv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/card/v1"
	commonv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/common/v1"
	identityv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/identity/v1"
	txv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/transaction/v1"
	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/api-gateway/internal/auth"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/api-gateway/internal/ratelimit"
)

// fakeAccounts implements only what the tests call; other methods panic.
type fakeAccounts struct {
	accountv1.AccountServiceClient
	owners map[string]string // account id -> customer id
}

func (f *fakeAccounts) GetAccount(_ context.Context, in *accountv1.GetAccountRequest, _ ...grpc.CallOption) (*accountv1.GetAccountResponse, error) {
	owner, ok := f.owners[in.GetId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "account")
	}
	return &accountv1.GetAccountResponse{Account: &accountv1.Account{Id: in.GetId(), CustomerId: owner, HolderName: "Ana"}}, nil
}

func (f *fakeAccounts) GetBalance(context.Context, *accountv1.GetBalanceRequest, ...grpc.CallOption) (*accountv1.GetBalanceResponse, error) {
	m := &commonv1.Money{MinorUnits: 1050, Currency: "BRL"}
	return &accountv1.GetBalanceResponse{Available: m, Posted: m, Pending: &commonv1.Money{Currency: "BRL"}}, nil
}

type fakeTxs struct {
	txv1.TransactionServiceClient
	lastKey string
	err     error
	failed  string
}

func (f *fakeTxs) CreateTransfer(_ context.Context, in *txv1.CreateTransferRequest, _ ...grpc.CallOption) (*txv1.CreateTransferResponse, error) {
	f.lastKey = in.GetIdempotencyKey()
	if f.err != nil {
		return nil, f.err
	}
	st := txv1.TransactionStatus_TRANSACTION_STATUS_COMPLETED
	if f.failed != "" {
		st = txv1.TransactionStatus_TRANSACTION_STATUS_FAILED
	}
	return &txv1.CreateTransferResponse{Transaction: &txv1.Transaction{
		Id: uuid.NewString(), Status: st, FailureReason: f.failed, Amount: in.GetAmount(),
	}}, nil
}

// fakeIdentity answers Login like identity-service would.
type fakeIdentity struct {
	identityv1.IdentityServiceClient
	sign func(sub string) string
}

func (f *fakeIdentity) Login(_ context.Context, in *identityv1.LoginRequest, _ ...grpc.CallOption) (*identityv1.LoginResponse, error) {
	if in.GetPassword() != "correct horse battery" {
		return nil, grpcserver.Error(codes.Unauthenticated, "INVALID_CREDENTIALS", "invalid email or password")
	}
	return &identityv1.LoginResponse{CustomerId: "ana", Tokens: &identityv1.TokenPair{
		AccessToken: f.sign("ana"), AccessExpiresAt: timestamppb.Now(), RefreshToken: "r", RefreshExpiresAt: timestamppb.Now(),
	}}, nil
}

type harness struct {
	srv     *httptest.Server
	sign    func(sub string) string
	stepUp  func(sub string) string
	analyst func(sub string) string
	// analystNoMFA signs an analyst session opened without a second factor.
	analystNoMFA func(sub string) string
	backoffice   *fakeBackOffice
	txs          *fakeTxs
	account      string
	cards        *fakeCards
}

func newHarness(t *testing.T, opts Options) harness {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	jwk := auth.JWK{Kid: "test", Kty: "OKP", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(pub)}
	verifier := auth.NewVerifier(func(context.Context) ([]auth.JWK, error) { return []auth.JWK{jwk}, nil })
	signAs := func(aud, role string, amr ...string) func(string) string {
		return func(sub string) string {
			tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, struct {
				jwt.RegisteredClaims
				Role string   `json:"role,omitempty"`
				AMR  []string `json:"amr,omitempty"`
			}{jwt.RegisteredClaims{
				Subject: sub, Issuer: auth.Issuer, Audience: jwt.ClaimStrings{aud},
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
			}, role, amr})
			tok.Header["kid"] = "test"
			s, _ := tok.SignedString(priv)
			return s
		}
	}
	signFor := func(aud string) func(string) string { return signAs(aud, "") }
	sign := signFor(auth.Audience)
	account := uuid.NewString()
	txs := &fakeTxs{}
	bo := &fakeBackOffice{}
	cards := &fakeCards{account: account}
	if opts.Limiter == nil {
		opts.Limiter = ratelimit.NewMemory(1000, 1000)
	}
	api := New(Clients{
		Identity: &fakeIdentity{sign: sign},
		Accounts: &fakeAccounts{owners: map[string]string{account: "ana"}}, Txs: txs,
		Cards: cards, Users: &fakeUsers{}, BackOffice: bo,
	}, verifier, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
	srv := httptest.NewServer(api.Handler())
	t.Cleanup(srv.Close)
	return harness{srv: srv, sign: sign, stepUp: signFor(auth.StepUpAudience), analyst: signAs(auth.Audience, auth.RoleAnalyst, "pwd", "otp"),
		analystNoMFA: signAs(auth.Audience, auth.RoleAnalyst, "pwd"), backoffice: bo, txs: txs, account: account, cards: cards}
}

func (h harness) do(t *testing.T, method, path, customer, body string, headers map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	if customer != "" {
		req.Header.Set("Authorization", "Bearer "+h.sign(customer))
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func TestAuthAndOwnership(t *testing.T) {
	h := newHarness(t, Options{})
	path := "/v1/accounts/" + h.account + "/balance"

	if resp, body := h.do(t, "GET", path, "", "", nil); resp.StatusCode != 401 || errCode(body) != "UNAUTHENTICATED" {
		t.Fatalf("no token: %d %v", resp.StatusCode, body)
	}
	resp, body := h.do(t, "GET", path, "ana", "", map[string]string{"X-Correlation-ID": "trace-me-1"})
	if resp.StatusCode != 200 || body["available"].(map[string]any)["amount"] != "10.50" {
		t.Fatalf("owner: %d %v", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Correlation-ID") != "trace-me-1" {
		t.Error("correlation id not echoed")
	}
	// Someone else's account looks exactly like a missing one.
	if resp, body := h.do(t, "GET", path, "bruno", "", nil); resp.StatusCode != 404 || errCode(body) != "NOT_FOUND" {
		t.Fatalf("other customer: %d %v", resp.StatusCode, body)
	}
	if resp, _ := h.do(t, "GET", "/v1/accounts/not-a-uuid/balance", "ana", "", nil); resp.StatusCode != 404 {
		t.Fatalf("bad id: %d", resp.StatusCode)
	}
	resp, _ = h.do(t, "GET", path, "ana", "", map[string]string{"X-Correlation-ID": "bad value <script>"})
	if resp.Header.Get("X-Correlation-ID") == "bad value <script>" || resp.Header.Get("X-Correlation-ID") == "" {
		t.Error("unsafe correlation ids must be replaced")
	}
}

func TestTransferValidationAndIdempotency(t *testing.T) {
	h := newHarness(t, Options{})
	path := "/v1/accounts/" + h.account + "/transfers"
	body := `{"to_account_id":"` + uuid.NewString() + `","amount":"12.34","description":"x"}`

	if resp, b := h.do(t, "POST", path, "ana", body, nil); resp.StatusCode != 400 || errCode(b) != "IDEMPOTENCY_KEY_REQUIRED" {
		t.Fatalf("missing key: %d %v", resp.StatusCode, b)
	}
	key := map[string]string{"Idempotency-Key": "transfer-0001"}
	for _, bad := range []string{`{"to_account_id":"x","amount":"1"}`, `{"to_account_id":"` + uuid.NewString() + `","amount":12.34}`,
		`{"to_account_id":"` + uuid.NewString() + `","amount":"-1"}`, `{"unknown":1}`} {
		if resp, _ := h.do(t, "POST", path, "ana", bad, key); resp.StatusCode != 400 {
			t.Errorf("%s: %d", bad, resp.StatusCode)
		}
	}
	resp, b := h.do(t, "POST", path, "ana", body, key)
	if resp.StatusCode != 201 || b["amount"].(map[string]any)["amount"] != "12.34" {
		t.Fatalf("transfer: %d %v", resp.StatusCode, b)
	}
	if h.txs.lastKey != "ana:transfer-0001" {
		t.Fatalf("idempotency key must be scoped to the customer: %q", h.txs.lastKey)
	}

	h.txs.failed = "INSUFFICIENT_FUNDS"
	if resp, b := h.do(t, "POST", path, "ana", body, key); resp.StatusCode != 422 || errCode(b) != "INSUFFICIENT_FUNDS" {
		t.Fatalf("failed saga: %d %v", resp.StatusCode, b)
	}
	h.txs.failed = ""
	h.txs.err = grpcserver.Error(codes.Unavailable, "RETRY_LATER", "ledger down")
	if resp, b := h.do(t, "POST", path, "ana", body, key); resp.StatusCode != 503 || errCode(b) != "RETRY_LATER" {
		t.Fatalf("unavailable: %d %v", resp.StatusCode, b)
	}
}

func TestLoginProxyAndAuthRateLimit(t *testing.T) {
	h := newHarness(t, Options{AuthLimiter: ratelimit.NewMemory(1, 5)})
	resp, body := h.do(t, "POST", "/v1/auth/login", "", `{"email":"ana@example.com","password":"correct horse battery"}`, nil)
	if resp.StatusCode != 200 || body["token_type"] != "Bearer" {
		t.Fatalf("login: %d %v", resp.StatusCode, body)
	}
	// The issued token works on protected routes.
	req, _ := http.NewRequest("GET", h.srv.URL+"/v1/accounts/"+h.account+"/balance", nil)
	req.Header.Set("Authorization", "Bearer "+body["access_token"].(string))
	if r, err := http.DefaultClient.Do(req); err != nil || r.StatusCode != 200 {
		t.Fatalf("using the token: %v %v", r.StatusCode, err)
	}
	if resp, body := h.do(t, "POST", "/v1/auth/login", "", `{"email":"ana@example.com","password":"nope"}`, nil); resp.StatusCode != 401 || errCode(body) != "INVALID_CREDENTIALS" {
		t.Fatalf("bad password: %d %v", resp.StatusCode, body)
	}
	limited := false
	for range 10 {
		if resp, _ := h.do(t, "POST", "/v1/auth/login", "", `{"email":"x@example.com","password":"nope"}`, nil); resp.StatusCode == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("login attempts must be rate limited per IP")
	}
}

func TestRouteLabel(t *testing.T) {
	h := newHarness(t, Options{})
	before := testutilCount(t, "GET /v1/accounts/{id}/balance")
	h.do(t, "GET", "/v1/accounts/"+h.account+"/balance", "ana", "", nil)
	if testutilCount(t, "GET /v1/accounts/{id}/balance") != before+1 {
		t.Fatal("metrics must be labelled with the route pattern, not the raw path")
	}
}

func testutilCount(t *testing.T, route string) float64 {
	t.Helper()
	return testutil.ToFloat64(httpRequests.WithLabelValues(route, "200"))
}

type fakeCards struct {
	cardv1.CardServiceClient
	account string
	last    *cardv1.UpdateControlsRequest
	missing string
}

func (f *fakeCards) GetCard(_ context.Context, in *cardv1.GetCardRequest, _ ...grpc.CallOption) (*cardv1.GetCardResponse, error) {
	if in.GetId() == f.missing {
		return nil, status.Error(codes.NotFound, "card")
	}
	return &cardv1.GetCardResponse{Card: &cardv1.Card{Id: in.GetId(), AccountId: f.account}}, nil
}

func (f *fakeCards) UpdateControls(_ context.Context, in *cardv1.UpdateControlsRequest, _ ...grpc.CallOption) (*cardv1.UpdateControlsResponse, error) {
	f.last = in
	return &cardv1.UpdateControlsResponse{Card: &cardv1.Card{Id: in.Id, AccountId: in.AccountId, Controls: &cardv1.Controls{Frozen: in.GetFrozen(), Online: in.GetAllowOnline()}, MonthlyLimit: &commonv1.Money{MinorUnits: in.GetMonthlySpendLimitCents(), Currency: "BRL"}}}, nil
}

func (f *fakeCards) RevealCardDetails(context.Context, *cardv1.RevealCardDetailsRequest, ...grpc.CallOption) (*cardv1.RevealCardDetailsResponse, error) {
	return &cardv1.RevealCardDetailsResponse{Pan: "9999990000000001", Cvv: "123"}, nil
}

func TestRevealRequiresStepUp(t *testing.T) {
	h := newHarness(t, Options{})
	path := "/v1/accounts/" + h.account + "/cards/" + uuid.NewString() + "/reveal"
	if resp, body := h.do(t, "POST", path, "ana", "", nil); resp.StatusCode != 403 || errCode(body) != "STEP_UP_REQUIRED" {
		t.Fatalf("without step-up: %d %v", resp.StatusCode, body)
	}
	if resp, _ := h.do(t, "POST", path, "ana", "", map[string]string{"X-Step-Up-Token": h.stepUp("bruno")}); resp.StatusCode != 403 {
		t.Fatalf("someone else's step-up token: %d", resp.StatusCode)
	}
	if resp, _ := h.do(t, "POST", path, "ana", "", map[string]string{"X-Step-Up-Token": h.sign("ana")}); resp.StatusCode != 403 {
		t.Fatalf("an access token used as step-up: %d", resp.StatusCode)
	}
	resp, body := h.do(t, "POST", path, "ana", "", map[string]string{"X-Step-Up-Token": h.stepUp("ana")})
	if resp.StatusCode != 200 || body["pan"] != "9999990000000001" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("with step-up: %d %v", resp.StatusCode, body)
	}
}

func TestWritesSurviveClientDisconnect(t *testing.T) {
	var postErr, getErr error
	h := observe(slog.New(slog.NewTextHandler(io.Discard, nil)), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			postErr = r.Context().Err()
		} else {
			getErr = r.Context().Err()
		}
	}))
	gone, cancel := context.WithCancel(context.Background())
	cancel() // the client disconnected
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/x", nil).WithContext(gone))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/x", nil).WithContext(gone))
	if postErr != nil || getErr == nil {
		t.Fatalf("post ctx err = %v (want nil), get ctx err = %v (want canceled)", postErr, getErr)
	}
}

func TestCORS(t *testing.T) {
	h := cors([]string{"http://localhost:8082"}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	pre := httptest.NewRequest(http.MethodOptions, "/v1/accounts", nil)
	pre.Header.Set("Origin", "http://localhost:8082")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, pre)
	if rec.Code != http.StatusNoContent || !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Idempotency-Key") {
		t.Fatalf("preflight = %d %v", rec.Code, rec.Header())
	}
	other := httptest.NewRequest(http.MethodGet, "/v1/accounts", nil)
	other.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, other)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Code != http.StatusTeapot {
		t.Fatalf("unlisted origin got %v", rec.Header())
	}
}

type fakeUsers struct{ userv1.UserServiceClient }

func (fakeUsers) ReviewKyc(_ context.Context, in *userv1.ReviewKycRequest, _ ...grpc.CallOption) (*userv1.ReviewKycResponse, error) {
	return &userv1.ReviewKycResponse{Profile: &userv1.Profile{CustomerId: in.GetCustomerId(), KycStatus: "REJECTED"}}, nil
}

func (fakeUsers) ListKycReviews(context.Context, *userv1.ListKycReviewsRequest, ...grpc.CallOption) (*userv1.ListKycReviewsResponse, error) {
	return &userv1.ListKycReviewsResponse{}, nil
}

func TestBackOfficeIsStaffOnly(t *testing.T) {
	h := newHarness(t, Options{})
	resp, body := h.do(t, "GET", "/v1/backoffice/kyc/reviews", "ana", "", nil)
	if resp.StatusCode != http.StatusForbidden || errCode(body) != "STAFF_ONLY" {
		t.Fatalf("customer in the back office: %d %v", resp.StatusCode, body)
	}
	resp, _ = h.do(t, "GET", "/v1/backoffice/kyc/reviews", "", "", map[string]string{"Authorization": "Bearer " + h.analyst("staff-1")})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("analyst: %d", resp.StatusCode)
	}
	resp, body = h.do(t, "GET", "/v1/me", "", "", map[string]string{"Authorization": "Bearer " + h.analyst("staff-1")})
	if resp.StatusCode != http.StatusOK || body["role"] != auth.RoleAnalyst || body["mfa"] != true {
		t.Fatalf("me = %d %v", resp.StatusCode, body)
	}
	// An analyst session without a second factor stays out.
	resp, body = h.do(t, "GET", "/v1/backoffice/kyc/reviews", "", "", map[string]string{"Authorization": "Bearer " + h.analystNoMFA("staff-1")})
	if resp.StatusCode != http.StatusForbidden || errCode(body) != "MFA_REQUIRED" {
		t.Fatalf("analyst without MFA: %d %v", resp.StatusCode, body)
	}
}

// fakeBackOffice records audit events; down makes the trail unavailable.
type fakeBackOffice struct {
	backofficev1.BackOfficeServiceClient
	mu        sync.Mutex
	down      bool
	events    []*backofficev1.RecordAuditRequest
	approvals int
}

func (f *fakeBackOffice) RecordAudit(_ context.Context, in *backofficev1.RecordAuditRequest, _ ...grpc.CallOption) (*backofficev1.RecordAuditResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, status.Error(codes.Unavailable, "down")
	}
	f.events = append(f.events, in)
	return &backofficev1.RecordAuditResponse{Event: &backofficev1.AuditEvent{Seq: int64(len(f.events))}}, nil
}

func (f *fakeBackOffice) RequestApproval(context.Context, *backofficev1.RequestApprovalRequest, ...grpc.CallOption) (*backofficev1.RequestApprovalResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approvals++
	return &backofficev1.RequestApprovalResponse{Approval: &backofficev1.Approval{Id: "ap-1"}}, nil
}

func TestBackOfficeAudit(t *testing.T) {
	h := newHarness(t, Options{})
	staff := map[string]string{"Authorization": "Bearer " + h.analyst("staff-1")}
	// Fail closed: no audit trail, no action (BlockAccount is never reached).
	h.backoffice.down = true
	resp, body := h.do(t, "POST", "/v1/backoffice/accounts/"+h.account+"/block", "", `{"reason":"fraude"}`, staff)
	if resp.StatusCode != http.StatusServiceUnavailable || errCode(body) != "AUDIT_UNAVAILABLE" {
		t.Fatalf("block without the trail: %d %v", resp.StatusCode, body)
	}
	h.backoffice.down = false
	resp, _ = h.do(t, "POST", "/v1/backoffice/kyc/reviews/cust-9", "", `{"approve":false,"reason":"documento ilegível"}`, staff)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kyc decision: %d", resp.StatusCode)
	}
	if len(h.backoffice.events) != 1 || h.backoffice.events[0].GetAction() != "KYC_REJECT" ||
		h.backoffice.events[0].GetActorId() != "staff-1" || h.backoffice.events[0].GetTargetId() != "cust-9" {
		t.Fatalf("audit = %+v", h.backoffice.events)
	}
	// Unblocking goes through four-eyes, and only for a blocked account.
	resp, body = h.do(t, "POST", "/v1/backoffice/accounts/"+h.account+"/unblock", "", `{}`, staff)
	if resp.StatusCode != http.StatusBadRequest || errCode(body) != "REASON_REQUIRED" {
		t.Fatalf("unblock without a reason: %d %v", resp.StatusCode, body)
	}
	resp, body = h.do(t, "POST", "/v1/backoffice/accounts/"+h.account+"/unblock", "", `{"reason":"cliente confirmou"}`, staff)
	if resp.StatusCode != http.StatusUnprocessableEntity || errCode(body) != "ACCOUNT_NOT_BLOCKED" || h.backoffice.approvals != 0 {
		t.Fatalf("unblock an active account: %d %v", resp.StatusCode, body)
	}
}

func TestPatchCardControlsAuthAndOwnership(t *testing.T) {
	h := newHarness(t, Options{})
	id := uuid.NewString()
	paths := []string{"/v1/cards/" + id + "/controls", "/v1/accounts/" + h.account + "/cards/" + id + "/controls"}
	for _, path := range paths {
		for _, tc := range []struct {
			customer string
			want     int
		}{{"", 401}, {"bruno", 404}} {
			resp, _ := h.do(t, "PATCH", path, tc.customer, `{"frozen":true}`, nil)
			if resp.StatusCode != tc.want || h.cards.last != nil {
				t.Fatalf("ownership: %d", resp.StatusCode)
			}
		}
		resp, body := h.do(t, "PATCH", path, "ana", `{"frozen":false,"allow_online":false,"monthly_spend_limit_cents":1234}`, nil)
		if resp.StatusCode != 200 || body["monthly_spend_limit_cents"] != float64(1234) {
			t.Fatalf("patch: %d %v", resp.StatusCode, body)
		}
		req := h.cards.last
		if req.Id != id || req.AccountId != h.account || req.Frozen == nil || *req.Frozen || req.AllowOnline == nil || *req.AllowOnline || req.AllowInternational != nil || req.AllowContactless != nil || req.MonthlySpendLimitCents == nil {
			t.Fatalf("forwarded: %+v", req)
		}
		h.cards.last = nil
	}
	h.cards.missing = id
	if resp, _ := h.do(t, "PATCH", paths[0], "ana", `{}`, nil); resp.StatusCode != 404 {
		t.Fatalf("missing: %d", resp.StatusCode)
	}
	if resp, _ := h.do(t, "PATCH", "/v1/cards/invalid/controls", "ana", `{}`, nil); resp.StatusCode != 404 {
		t.Fatalf("invalid: %d", resp.StatusCode)
	}
}

func TestPatchCardControlsRejectsMalformedBody(t *testing.T) {
	h := newHarness(t, Options{})
	path := "/v1/cards/" + uuid.NewString() + "/controls"
	for _, body := range []string{`{"frozen":"true"}`, `{"monthly_spend_limit_cents":1.5}`, `{"unknown":true}`} {
		if resp, _ := h.do(t, "PATCH", path, "ana", body, nil); resp.StatusCode != 400 || h.cards.last != nil {
			t.Fatalf("invalid body: %d", resp.StatusCode)
		}
	}
}
