package httpapi

import (
	"encoding/json"
	"net/http"

	identityv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/identity/v1"
	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Enrollment and deletion require an existing MFA analyst session.
func (a *API) beginPasskeyRegistration(w http.ResponseWriter, r *http.Request) {
	out, err := a.c.Users.BeginPasskeyRegistration(r.Context(), &userv1.BeginPasskeyRegistrationRequest{AnalystId: customerID(r.Context())})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	passkeyOptionsJSON(w, out)
}
func (a *API) beginPasskeyLogin(w http.ResponseWriter, r *http.Request) {
	out, err := a.c.Users.BeginPasskeyLogin(r.Context(), &userv1.BeginPasskeyLoginRequest{})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	passkeyOptionsJSON(w, out)
}
func passkeyOptionsJSON(w http.ResponseWriter, o interface {
	GetCeremonyId() string
	GetOptionsJson() []byte
	GetExpiresAt() *timestamppb.Timestamp
}) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"ceremony_id": o.GetCeremonyId(), "options": json.RawMessage(o.GetOptionsJson()), "expires_at": ts(o.GetExpiresAt())})
}

type passkeyFinishRequest struct {
	CeremonyID string          `json:"ceremony_id"`
	Credential json.RawMessage `json:"credential"`
}

func (a *API) finishPasskeyRegistration(w http.ResponseWriter, r *http.Request) {
	var in passkeyFinishRequest
	if !decode(w, r, &in) {
		return
	}
	_, err := a.c.Users.FinishPasskeyRegistration(r.Context(), &userv1.FinishPasskeyRegistrationRequest{AnalystId: customerID(r.Context()), CeremonyId: in.CeremonyID, CredentialJson: in.Credential})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (a *API) finishPasskeyLogin(w http.ResponseWriter, r *http.Request) {
	var in passkeyFinishRequest
	if !decode(w, r, &in) {
		return
	}
	out, err := a.c.Identity.LoginPasskey(r.Context(), &identityv1.LoginPasskeyRequest{CeremonyId: in.CeremonyID, CredentialJson: in.Credential, UserAgent: r.UserAgent(), Ip: a.clientIP(r)})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	body := tokensJSON(out.GetTokens())
	body["customer_id"] = out.GetCustomerId()
	writeJSON(w, http.StatusOK, body)
}
func (a *API) listPasskeys(w http.ResponseWriter, r *http.Request) {
	out, err := a.c.Users.ListPasskeys(r.Context(), &userv1.ListPasskeysRequest{AnalystId: customerID(r.Context())})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	keys := []map[string]string{}
	for _, k := range out.GetCredentials() {
		keys = append(keys, map[string]string{"id": k.GetId(), "created_at": ts(k.GetCreatedAt())})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"credentials": keys})
}
func (a *API) deletePasskey(w http.ResponseWriter, r *http.Request) {
	_, err := a.c.Users.DeletePasskey(r.Context(), &userv1.DeletePasskeyRequest{AnalystId: customerID(r.Context()), CredentialId: r.PathValue("credentialID")})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
