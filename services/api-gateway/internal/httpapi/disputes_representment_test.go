package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	backofficev1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/backoffice/v1"
	cardv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/card/v1"
	commonv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/common/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/api-gateway/internal/auth"
)

type fakeBackofficeAudit struct {
	backofficev1.BackOfficeServiceClient
	failErr error
	actions []string
}

func (f *fakeBackofficeAudit) RecordAudit(_ context.Context, in *backofficev1.RecordAuditRequest, _ ...grpc.CallOption) (*backofficev1.RecordAuditResponse, error) {
	if f.failErr != nil {
		return nil, f.failErr
	}
	f.actions = append(f.actions, in.GetAction())
	return &backofficev1.RecordAuditResponse{}, nil
}

type fakeCardsDB49 struct {
	cardv1.CardServiceClient
	disputeID       string
	accountID       string
	evidenceID      string
	lastMD          metadata.MD
	repCalls        int
	arbStartCalls   int
	arbDecideCalls  int
	listEvCalls     int
	getEvCalls      int
	evidenceContent []byte
}

func (f *fakeCardsDB49) GetDispute(_ context.Context, in *cardv1.GetDisputeRequest, _ ...grpc.CallOption) (*cardv1.GetDisputeResponse, error) {
	return &cardv1.GetDisputeResponse{Dispute: &cardv1.Dispute{
		Id: in.GetId(), AccountId: f.accountID,
		Amount:    &commonv1.Money{MinorUnits: 5000, Currency: "BRL"},
		Status:    cardv1.DisputeStatus_DISPUTE_STATUS_WON,
		CaseStage: cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_CHARGEBACK_DECIDED,
		CreatedAt: timestamppb.Now(), PurchasedAt: timestamppb.Now(),
	}}, nil
}

func (f *fakeCardsDB49) SubmitRepresentment(ctx context.Context, in *cardv1.SubmitRepresentmentRequest, _ ...grpc.CallOption) (*cardv1.SubmitRepresentmentResponse, error) {
	f.repCalls++
	f.lastMD, _ = metadata.FromOutgoingContext(ctx)
	return &cardv1.SubmitRepresentmentResponse{
		Dispute: &cardv1.Dispute{
			Id: in.GetId(), AccountId: f.accountID,
			Amount:          &commonv1.Money{MinorUnits: 5000, Currency: "BRL"},
			Status:          cardv1.DisputeStatus_DISPUTE_STATUS_WON,
			CaseStage:       cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_REPRESENTMENT,
			RepresentmentBy: in.GetAnalystId(), RepresentmentReason: in.GetReason(),
			RepresentmentAt: timestamppb.Now(), CreatedAt: timestamppb.Now(), PurchasedAt: timestamppb.Now(),
			Version: 3,
		},
		Evidence: []*cardv1.DisputeEvidence{{
			Id: f.evidenceID, DisputeId: in.GetId(), Filename: "doc.pdf",
			MimeType: "application/pdf", SizeBytes: 12, Sha256: "abc", UploadedBy: in.GetAnalystId(), CreatedAt: timestamppb.Now(),
		}},
	}, nil
}

func (f *fakeCardsDB49) StartArbitration(ctx context.Context, in *cardv1.StartArbitrationRequest, _ ...grpc.CallOption) (*cardv1.StartArbitrationResponse, error) {
	f.arbStartCalls++
	f.lastMD, _ = metadata.FromOutgoingContext(ctx)
	return &cardv1.StartArbitrationResponse{Dispute: &cardv1.Dispute{
		Id: in.GetId(), AccountId: f.accountID,
		Amount:    &commonv1.Money{MinorUnits: 5000, Currency: "BRL"},
		Status:    cardv1.DisputeStatus_DISPUTE_STATUS_WON,
		CaseStage: cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_ARBITRATION,
		CreatedAt: timestamppb.Now(), PurchasedAt: timestamppb.Now(), Version: 4,
	}}, nil
}

func (f *fakeCardsDB49) DecideArbitration(ctx context.Context, in *cardv1.DecideArbitrationRequest, _ ...grpc.CallOption) (*cardv1.DecideArbitrationResponse, error) {
	f.arbDecideCalls++
	f.lastMD, _ = metadata.FromOutgoingContext(ctx)
	return &cardv1.DecideArbitrationResponse{Dispute: &cardv1.Dispute{
		Id: in.GetId(), AccountId: f.accountID,
		Amount:       &commonv1.Money{MinorUnits: 5000, Currency: "BRL"},
		Status:       cardv1.DisputeStatus_DISPUTE_STATUS_WON,
		CaseStage:    cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_FINAL,
		FinalOutcome: cardv1.DisputeFinalOutcome_DISPUTE_FINAL_OUTCOME_LOST,
		CreatedAt:    timestamppb.Now(), PurchasedAt: timestamppb.Now(), Version: 5,
	}}, nil
}

func (f *fakeCardsDB49) ListDisputeEvidence(ctx context.Context, in *cardv1.ListDisputeEvidenceRequest, _ ...grpc.CallOption) (*cardv1.ListDisputeEvidenceResponse, error) {
	f.listEvCalls++
	f.lastMD, _ = metadata.FromOutgoingContext(ctx)
	return &cardv1.ListDisputeEvidenceResponse{
		Evidence: []*cardv1.DisputeEvidence{{
			Id: f.evidenceID, DisputeId: in.GetDisputeId(), Filename: "doc.pdf",
			MimeType: "application/pdf", SizeBytes: 12, Sha256: "abc", UploadedBy: "analyst-1", CreatedAt: timestamppb.Now(),
		}},
		NextCursor: "cur-1",
	}, nil
}

func (f *fakeCardsDB49) GetDisputeEvidence(ctx context.Context, in *cardv1.GetDisputeEvidenceRequest, _ ...grpc.CallOption) (*cardv1.GetDisputeEvidenceResponse, error) {
	f.getEvCalls++
	f.lastMD, _ = metadata.FromOutgoingContext(ctx)
	return &cardv1.GetDisputeEvidenceResponse{
		Metadata: &cardv1.DisputeEvidence{Id: in.GetEvidenceId(), DisputeId: in.GetDisputeId(), MimeType: "application/pdf"},
		Content:  f.evidenceContent,
	}, nil
}

func TestBackofficeDB49RoutesAndSecurity(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwk := auth.JWK{Kid: "test", Kty: "OKP", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(pub)}
	verifier := auth.NewVerifier(func(context.Context) ([]auth.JWK, error) { return []auth.JWK{jwk}, nil })
	sign := func(sub, role string, mfa bool) string {
		var amr []string
		if mfa {
			amr = []string{"otp"}
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, struct {
			jwt.RegisteredClaims
			Role string   `json:"role,omitempty"`
			AMR  []string `json:"amr,omitempty"`
		}{jwt.RegisteredClaims{
			Subject: sub, Issuer: auth.Issuer, Audience: jwt.ClaimStrings{auth.Audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		}, role, amr})
		tok.Header["kid"] = "test"
		s, _ := tok.SignedString(priv)
		return s
	}

	disputeID := uuid.NewString()
	accountID := uuid.NewString()
	evidenceID := uuid.NewString()
	cards := &fakeCardsDB49{disputeID: disputeID, accountID: accountID, evidenceID: evidenceID, evidenceContent: []byte("%PDF-1.4\ntest")}
	bo := &fakeBackofficeAudit{}

	a := New(Clients{Cards: cards, BackOffice: bo},
		verifier,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{},
	)
	h := a.Handler()

	do := func(method, path, token, contentType string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, body)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	custTok := sign("cust-1", "", true)
	noMFATok := sign("analyst-1", auth.RoleAnalyst, false)
	staffTok := sign("analyst-1", auth.RoleAnalyst, true)

	// Customer and non-MFA staff are rejected.
	if rec := do("POST", "/v1/backoffice/disputes/"+disputeID+"/arbitration", custTok, "application/json", strings.NewReader(`{"reason":"x"}`), map[string]string{"Idempotency-Key": "key-12345678"}); rec.Code != http.StatusForbidden {
		t.Fatalf("customer got %d, want 403", rec.Code)
	}
	if rec := do("POST", "/v1/backoffice/disputes/"+disputeID+"/arbitration", noMFATok, "application/json", strings.NewReader(`{"reason":"x"}`), map[string]string{"Idempotency-Key": "key-12345678"}); rec.Code != http.StatusForbidden {
		t.Fatalf("non-MFA analyst got %d, want 403", rec.Code)
	}
	// Missing Idempotency-Key -> 400.
	if rec := do("POST", "/v1/backoffice/disputes/"+disputeID+"/arbitration", staffTok, "application/json", strings.NewReader(`{"reason":"x"}`), nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing key got %d, want 400", rec.Code)
	}

	// Audit failure fails closed before calling card-service.
	bo.failErr = status.Error(codes.Unavailable, "audit down")
	if rec := do("GET", "/v1/backoffice/disputes/"+disputeID+"/evidence", staffTok, "", nil, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("audit failure got %d, want 503", rec.Code)
	}
	if cards.listEvCalls != 0 {
		t.Fatalf("card-service was called despite audit failure")
	}
	bo.failErr = nil

	// Multipart representment upload.
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	_ = mw.WriteField("reason", "comprovante de entrega")
	fw, _ := mw.CreateFormFile("evidence", "receipt.pdf")
	_, _ = fw.Write([]byte("%PDF-1.4\nhello"))
	_ = mw.Close()
	rec := do("POST", "/v1/backoffice/disputes/"+disputeID+"/representment", staffTok, mw.FormDataContentType(), &mbuf, map[string]string{"Idempotency-Key": "rep-key-0001"})
	if rec.Code != http.StatusOK || cards.repCalls != 1 {
		t.Fatalf("multipart representment: %d %s", rec.Code, rec.Body.String())
	}
	if vals := cards.lastMD.Get("x-staff-mfa"); len(vals) == 0 || vals[0] != "true" {
		t.Fatalf("missing x-staff-mfa metadata: %v", cards.lastMD)
	}

	// JSON representment upload.
	jbody, _ := json.Marshal(map[string]any{
		"reason": "json",
		"evidence": []map[string]string{{
			"filename": "doc.pdf",
			"content":  base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\n")),
		}},
	})
	if rec := do("POST", "/v1/backoffice/disputes/"+disputeID+"/representment", staffTok, "application/json", bytes.NewReader(jbody), map[string]string{"Idempotency-Key": "rep-key-0002"}); rec.Code != http.StatusOK {
		t.Fatalf("json representment: %d %s", rec.Code, rec.Body.String())
	}

	// Start and decide arbitration.
	if rec := do("POST", "/v1/backoffice/disputes/"+disputeID+"/arbitration", staffTok, "application/json", strings.NewReader(`{"reason":"escalar"}`), map[string]string{"Idempotency-Key": "arb-key-0001"}); rec.Code != http.StatusOK {
		t.Fatalf("start arbitration: %d", rec.Code)
	}
	if rec := do("POST", "/v1/backoffice/disputes/"+disputeID+"/arbitration/decide", staffTok, "application/json", strings.NewReader(`{"won":false,"reason":"bandeira"}`), map[string]string{"Idempotency-Key": "dec-key-0001"}); rec.Code != http.StatusOK {
		t.Fatalf("decide arbitration: %d", rec.Code)
	}

	// Evidence download sets strict security headers and audits the read.
	dl := do("GET", "/v1/backoffice/disputes/"+disputeID+"/evidence/"+evidenceID, staffTok, "", nil, nil)
	if dl.Code != http.StatusOK {
		t.Fatalf("download: %d", dl.Code)
	}
	if dl.Header().Get("X-Content-Type-Options") != "nosniff" ||
		dl.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(dl.Header().Get("Content-Security-Policy"), "sandbox") ||
		!strings.Contains(dl.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("unexpected security headers: %v", dl.Header())
	}
}

func TestCustomerDisputeJSONHidesStaffFields(t *testing.T) {
	now := timestamppb.Now()
	d := &cardv1.Dispute{
		Id: "d1", Status: cardv1.DisputeStatus_DISPUTE_STATUS_WON, DecidedBy: "staff-1", DecisionReason: "ok",
		CaseStage: cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_FINAL, FinalOutcome: cardv1.DisputeFinalOutcome_DISPUTE_FINAL_OUTCOME_LOST,
		RepresentmentBy: "staff-2", RepresentmentReason: "nf", RepresentmentAt: now,
		ArbitrationBy: "staff-3", ArbitrationReason: "escalar", ArbitratedAt: now,
		FinalDecidedBy: "staff-4", FinalDecisionReason: "interno", FinalDecidedAt: now, Version: 5,
	}
	cust := customerDisputeJSON(d)
	for _, k := range []string{"decided_by", "representment_by", "representment_reason", "arbitration_by", "arbitration_reason",
		"final_decided_by", "final_decision_reason", "final_decided_at", "version"} {
		if _, ok := cust[k]; ok {
			t.Errorf("customer JSON leaks %q", k)
		}
	}
	if cust["case_stage"] != "FINAL" || cust["final_outcome"] != "LOST" || cust["status"] != "WON" {
		t.Fatalf("customer JSON lost public fields: %v", cust)
	}
	staff := disputeJSON(d)
	for _, k := range []string{"decided_by", "representment_by", "arbitration_by", "final_decided_by", "final_decision_reason"} {
		if _, ok := staff[k]; !ok {
			t.Errorf("staff JSON missing %q", k)
		}
	}
	p := purchaseJSON(&cardv1.Authorization{Dispute: d})
	if _, ok := p["dispute"].(map[string]any)["final_decided_by"]; ok {
		t.Fatal("purchase JSON leaks final_decided_by")
	}
}
