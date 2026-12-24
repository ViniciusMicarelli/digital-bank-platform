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
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/account/v1"
	cardv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/card/v1"
	commonv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/common/v1"
	statementv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/statement/v1"
	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/api-gateway/internal/auth"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/api-gateway/internal/ratelimit"
)

// fakeConsentUsers behaves like user-service for the cases the gateway maps.
type fakeConsentUsers struct {
	userv1.UserServiceClient
	mu       sync.Mutex
	consents map[string]*userv1.Consent // id -> consent
	tokens   map[string]string          // token -> id
	keys     map[string]string          // customer:key -> id
	authCall int
}

func newFakeConsentUsers() *fakeConsentUsers {
	return &fakeConsentUsers{consents: map[string]*userv1.Consent{}, tokens: map[string]string{}, keys: map[string]string{}}
}

func (f *fakeConsentUsers) ListConsentApps(context.Context, *userv1.ListConsentAppsRequest, ...grpc.CallOption) (*userv1.ListConsentAppsResponse, error) {
	return &userv1.ListConsentAppsResponse{Apps: []*userv1.ConsentApp{{Id: "app-poupamais", Name: "PoupaMais", Scopes: []string{"BALANCE", "STATEMENT"}}}}, nil
}

func (f *fakeConsentUsers) CreateConsent(_ context.Context, in *userv1.CreateConsentRequest, _ ...grpc.CallOption) (*userv1.CreateConsentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fp := in.GetAppId() + in.GetAccountId() + strings.Join(in.GetScopes(), ",") + string(rune(in.GetExpiresInDays()))
	if id, ok := f.keys[in.GetCustomerId()+":"+in.GetIdempotencyKey()]; ok {
		c := f.consents[id]
		if c.GetCustomerId()+"|"+fpOf(c) != in.GetCustomerId()+"|"+fp {
			return nil, grpcserver.Error(codes.AlreadyExists, "IDEMPOTENCY_CONFLICT", "other request")
		}
		return &userv1.CreateConsentResponse{Consent: proto.Clone(c).(*userv1.Consent)}, nil
	}
	if in.GetExpiresInDays() > 90 {
		return nil, grpcserver.Error(codes.FailedPrecondition, "CONSENT_TERM_TOO_LONG", "at most 90 days")
	}
	id := uuid.NewString()
	token := "mbc_" + strings.ReplaceAll(id, "-", "") + "0123456789abcdefghij"[:11]
	c := &userv1.Consent{Id: id, CustomerId: in.GetCustomerId(), App: &userv1.ConsentApp{Id: in.GetAppId(), Name: "PoupaMais"},
		AccountId: in.GetAccountId(), Scopes: in.GetScopes(), Status: "ACTIVE", CreatedAt: timestamppb.Now(), ExpiresAt: timestamppb.Now(), Token: token}
	c.ExpiresAt = timestamppb.New(time.Now().AddDate(0, 0, int(in.GetExpiresInDays())))
	f.consents[id], f.tokens[token], f.keys[in.GetCustomerId()+":"+in.GetIdempotencyKey()] = c, id, id
	fpStore[id] = fp
	return &userv1.CreateConsentResponse{Consent: proto.Clone(c).(*userv1.Consent)}, nil
}

var fpStore = map[string]string{}

func fpOf(c *userv1.Consent) string { return fpStore[c.GetId()] }

func (f *fakeConsentUsers) own(customer, id string) (*userv1.Consent, error) {
	c, ok := f.consents[id]
	if !ok || c.GetCustomerId() != customer {
		return nil, grpcserver.Error(codes.NotFound, "NOT_FOUND", "consent not found")
	}
	return c, nil
}

func strip(c *userv1.Consent) *userv1.Consent {
	cc := proto.Clone(c).(*userv1.Consent)
	cc.Token = ""
	return cc
}

func (f *fakeConsentUsers) ListConsents(_ context.Context, in *userv1.ListConsentsRequest, _ ...grpc.CallOption) (*userv1.ListConsentsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &userv1.ListConsentsResponse{}
	for _, c := range f.consents {
		if c.GetCustomerId() == in.GetCustomerId() {
			out.Consents = append(out.Consents, strip(c))
		}
	}
	return out, nil
}

func (f *fakeConsentUsers) GetConsent(_ context.Context, in *userv1.GetConsentRequest, _ ...grpc.CallOption) (*userv1.GetConsentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, err := f.own(in.GetCustomerId(), in.GetConsentId())
	if err != nil {
		return nil, err
	}
	return &userv1.GetConsentResponse{Consent: strip(c)}, nil
}

func (f *fakeConsentUsers) RevokeConsent(_ context.Context, in *userv1.RevokeConsentRequest, _ ...grpc.CallOption) (*userv1.RevokeConsentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, err := f.own(in.GetCustomerId(), in.GetConsentId())
	if err != nil {
		return nil, err
	}
	c.Status, c.RevokedAt = "REVOKED", timestamppb.Now()
	return &userv1.RevokeConsentResponse{Consent: strip(c)}, nil
}

func (f *fakeConsentUsers) AuthorizeConsent(_ context.Context, in *userv1.AuthorizeConsentRequest, _ ...grpc.CallOption) (*userv1.AuthorizeConsentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authCall++
	id, ok := f.tokens[in.GetToken()]
	if !ok {
		return nil, grpcserver.Error(codes.Unauthenticated, "INVALID_CONSENT_TOKEN", "unknown consent token")
	}
	c := f.consents[id]
	switch c.GetStatus() {
	case "REVOKED":
		return nil, grpcserver.Error(codes.Unauthenticated, "CONSENT_REVOKED", "revoked")
	case "EXPIRED":
		return nil, grpcserver.Error(codes.Unauthenticated, "CONSENT_EXPIRED", "expired")
	}
	for _, s := range c.GetScopes() {
		if s == in.GetScope() {
			return &userv1.AuthorizeConsentResponse{ConsentId: id, CustomerId: c.GetCustomerId(), AccountId: c.GetAccountId()}, nil
		}
	}
	return nil, grpcserver.Error(codes.PermissionDenied, "INSUFFICIENT_SCOPE", "scope not granted")
}

type openAccounts struct {
	accountv1.AccountServiceClient
	owners   map[string]string
	statuses map[string]accountv1.AccountStatus
	asked    []string
}

func (f *openAccounts) GetAccount(_ context.Context, in *accountv1.GetAccountRequest, _ ...grpc.CallOption) (*accountv1.GetAccountResponse, error) {
	owner, ok := f.owners[in.GetId()]
	if !ok {
		return nil, grpcserver.Error(codes.NotFound, "NOT_FOUND", "account")
	}
	state := accountv1.AccountStatus_ACCOUNT_STATUS_ACTIVE
	if v, ok := f.statuses[in.GetId()]; ok {
		state = v
	}
	return &accountv1.GetAccountResponse{Account: &accountv1.Account{Id: in.GetId(), CustomerId: owner, Status: state, HolderName: "Ana Souza"}}, nil
}

func (f *openAccounts) GetBalance(_ context.Context, in *accountv1.GetBalanceRequest, _ ...grpc.CallOption) (*accountv1.GetBalanceResponse, error) {
	f.asked = append(f.asked, in.GetAccountId())
	minor := int64(1050)
	if f.owners[in.GetAccountId()] == "bia" {
		minor = 99900
	}
	m := &commonv1.Money{MinorUnits: minor, Currency: "BRL"}
	return &accountv1.GetBalanceResponse{Available: m, Posted: m, Pending: &commonv1.Money{Currency: "BRL"}}, nil
}

type openStatement struct {
	statementv1.StatementServiceClient
	asked []string
}

func (f *openStatement) ListFeed(_ context.Context, in *statementv1.ListFeedRequest, _ ...grpc.CallOption) (*statementv1.ListFeedResponse, error) {
	f.asked = append(f.asked, in.GetAccountId())
	return &statementv1.ListFeedResponse{NextPageToken: "n1", Items: []*statementv1.FeedItem{{
		Id: "i1", TransactionId: "tx-secret", Type: "PIX_OUT", Direction: statementv1.Direction_DIRECTION_DEBIT,
		Amount: &commonv1.Money{MinorUnits: 500, Currency: "BRL"}, CounterpartyName: "Bruno",
		Description: "aluguel do CPF 529.982.247-25", EndToEndId: "E123456789", OccurredAt: timestamppb.Now()}}}, nil
}

type openCards struct{ cardv1.CardServiceClient }

func (openCards) ListCards(context.Context, *cardv1.ListCardsRequest, ...grpc.CallOption) (*cardv1.ListCardsResponse, error) {
	return &cardv1.ListCardsResponse{Cards: []*cardv1.Card{{Id: "c1", Kind: cardv1.CardKind_CARD_KIND_VIRTUAL, Status: cardv1.CardStatus_CARD_STATUS_ACTIVE,
		Last4: "4242", ExpiryMonth: 12, ExpiryYear: 2031, HolderName: "ANA SOUZA", Controls: &cardv1.Controls{Online: true},
		MonthlyLimit: &commonv1.Money{MinorUnits: 100000, Currency: "BRL"}}}}, nil
}

func TestConsentsGateway(t *testing.T) {
	users, accA, accB := newFakeConsentUsers(), uuid.NewString(), uuid.NewString()
	accounts := &openAccounts{owners: map[string]string{accA: "ana", accB: "bia"}}
	stmt := &openStatement{}
	srv, sign, stepUp := serverWith(t, Clients{Accounts: accounts, Users: users, Statement: stmt, Cards: openCards{}}, Options{Limiter: ratelimit.NewMemory(1000, 1000)})

	do := func(method, path, bearer, body string, headers map[string]string) (*http.Response, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		if out == nil {
			out = map[string]any{}
		}
		out["_raw"] = string(raw)
		return resp, out
	}
	grant := func(who, acc, key string, days int, scopes string) (*http.Response, map[string]any) {
		return do("POST", "/v1/consents", sign(who), `{"app_id":"app-poupamais","account_id":"`+acc+`","scopes":[`+scopes+`],"expires_in_days":`+itoa(days)+`}`,
			map[string]string{"Idempotency-Key": key, "X-Step-Up-Token": stepUp(who)})
	}

	// Grant requires fresh confirmation for the same customer; revoke does not.
	for _, step := range []string{"", sign("ana"), stepUp("bia")} {
		if resp, body := do("POST", "/v1/consents", sign("ana"), `{}`, map[string]string{"X-Step-Up-Token": step}); resp.StatusCode != 403 || errCode(body) != "STEP_UP_REQUIRED" {
			t.Fatalf("step-up: %d %v", resp.StatusCode, body)
		}
	}
	// Grant: key required, account must be the caller's, term at most 90 days.
	if resp, body := do("POST", "/v1/consents", sign("ana"), `{}`, map[string]string{"X-Step-Up-Token": stepUp("ana")}); resp.StatusCode != 400 || errCode(body) != "IDEMPOTENCY_KEY_REQUIRED" {
		t.Fatalf("no key: %d %v", resp.StatusCode, body)
	}
	if resp, body := grant("ana", accB, "key-ana-0001", 30, `"BALANCE"`); resp.StatusCode != 404 {
		t.Fatalf("someone else's account: %d %v", resp.StatusCode, body)
	}
	if resp, body := grant("ana", accA, "key-ana-0002", 91, `"BALANCE"`); resp.StatusCode != 422 || errCode(body) != "CONSENT_TERM_TOO_LONG" {
		t.Fatalf("91 days: %d %v", resp.StatusCode, body)
	}
	resp, c := grant("ana", accA, "key-ana-0003", 30, `"BALANCE","STATEMENT"`)
	token, _ := c["token"].(string)
	id, _ := c["id"].(string)
	if resp.StatusCode != 201 || token == "" || c["simulated"] != true || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("grant: %d %v", resp.StatusCode, c)
	}
	if resp, again := grant("ana", accA, "key-ana-0003", 30, `"BALANCE","STATEMENT"`); resp.StatusCode != 201 || again["id"] != id || again["token"] != token {
		t.Fatalf("replay: %d %v", resp.StatusCode, again)
	}
	if resp, body := grant("ana", accA, "key-ana-0003", 31, `"BALANCE","STATEMENT"`); resp.StatusCode != 409 || errCode(body) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("same key, other body: %d %v", resp.StatusCode, body)
	}
	// The same key of another customer is another key.
	if resp, other := grant("bia", accB, "key-ana-0003", 30, `"BALANCE"`); resp.StatusCode != 201 || other["id"] == id {
		t.Fatalf("bia with ana's key: %d %v", resp.StatusCode, other)
	}

	for _, state := range []accountv1.AccountStatus{accountv1.AccountStatus_ACCOUNT_STATUS_BLOCKED, accountv1.AccountStatus_ACCOUNT_STATUS_CLOSED} {
		accounts.statuses = map[string]accountv1.AccountStatus{accA: state}
		for _, path := range []string{"balance", "statement", "cards"} {
			// Cards remains scope-denied on this consent; it cannot disclose data either.
			resp, _ := do("GET", "/v1/open/"+path, token, "", nil)
			if resp.StatusCode != 403 {
				t.Fatalf("inactive %s: %d", path, resp.StatusCode)
			}
		}
		if resp, body := grant("ana", accA, "blocked-key-0001", 30, `"BALANCE"`); resp.StatusCode != 403 || errCode(body) != "ACCOUNT_NOT_ACTIVE" {
			t.Fatalf("inactive grant: %d %v", resp.StatusCode, body)
		}
	}
	accounts.statuses = nil

	// The token never comes back on reads of the consent.
	for _, p := range []string{"/v1/consents", "/v1/consents/" + id} {
		if _, body := do("GET", p, sign("ana"), "", nil); strings.Contains(body["_raw"].(string), token) {
			t.Fatalf("%s leaks the token", p)
		}
	}
	// Isolation: bia sees and touches nothing of ana's.
	if resp, _ := do("GET", "/v1/consents/"+id, sign("bia"), "", nil); resp.StatusCode != 404 {
		t.Fatalf("bia reads ana's consent: %d", resp.StatusCode)
	}
	if resp, _ := do("POST", "/v1/consents/"+id+"/revoke", sign("bia"), "", map[string]string{"Idempotency-Key": "key-bia-rev1"}); resp.StatusCode != 404 {
		t.Fatalf("bia revokes ana's consent: %d", resp.StatusCode)
	}

	// Open reads: the right account, nothing sensitive, own answers.
	resp, bal := do("GET", "/v1/open/balance", token, "", nil)
	if resp.StatusCode != 200 || bal["account_id"] != accA || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Simulated") != "true" {
		t.Fatalf("balance: %d %v", resp.StatusCode, bal)
	}
	if accounts.asked[len(accounts.asked)-1] != accA {
		t.Fatal("the open read must use the consent's account")
	}
	resp, st := do("GET", "/v1/open/statement?limit=5", token, "", nil)
	raw := st["_raw"].(string)
	if resp.StatusCode != 200 || strings.Contains(raw, "tx-secret") || strings.Contains(raw, "E123456789") || strings.Contains(raw, "529.982") || !strings.Contains(raw, "Bruno") {
		t.Fatalf("statement: %d %s", resp.StatusCode, raw)
	}
	// Scope not granted: 403 (CARDS_MASKED was never granted).
	if resp, body := do("GET", "/v1/open/cards", token, "", nil); resp.StatusCode != 403 || errCode(body) != "INSUFFICIENT_SCOPE" {
		t.Fatalf("cards without scope: %d %v", resp.StatusCode, body)
	}
	// Unknown / missing / customer JWT used as a consent token: 401.
	for name, bearer := range map[string]string{"none": "", "unknown": "mbc_" + strings.Repeat("a", 43), "customer jwt": sign("ana")} {
		if resp, body := do("GET", "/v1/open/balance", bearer, "", nil); resp.StatusCode != 401 || errCode(body) != "INVALID_CONSENT_TOKEN" {
			t.Fatalf("%s: %d %v", name, resp.StatusCode, body)
		}
	}
	// A consent token is not a customer credential.
	if resp, _ := do("GET", "/v1/consents", token, "", nil); resp.StatusCode != 401 {
		t.Fatalf("consent token on a customer endpoint: %d", resp.StatusCode)
	}
	// Open endpoints are read-only.
	if resp, _ := do("POST", "/v1/open/balance", token, "{}", nil); resp.StatusCode != 405 && resp.StatusCode != 404 {
		t.Fatalf("POST on an open endpoint: %d", resp.StatusCode)
	}

	// Revoke: immediate, and the next read is 401.
	if resp, body := do("POST", "/v1/consents/"+id+"/revoke", sign("ana"), `{"reason":"x"}`, map[string]string{"Idempotency-Key": "key-ana-rev1"}); resp.StatusCode != 400 {
		t.Fatalf("revoke with free text: %d %v", resp.StatusCode, body)
	}
	if resp, body := do("POST", "/v1/consents/"+id+"/revoke", sign("ana"), "", map[string]string{"Idempotency-Key": "key-ana-rev1"}); resp.StatusCode != 200 || body["status"] != "REVOKED" {
		t.Fatalf("revoke: %d %v", resp.StatusCode, body)
	}
	if resp, body := do("GET", "/v1/open/balance", token, "", nil); resp.StatusCode != 401 || errCode(body) != "CONSENT_REVOKED" {
		t.Fatalf("after revoke: %d %v", resp.StatusCode, body)
	}
	before := users.authCall
	do("GET", "/v1/open/balance", token, "", nil)
	if users.authCall != before+1 {
		t.Fatal("every read must be decided by user-service (no cache)")
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestOpenReadsAreRateLimited(t *testing.T) {
	users := newFakeConsentUsers()
	acc := uuid.NewString()
	accounts := &openAccounts{owners: map[string]string{acc: "ana"}}
	srv, sign, stepUp := serverWith(t, Clients{Accounts: accounts, Users: users, Statement: &openStatement{}, Cards: openCards{}}, Options{Limiter: ratelimit.NewMemory(1, 3)})
	req, _ := http.NewRequest("POST", srv.URL+"/v1/consents", strings.NewReader(`{"app_id":"app-poupamais","account_id":"`+acc+`","scopes":["BALANCE"],"expires_in_days":5}`))
	req.Header.Set("Authorization", "Bearer "+sign("ana"))
	req.Header.Set("Idempotency-Key", "key-rate-0001")
	req.Header.Set("X-Step-Up-Token", stepUp("ana"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&c)
	resp.Body.Close()
	token := c["token"].(string)

	var got429 bool
	for range 20 {
		r, _ := http.NewRequest("GET", srv.URL+"/v1/open/balance", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 429 {
			got429 = resp.Header.Get("Retry-After") != ""
			break
		}
	}
	if !got429 {
		t.Fatal("a burst of reads must hit the rate limit")
	}
}

// serverWith runs the API with the given clients and returns a customer-token signer.
func serverWith(t *testing.T, c Clients, opts Options) (*httptest.Server, func(string) string, func(string) string) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	jwk := auth.JWK{Kid: "test", Kty: "OKP", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(pub)}
	verifier := auth.NewVerifier(func(context.Context) ([]auth.JWK, error) { return []auth.JWK{jwk}, nil })
	signFor := func(audience string) func(string) string {
		return func(sub string) string {
			tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.RegisteredClaims{
				Subject: sub, Issuer: auth.Issuer, Audience: jwt.ClaimStrings{audience},
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
			})
			tok.Header["kid"] = "test"
			s, _ := tok.SignedString(priv)
			return s
		}
	}
	api := New(c, verifier, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
	srv := httptest.NewServer(api.Handler())
	t.Cleanup(srv.Close)
	return srv, signFor(auth.Audience), signFor(auth.StepUpAudience)
}

// Unknown tokens share only the IP limiter; they never create consent buckets.
type recordingConsentLimiter struct{ keys []string }

func (l *recordingConsentLimiter) Allow(_ context.Context, key string) bool {
	l.keys = append(l.keys, key)
	return true
}
func TestUnknownConsentTokensDoNotAllocateBuckets(t *testing.T) {
	users := newFakeConsentUsers()
	lim := &recordingConsentLimiter{}
	api := New(Clients{Users: users}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Limiter: lim})
	h := api.openRead("BALANCE", func(http.ResponseWriter, *http.Request, *userv1.AuthorizeConsentResponse) {
		t.Fatal("unknown token allowed")
	})
	for range 100 {
		r := httptest.NewRequest("GET", "/v1/open/balance", nil)
		r.Header.Set("Authorization", "Bearer mbc_"+uuid.NewString())
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != 401 {
			t.Fatalf("unknown token: %d", w.Code)
		}
	}
	if len(lim.keys) != 100 {
		t.Fatalf("buckets touched: %d", len(lim.keys))
	}
	for _, key := range lim.keys {
		if !strings.HasPrefix(key, "openip:") {
			t.Fatalf("untrusted bucket: %s", key)
		}
	}
}
