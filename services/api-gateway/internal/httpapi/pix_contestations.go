package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	accountv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/account/v1"
	backofficev1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/backoffice/v1"
	pixv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/pix/v1"
)

// Pix contestation (simulated MED, phase 46). The deadlines and the monthly
// limit are configuration of the simulation, not the BCB's rules.

// staffView marks an analyst's view: unlike a customer's, it carries everything
// (a Pix to another bank has an empty receiver account, so "" cannot mean staff).
const staffView = "\x00staff"

func contestationJSON(c *pixv1.Contestation, viewer string) map[string]any {
	out := map[string]any{
		"id": c.GetId(), "end_to_end_id": c.GetEndToEndId(),
		"status":  enumName(c.GetStatus().String(), "CONTESTATION_STATUS_"),
		"blocked": moneyJSON(c.GetBlocked()), "created_at": ts(c.GetCreatedAt()), "updated_at": ts(c.GetUpdatedAt()),
	}
	if c.GetAnalysisDeadlineAt() != nil {
		out["analysis_deadline_at"] = ts(c.GetAnalysisDeadlineAt())
	}
	if viewer != staffView && viewer == c.GetReceiverAccountId() && viewer != c.GetPayerAccountId() {
		// The receiver learns that money was blocked and until when, never who
		// asked or why: the payer's data stays with the payer and the analysts.
		out["role"] = "RECEIVER"
		out["released"] = c.GetStatus() == pixv1.ContestationStatus_CONTESTATION_STATUS_REJECTED ||
			c.GetStatus() == pixv1.ContestationStatus_CONTESTATION_STATUS_EXPIRED
		out["returned"] = moneyJSON(c.GetReturned())
		return out
	}
	out["role"] = "PAYER"
	out["transfer_id"] = c.GetTransferId()
	out["amount"] = moneyJSON(c.GetAmount())
	out["unrecoverable"] = moneyJSON(c.GetUnrecoverable())
	out["returned"] = moneyJSON(c.GetReturned())
	out["reason"] = enumName(c.GetReason().String(), "CONTESTATION_REASON_")
	out["description"] = c.GetDescription()
	if d := c.GetDecision(); d != pixv1.ContestationDecision_CONTESTATION_DECISION_UNSPECIFIED {
		out["decision"] = enumName(d.String(), "CONTESTATION_DECISION_")
		out["decision_reason"] = c.GetDecisionReason()
	}
	if viewer == staffView {
		out["payer_account_id"], out["receiver_account_id"] = c.GetPayerAccountId(), c.GetReceiverAccountId()
		out["decided_by"], out["approved_by"] = c.GetDecidedBy(), c.GetApprovedBy()
		out["needs_second_analyst"] = c.GetNeedsSecondAnalyst()
	}
	return out
}

// maxContestationText bounds the free text of a contestation and of its decision (in characters).
const maxContestationText = 280

func (a *API) openContestation(w http.ResponseWriter, r *http.Request, acc *accountv1.Account) {
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Reason      string `json:"reason"`
		Description string `json:"description"`
	}
	if !decode(w, r, &req) {
		return
	}
	reason, known := pixv1.ContestationReason_value["CONTESTATION_REASON_"+strings.ToUpper(req.Reason)]
	if !known || reason == 0 {
		writeError(w, r.Context(), http.StatusBadRequest, "INVALID_REASON", "reason must be SCAM or ACCOUNT_TAKEOVER")
		return
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.Description)) > maxContestationText {
		writeError(w, r.Context(), http.StatusBadRequest, "DESCRIPTION_TOO_LONG", "description is limited to 280 characters")
		return
	}
	resp, err := a.c.Pix.OpenContestation(r.Context(), &pixv1.OpenContestationRequest{
		IdempotencyKey: key, AccountId: acc.GetId(), TransferId: r.PathValue("transferID"),
		Reason: pixv1.ContestationReason(reason), Description: strings.TrimSpace(req.Description)})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	// 201 for a new contestation, the same body again on a retry.
	writeJSON(w, http.StatusCreated, contestationJSON(resp.GetContestation(), acc.GetId()))
}

func (a *API) listContestations(w http.ResponseWriter, r *http.Request, acc *accountv1.Account) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	resp, err := a.c.Pix.ListContestations(r.Context(), &pixv1.ListContestationsRequest{
		AccountId: acc.GetId(), AsReceiver: strings.EqualFold(r.URL.Query().Get("role"), "receiver"),
		Limit: int32(min(max(limit, 0), 100))}) //nolint:gosec // bounded
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	out := []map[string]any{}
	for _, c := range resp.GetContestations() {
		out = append(out, contestationJSON(c, acc.GetId()))
	}
	writeJSON(w, http.StatusOK, map[string]any{"contestations": out})
}

func (a *API) getContestation(w http.ResponseWriter, r *http.Request, acc *accountv1.Account) {
	resp, err := a.c.Pix.GetContestation(r.Context(), &pixv1.GetContestationRequest{Id: r.PathValue("contestationID"), AccountId: acc.GetId()})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, contestationJSON(resp.GetContestation(), acc.GetId()))
}

// ---- back office ----

// pixContestationQueue lists contestations waiting for a decision
// (?status=BLOCKED by default; others: RETURNED, REJECTED, EXPIRED, NOT_RECOVERABLE).
func (a *API) pixContestationQueue(w http.ResponseWriter, r *http.Request) {
	want := strings.ToUpper(r.URL.Query().Get("status"))
	if want == "" {
		want = "BLOCKED"
	}
	v, known := pixv1.ContestationStatus_value["CONTESTATION_STATUS_"+want]
	if !known || v == 0 {
		writeError(w, r.Context(), http.StatusBadRequest, "INVALID_STATUS", "unknown contestation status")
		return
	}
	resp, err := a.c.Pix.ListContestationQueue(r.Context(), &pixv1.ListContestationQueueRequest{
		Statuses: []pixv1.ContestationStatus{pixv1.ContestationStatus(v)}, Limit: 100})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	out := []map[string]any{}
	for _, c := range resp.GetContestations() {
		out = append(out, contestationJSON(c, staffView))
	}
	writeJSON(w, http.StatusOK, map[string]any{"contestations": out})
}

// decidePixContestation is the analyst's decision {accept, reason}. Up to the
// four-eyes threshold it runs at once; above it, it opens an approval that a
// different analyst must approve (202), like manual credits.
func (a *API) decidePixContestation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Accept bool   `json:"accept"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Reason) == "" {
		writeError(w, r.Context(), http.StatusBadRequest, "REASON_REQUIRED", "a decision needs a reason")
		return
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.Reason)) > maxContestationText {
		writeError(w, r.Context(), http.StatusBadRequest, "REASON_TOO_LONG", "reason is limited to 280 characters")
		return
	}
	id := r.PathValue("id")
	cur, err := a.c.Pix.GetContestation(r.Context(), &pixv1.GetContestationRequest{Id: id})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	c := cur.GetContestation()
	decision, label := pixv1.ContestationDecision_CONTESTATION_DECISION_REJECT, "REJECT"
	if req.Accept {
		decision, label = pixv1.ContestationDecision_CONTESTATION_DECISION_ACCEPT, "ACCEPT"
	}
	details := map[string]string{"decision": label, "reason": req.Reason, "contestation_id": id,
		"amount_minor": strconv.FormatInt(c.GetAmount().GetMinorUnits(), 10), "blocked_minor": strconv.FormatInt(c.GetBlocked().GetMinorUnits(), 10)}

	if c.GetNeedsSecondAnalyst() {
		if c.GetStatus() != pixv1.ContestationStatus_CONTESTATION_STATUS_BLOCKED {
			writeError(w, r.Context(), http.StatusUnprocessableEntity, "CONTESTATION_NOT_PENDING", "this contestation is not waiting for a decision")
			return
		}
		pending, err := a.c.BackOffice.ListApprovals(r.Context(), &backofficev1.ListApprovalsRequest{
			Status: backofficev1.ApprovalStatus_APPROVAL_STATUS_PENDING, Limit: 100})
		if err != nil {
			writeGRPCError(w, r.Context(), err)
			return
		}
		for _, p := range pending.GetApprovals() {
			if p.GetKind() == backofficev1.ApprovalKind_APPROVAL_KIND_PIX_CONTESTATION && p.GetTargetId() == id {
				writeError(w, r.Context(), http.StatusConflict, "APPROVAL_ALREADY_PENDING", "a second analyst is already reviewing this contestation")
				return
			}
		}
		if !a.audit(w, r, "PIX_CONTESTATION_REQUESTED", "pix_contestation", id, details) {
			return
		}
		resp, err := a.c.BackOffice.RequestApproval(r.Context(), &backofficev1.RequestApprovalRequest{
			Kind: backofficev1.ApprovalKind_APPROVAL_KIND_PIX_CONTESTATION, TargetId: id, Reason: req.Reason,
			RequestedBy: customerID(r.Context()), Params: map[string]string{"decision": label}})
		if err != nil {
			a.auditFailure(r.Context(), "PIX_CONTESTATION_REQUESTED", "pix_contestation", id, err)
			writeGRPCError(w, r.Context(), err)
			return
		}
		writeJSON(w, http.StatusAccepted, approvalJSON(resp.GetApproval()))
		return
	}

	action := "PIX_CONTESTATION_" + label
	if !a.audit(w, r, action, "pix_contestation", id, details) {
		return
	}
	resp, err := a.c.Pix.DecideContestation(r.Context(), &pixv1.DecideContestationRequest{
		Id: id, Decision: decision, Reason: req.Reason, DecidedBy: customerID(r.Context())})
	if err != nil {
		a.auditFailure(r.Context(), action, "pix_contestation", id, err)
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, contestationJSON(resp.GetContestation(), staffView))
}

// contestationForApproval adds what the second analyst needs to judge a
// PIX_CONTESTATION approval.
func (a *API) contestationForApproval(r *http.Request, item map[string]any, id string) {
	resp, err := a.c.Pix.GetContestation(r.Context(), &pixv1.GetContestationRequest{Id: id})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			a.log.WarnContext(r.Context(), "contestation for approval", "error", err)
		}
		return
	}
	item["contestation"] = contestationJSON(resp.GetContestation(), staffView)
}
