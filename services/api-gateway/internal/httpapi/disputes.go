package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc/metadata"

	accountv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/account/v1"
	cardv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/card/v1"
)

func disputeJSON(d *cardv1.Dispute) map[string]any {
	out := map[string]any{
		"id": d.GetId(), "authorization_id": d.GetAuthorizationId(), "card_id": d.GetCardId(), "account_id": d.GetAccountId(),
		"reason": strings.TrimPrefix(d.GetReason().String(), "DISPUTE_REASON_"), "amount": moneyJSON(d.GetAmount()),
		"description": d.GetDescription(), "status": strings.TrimPrefix(d.GetStatus().String(), "DISPUTE_STATUS_"),
		"decided_by": d.GetDecidedBy(), "decision_reason": d.GetDecisionReason(), "created_at": ts(d.GetCreatedAt()),
		"merchant_name": d.GetMerchantName(), "purchased_at": ts(d.GetPurchasedAt()),
	}
	if d.GetDecidedAt() != nil {
		out["decided_at"] = ts(d.GetDecidedAt())
	}
	if d.GetCaseStage() != cardv1.DisputeCaseStage_DISPUTE_CASE_STAGE_UNSPECIFIED {
		out["case_stage"] = strings.TrimPrefix(d.GetCaseStage().String(), "DISPUTE_CASE_STAGE_")
	}
	if d.GetFinalOutcome() != cardv1.DisputeFinalOutcome_DISPUTE_FINAL_OUTCOME_UNSPECIFIED {
		out["final_outcome"] = strings.TrimPrefix(d.GetFinalOutcome().String(), "DISPUTE_FINAL_OUTCOME_")
	}
	if d.GetRepresentmentBy() != "" {
		out["representment_by"] = d.GetRepresentmentBy()
		out["representment_reason"] = d.GetRepresentmentReason()
		out["representment_at"] = ts(d.GetRepresentmentAt())
	}
	if d.GetArbitrationBy() != "" {
		out["arbitration_by"] = d.GetArbitrationBy()
		out["arbitration_reason"] = d.GetArbitrationReason()
		out["arbitrated_at"] = ts(d.GetArbitratedAt())
	}
	if d.GetFinalDecidedBy() != "" {
		out["final_decided_by"] = d.GetFinalDecidedBy()
		out["final_decision_reason"] = d.GetFinalDecisionReason()
		out["final_decided_at"] = ts(d.GetFinalDecidedAt())
	}
	if d.GetVersion() > 0 {
		out["version"] = d.GetVersion()
	}
	return out
}

// customerDisputeJSON is the dispute as the account holder sees it: status,
// stage and outcome, never who in the bank acted or the internal reasons for
// representment, arbitration or the final decision.
func customerDisputeJSON(d *cardv1.Dispute) map[string]any {
	out := disputeJSON(d)
	for _, k := range []string{"decided_by", "representment_by", "representment_reason", "representment_at",
		"arbitration_by", "arbitration_reason", "arbitrated_at", "final_decided_by", "final_decision_reason", "final_decided_at", "version"} {
		delete(out, k)
	}
	return out
}

func evidenceJSON(e *cardv1.DisputeEvidence) map[string]any {
	return map[string]any{
		"id":          e.GetId(),
		"dispute_id":  e.GetDisputeId(),
		"filename":    e.GetFilename(),
		"mime_type":   e.GetMimeType(),
		"size_bytes":  e.GetSizeBytes(),
		"sha256":      e.GetSha256(),
		"uploaded_by": e.GetUploadedBy(),
		"created_at":  ts(e.GetCreatedAt()),
	}
}

// purchaseJSON is a card purchase as the customer sees it, with what was
// refunded and the latest dispute.
func purchaseJSON(a *cardv1.Authorization) map[string]any {
	out := authorizationJSON(a)
	out["refunded_amount"] = moneyJSON(a.GetRefundedAmount())
	out["created_at"] = ts(a.GetCreatedAt())
	if a.GetDispute() != nil {
		out["dispute"] = customerDisputeJSON(a.GetDispute())
	}
	return out
}

// cardPurchases lists a card's purchases, newest first.
func (a *API) cardPurchases(w http.ResponseWriter, r *http.Request, c *cardv1.Card) {
	resp, err := a.c.Cards.ListAuthorizations(r.Context(), &cardv1.ListAuthorizationsRequest{CardId: c.GetId(), Limit: 50})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	out := []map[string]any{}
	for _, p := range resp.GetAuthorizations() {
		out = append(out, purchaseJSON(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"purchases": out})
}

// openDispute disputes a purchase of the card: {reason, amount?, description?}.
func (a *API) openDispute(w http.ResponseWriter, r *http.Request, c *cardv1.Card) {
	var req struct {
		Reason      string `json:"reason"`
		Amount      string `json:"amount"`
		Description string `json:"description"`
	}
	if !decode(w, r, &req) {
		return
	}
	reason, ok := cardv1.DisputeReason_value["DISPUTE_REASON_"+strings.ToUpper(req.Reason)]
	if !ok || reason == 0 {
		writeError(w, r.Context(), http.StatusBadRequest, "INVALID_REASON",
			"reason is NOT_RECOGNIZED, NOT_RECEIVED, DUPLICATE, WRONG_AMOUNT or CANCELLED")
		return
	}
	amount, ok := optionalBRL(w, r, req.Amount)
	if !ok {
		return
	}
	if _, err := uuid.Parse(r.PathValue("authID")); err != nil {
		writeError(w, r.Context(), http.StatusNotFound, "NOT_FOUND", "purchase not found")
		return
	}
	resp, err := a.c.Cards.OpenDispute(r.Context(), &cardv1.OpenDisputeRequest{AuthorizationId: r.PathValue("authID"), CardId: c.GetId(),
		Reason: cardv1.DisputeReason(reason), Amount: amount, Description: req.Description})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusCreated, customerDisputeJSON(resp.GetDispute()))
}

// accountDisputes lists the account's disputes, newest first.
func (a *API) accountDisputes(w http.ResponseWriter, r *http.Request, acc *accountv1.Account) {
	a.writeDisputes(w, r, &cardv1.ListDisputesRequest{AccountId: acc.GetId(), Limit: 100}, false)
}

// writeDisputes answers a list of disputes; for analysts (staff) each one
// carries the account holder and customer, to open the customer's file.
func (a *API) writeDisputes(w http.ResponseWriter, r *http.Request, req *cardv1.ListDisputesRequest, staff bool) {
	resp, err := a.c.Cards.ListDisputes(r.Context(), req)
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	out := []map[string]any{}
	for _, d := range resp.GetDisputes() {
		item := customerDisputeJSON(d)
		if staff {
			item = disputeJSON(d)
			if acc, err := a.c.Accounts.GetAccount(r.Context(), &accountv1.GetAccountRequest{Id: d.GetAccountId()}); err == nil {
				item["customer_id"], item["holder_name"] = acc.GetAccount().GetCustomerId(), acc.GetAccount().GetHolderName()
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"disputes": out})
}

// networkRefund (sandbox) is a merchant refund sent by the card network.
func (a *API) networkRefund(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Amount          string `json:"amount"`
		RefundReference string `json:"refund_reference"`
	}
	if !decode(w, r, &req) {
		return
	}
	amount, ok := parseBRL(w, r, req.Amount)
	if !ok {
		return
	}
	if req.RefundReference == "" {
		req.RefundReference = uuid.NewString()
	}
	resp, err := a.c.Cards.Refund(r.Context(), &cardv1.RefundRequest{AuthorizationId: r.PathValue("authID"),
		RefundReference: req.RefundReference, Amount: amount})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	f := resp.GetRefund()
	writeJSON(w, http.StatusOK, map[string]any{"id": f.GetId(), "authorization_id": f.GetAuthorizationId(), "amount": moneyJSON(f.GetAmount()),
		"source": f.GetSource(), "status": f.GetStatus(), "failure_reason": f.GetFailureReason()})
}

// backofficeDisputes lists disputes for analysts (?status=OPEN by default, or WON, LOST, ALL; optional ?stage=).
func (a *API) backofficeDisputes(w http.ResponseWriter, r *http.Request) {
	want := strings.ToUpper(r.URL.Query().Get("status"))
	stageStr := strings.ToUpper(r.URL.Query().Get("stage"))
	if want == "" && stageStr == "" {
		want = "OPEN"
	}
	req := &cardv1.ListDisputesRequest{Limit: 100}
	if want != "" && want != "ALL" {
		v, ok := cardv1.DisputeStatus_value["DISPUTE_STATUS_"+want]
		if !ok {
			writeError(w, r.Context(), http.StatusBadRequest, "INVALID_STATUS", "unknown dispute status")
			return
		}
		req.Status = cardv1.DisputeStatus(v)
	}
	if stageStr != "" && stageStr != "ALL" {
		v, ok := cardv1.DisputeCaseStage_value["DISPUTE_CASE_STAGE_"+stageStr]
		if !ok || v == 0 {
			writeError(w, r.Context(), http.StatusBadRequest, "INVALID_STAGE", "unknown dispute stage")
			return
		}
		req.CaseStage = cardv1.DisputeCaseStage(v)
	}
	a.writeDisputes(w, r, req, true)
}

// decideDispute is the analyst's decision {won, reason}; audited on the account.
func (a *API) decideDispute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Won    bool   `json:"won"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !req.Won && strings.TrimSpace(req.Reason) == "" {
		writeError(w, r.Context(), http.StatusBadRequest, "REASON_REQUIRED", "a lost dispute needs a reason")
		return
	}
	id := r.PathValue("id")
	d, err := a.c.Cards.GetDispute(r.Context(), &cardv1.GetDisputeRequest{Id: id})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	action := "DISPUTE_ACCEPT"
	if !req.Won {
		action = "DISPUTE_REJECT"
	}
	account := d.GetDispute().GetAccountId()
	if !a.audit(w, r, action, "account", account, map[string]string{"dispute_id": id, "reason": req.Reason,
		"amount": moneyJSON(d.GetDispute().GetAmount()).Amount, "merchant": d.GetDispute().GetMerchantName()}) {
		return
	}
	resp, err := a.c.Cards.DecideDispute(r.Context(), &cardv1.DecideDisputeRequest{Id: id, AnalystId: customerID(r.Context()),
		Won: req.Won, Reason: req.Reason})
	if err != nil {
		a.auditFailure(r.Context(), action, "account", account, err)
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, disputeJSON(resp.GetDispute()))
}

func staffGRPCContext(r *http.Request) context.Context {
	p := principal(r.Context())
	mfa := "false"
	if p.MFA {
		mfa = "true"
	}
	return metadata.NewOutgoingContext(r.Context(), metadata.Pairs(
		"x-staff-id", p.Subject,
		"x-staff-mfa", mfa,
		"x-audit-recorded", "true",
	))
}

func (a *API) submitRepresentment(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var (
		reason   string
		evidence []*cardv1.DisputeEvidenceInput
	)
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			writeError(w, r.Context(), http.StatusBadRequest, "INVALID_MULTIPART", err.Error())
			return
		}
		reason = r.FormValue("reason")
		if r.MultipartForm != nil {
			for _, fh := range r.MultipartForm.File["evidence"] {
				f, err := fh.Open()
				if err != nil {
					writeError(w, r.Context(), http.StatusBadRequest, "INVALID_EVIDENCE", err.Error())
					return
				}
				data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
				_ = f.Close()
				if err != nil {
					writeError(w, r.Context(), http.StatusBadRequest, "INVALID_EVIDENCE", err.Error())
					return
				}
				if len(data) > 1<<20 {
					writeError(w, r.Context(), http.StatusBadRequest, "INVALID_ARGUMENT", "evidence file exceeds 1 MiB limit")
					return
				}
				evidence = append(evidence, &cardv1.DisputeEvidenceInput{
					Filename: fh.Filename,
					MimeType: fh.Header.Get("Content-Type"),
					Content:  data,
				})
			}
		}
	} else {
		var req struct {
			Reason   string `json:"reason"`
			Evidence []struct {
				Filename string `json:"filename"`
				MimeType string `json:"mime_type"`
				Content  string `json:"content"`
			} `json:"evidence"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeError(w, r.Context(), http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		reason = req.Reason
		for _, ev := range req.Evidence {
			raw, err := base64.StdEncoding.DecodeString(ev.Content)
			if err != nil {
				writeError(w, r.Context(), http.StatusBadRequest, "INVALID_EVIDENCE", "evidence content must be valid base64")
				return
			}
			evidence = append(evidence, &cardv1.DisputeEvidenceInput{
				Filename: ev.Filename,
				MimeType: ev.MimeType,
				Content:  raw,
			})
		}
	}

	d, err := a.c.Cards.GetDispute(r.Context(), &cardv1.GetDisputeRequest{Id: id})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	account := d.GetDispute().GetAccountId()
	if !a.audit(w, r, "DISPUTE_REPRESENTMENT", "account", account, map[string]string{
		"dispute_id": id, "evidence_count": strconv.Itoa(len(evidence)),
	}) {
		return
	}
	resp, err := a.c.Cards.SubmitRepresentment(staffGRPCContext(r), &cardv1.SubmitRepresentmentRequest{
		Id: id, IdempotencyKey: key, AnalystId: customerID(r.Context()), Reason: reason, Evidence: evidence,
	})
	if err != nil {
		a.auditFailure(r.Context(), "DISPUTE_REPRESENTMENT", "account", account, err)
		writeGRPCError(w, r.Context(), err)
		return
	}
	evOut := make([]map[string]any, len(resp.GetEvidence()))
	for i, ev := range resp.GetEvidence() {
		evOut[i] = evidenceJSON(ev)
	}
	writeJSON(w, http.StatusOK, map[string]any{"dispute": disputeJSON(resp.GetDispute()), "evidence": evOut})
}

func (a *API) startArbitration(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	d, err := a.c.Cards.GetDispute(r.Context(), &cardv1.GetDisputeRequest{Id: id})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	account := d.GetDispute().GetAccountId()
	if !a.audit(w, r, "DISPUTE_ARBITRATION_START", "account", account, map[string]string{"dispute_id": id}) {
		return
	}
	resp, err := a.c.Cards.StartArbitration(staffGRPCContext(r), &cardv1.StartArbitrationRequest{
		Id: id, IdempotencyKey: key, AnalystId: customerID(r.Context()), Reason: req.Reason,
	})
	if err != nil {
		a.auditFailure(r.Context(), "DISPUTE_ARBITRATION_START", "account", account, err)
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, disputeJSON(resp.GetDispute()))
}

func (a *API) decideArbitration(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Won    bool   `json:"won"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	d, err := a.c.Cards.GetDispute(r.Context(), &cardv1.GetDisputeRequest{Id: id})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	action := "DISPUTE_ARBITRATION_WON"
	if !req.Won {
		action = "DISPUTE_ARBITRATION_LOST"
	}
	account := d.GetDispute().GetAccountId()
	if !a.audit(w, r, action, "account", account, map[string]string{"dispute_id": id}) {
		return
	}
	resp, err := a.c.Cards.DecideArbitration(staffGRPCContext(r), &cardv1.DecideArbitrationRequest{
		Id: id, IdempotencyKey: key, AnalystId: customerID(r.Context()), Won: req.Won, Reason: req.Reason,
	})
	if err != nil {
		a.auditFailure(r.Context(), action, "account", account, err)
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, disputeJSON(resp.GetDispute()))
}

func (a *API) listDisputeEvidence(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	limit := 20
	if l := r.URL.Query().Get("limit"); l != "" {
		v, err := strconv.Atoi(l)
		if err != nil || v <= 0 {
			writeError(w, r.Context(), http.StatusBadRequest, "INVALID_ARGUMENT", "limit must be a positive integer")
			return
		}
		limit = v
	}
	cursor := r.URL.Query().Get("cursor")
	d, err := a.c.Cards.GetDispute(r.Context(), &cardv1.GetDisputeRequest{Id: id})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	account := d.GetDispute().GetAccountId()
	if !a.audit(w, r, "DISPUTE_EVIDENCE_LIST", "account", account, map[string]string{"dispute_id": id}) {
		return
	}
	resp, err := a.c.Cards.ListDisputeEvidence(staffGRPCContext(r), &cardv1.ListDisputeEvidenceRequest{
		DisputeId: id, Limit: int32(min(limit, 50)), Cursor: cursor, //nolint:gosec // bounded
	})
	if err != nil {
		a.auditFailure(r.Context(), "DISPUTE_EVIDENCE_LIST", "account", account, err)
		writeGRPCError(w, r.Context(), err)
		return
	}
	out := make([]map[string]any, len(resp.GetEvidence()))
	for i, ev := range resp.GetEvidence() {
		out[i] = evidenceJSON(ev)
	}
	writeJSON(w, http.StatusOK, map[string]any{"evidence": out, "next_cursor": resp.GetNextCursor()})
}

func (a *API) getDisputeEvidence(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	evID := r.PathValue("evidenceID")
	d, err := a.c.Cards.GetDispute(r.Context(), &cardv1.GetDisputeRequest{Id: id})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	account := d.GetDispute().GetAccountId()
	if !a.audit(w, r, "DISPUTE_EVIDENCE_DOWNLOAD", "account", account, map[string]string{
		"dispute_id": id, "evidence_id": evID,
	}) {
		return
	}
	resp, err := a.c.Cards.GetDisputeEvidence(staffGRPCContext(r), &cardv1.GetDisputeEvidenceRequest{
		DisputeId: id, EvidenceId: evID,
	})
	if err != nil {
		a.auditFailure(r.Context(), "DISPUTE_EVIDENCE_DOWNLOAD", "account", account, err)
		writeGRPCError(w, r.Context(), err)
		return
	}
	ext := map[string]string{"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg"}[resp.GetMetadata().GetMimeType()]
	w.Header().Set("Content-Type", resp.GetMetadata().GetMimeType())
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="evidence-%s%s"`, evID, ext))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp.GetContent())
}
