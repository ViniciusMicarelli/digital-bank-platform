package httpapi

import (
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	accountv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/account/v1"
	cardv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/card/v1"
	statementv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/statement/v1"
	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
)

// Simulated data-sharing consents (DB-48; not Open Finance Brasil). See
// docs/api/consents.md. The customer manages consents with a normal login; the
// fictitious app reads with the consent token on /v1/open/*.

func consentAppJSON(a *userv1.ConsentApp) map[string]any {
	return map[string]any{"id": a.GetId(), "name": a.GetName(), "description": a.GetDescription(), "scopes": nonNil(a.GetScopes()), "simulated": true}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func consentJSON(c *userv1.Consent) map[string]any {
	out := map[string]any{
		"id": c.GetId(), "app": map[string]any{"id": c.GetApp().GetId(), "name": c.GetApp().GetName(), "simulated": true},
		"account_id": c.GetAccountId(), "scopes": nonNil(c.GetScopes()), "status": c.GetStatus(),
		"created_at": ts(c.GetCreatedAt()), "expires_at": ts(c.GetExpiresAt()),
		"revoked_at": nil, "last_access_at": nil, "access_count": c.GetAccessCount(), "simulated": true,
	}
	if c.GetRevokedAt() != nil {
		out["revoked_at"] = ts(c.GetRevokedAt())
	}
	if c.GetLastAccessAt() != nil {
		out["last_access_at"] = ts(c.GetLastAccessAt())
	}
	if c.GetToken() != "" {
		out["token"] = c.GetToken()
	}
	return out
}

func (a *API) consentApps(w http.ResponseWriter, r *http.Request) {
	resp, err := a.c.Users.ListConsentApps(r.Context(), &userv1.ListConsentAppsRequest{})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	apps := []map[string]any{}
	for _, app := range resp.GetApps() {
		apps = append(apps, consentAppJSON(app))
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": apps})
}

func (a *API) createConsent(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	var req struct {
		AppID         string   `json:"app_id"`
		AccountID     string   `json:"account_id"`
		Scopes        []string `json:"scopes"`
		ExpiresInDays int32    `json:"expires_in_days"`
	}
	if !decode(w, r, &req) {
		return
	}
	// The account must be the caller's; anything else looks like it does not exist.
	if _, err := uuid.Parse(req.AccountID); err != nil {
		writeError(w, r.Context(), http.StatusNotFound, "NOT_FOUND", "account not found")
		return
	}
	acc, err := a.c.Accounts.GetAccount(r.Context(), &accountv1.GetAccountRequest{Id: req.AccountID})
	if status.Code(err) == codes.NotFound || (err == nil && acc.GetAccount().GetCustomerId() != customerID(r.Context())) {
		writeError(w, r.Context(), http.StatusNotFound, "NOT_FOUND", "account not found")
		return
	}
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	if acc.GetAccount().GetStatus() != accountv1.AccountStatus_ACCOUNT_STATUS_ACTIVE {
		writeError(w, r.Context(), http.StatusForbidden, "ACCOUNT_NOT_ACTIVE", "account is not available for sharing")
		return
	}
	resp, err := a.c.Users.CreateConsent(r.Context(), &userv1.CreateConsentRequest{
		CustomerId: customerID(r.Context()), IdempotencyKey: key, AppId: req.AppID, AccountId: req.AccountID,
		Scopes: req.Scopes, ExpiresInDays: req.ExpiresInDays,
	})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // the answer carries the token
	writeJSON(w, http.StatusCreated, consentJSON(resp.GetConsent()))
}

func (a *API) listConsents(w http.ResponseWriter, r *http.Request) {
	resp, err := a.c.Users.ListConsents(r.Context(), &userv1.ListConsentsRequest{
		CustomerId: customerID(r.Context()), Status: strings.ToUpper(r.URL.Query().Get("status"))})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	out := []map[string]any{}
	for _, c := range resp.GetConsents() {
		out = append(out, consentJSON(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"consents": out})
}

func (a *API) getConsent(w http.ResponseWriter, r *http.Request) {
	resp, err := a.c.Users.GetConsent(r.Context(), &userv1.GetConsentRequest{CustomerId: customerID(r.Context()), ConsentId: r.PathValue("id")})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, consentJSON(resp.GetConsent()))
}

func (a *API) consentEvents(w http.ResponseWriter, r *http.Request) {
	resp, err := a.c.Users.ListConsentEvents(r.Context(), &userv1.ListConsentEventsRequest{CustomerId: customerID(r.Context()), ConsentId: r.PathValue("id")})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	out := []map[string]any{}
	for _, e := range resp.GetEvents() {
		out = append(out, map[string]any{"seq": e.GetSeq(), "action": e.GetAction(), "scope": e.GetScope(), "at": ts(e.GetAt())})
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out})
}

func (a *API) revokeConsent(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	// No free text: the body is empty or {}.
	if raw, err := io.ReadAll(r.Body); err != nil || (len(strings.TrimSpace(string(raw))) > 0 && strings.TrimSpace(string(raw)) != "{}") {
		writeError(w, r.Context(), http.StatusBadRequest, "INVALID_JSON", "this request takes no body")
		return
	}
	resp, err := a.c.Users.RevokeConsent(r.Context(), &userv1.RevokeConsentRequest{
		CustomerId: customerID(r.Context()), ConsentId: r.PathValue("id"), IdempotencyKey: key})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, consentJSON(resp.GetConsent()))
}

// ---- open endpoints (the app's side) ----

// openRead authenticates a fictitious app by its consent token. The order is
// token (401), status (401), scope (403), and nothing is cached: the decision
// is made by user-service on every call, so a revoke is effective at once.
// Requests are limited per client address before the token is looked at, and
// per validated consent after authorization; untrusted token strings never
// allocate token buckets.
func (a *API) openRead(scope string, next func(w http.ResponseWriter, r *http.Request, consent *userv1.AuthorizeConsentResponse)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Simulated", "true")
		if !a.limiter.Allow(r.Context(), "openip:"+a.clientIP(r)) {
			w.Header().Set("Retry-After", "1")
			writeError(w, r.Context(), http.StatusTooManyRequests, "RATE_LIMITED", "too many requests")
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(token) > 100 {
			writeError(w, r.Context(), http.StatusUnauthorized, "INVALID_CONSENT_TOKEN", "send the consent token as a bearer token")
			return
		}
		res, err := a.c.Users.AuthorizeConsent(r.Context(), &userv1.AuthorizeConsentRequest{Token: token, Scope: scope})
		if err != nil {
			writeGRPCError(w, r.Context(), err)
			return
		}
		if !a.limiter.Allow(r.Context(), "consent:"+res.GetConsentId()) {
			w.Header().Set("Retry-After", "1")
			writeError(w, r.Context(), http.StatusTooManyRequests, "RATE_LIMITED", "too many requests")
			return
		}
		account, err := a.c.Accounts.GetAccount(r.Context(), &accountv1.GetAccountRequest{Id: res.GetAccountId()})
		if status.Code(err) == codes.NotFound || (err == nil && (account.GetAccount().GetCustomerId() != res.GetCustomerId() || account.GetAccount().GetStatus() != accountv1.AccountStatus_ACCOUNT_STATUS_ACTIVE)) {
			writeError(w, r.Context(), http.StatusForbidden, "ACCOUNT_NOT_ACTIVE", "account is not available for sharing")
			return
		}
		if err != nil {
			writeGRPCError(w, r.Context(), err)
			return
		}
		next(w, r, res)
	}
}

func (a *API) openBalance(w http.ResponseWriter, r *http.Request, c *userv1.AuthorizeConsentResponse) {
	b, err := a.c.Accounts.GetBalance(r.Context(), &accountv1.GetBalanceRequest{AccountId: c.GetAccountId()})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account_id": c.GetAccountId(), "available": moneyJSON(b.GetAvailable()),
		"posted": moneyJSON(b.GetPosted()), "pending": moneyJSON(b.GetPending()), "simulated": true})
}

// longDigits matches runs of 11 or more digits, with the usual punctuation, so
// a CPF/CNPJ/card number a customer typed in a description never leaves.
var longDigits = regexp.MustCompile(`\d(?:[\d.\-/ ]*\d){10,}`)

func scrub(s string) string { return longDigits.ReplaceAllString(s, "***") }

func (a *API) openStatement(w http.ResponseWriter, r *http.Request, c *userv1.AuthorizeConsentResponse) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	resp, err := a.c.Statement.ListFeed(r.Context(), &statementv1.ListFeedRequest{
		AccountId: c.GetAccountId(), PageSize: int32(min(max(limit, 0), 100)), PageToken: r.URL.Query().Get("cursor"), //nolint:gosec // bounded
	})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	items := []map[string]any{}
	for _, it := range resp.GetItems() {
		dir := "DEBIT"
		if it.GetDirection() == statementv1.Direction_DIRECTION_CREDIT {
			dir = "CREDIT"
		}
		// A whitelist: no transaction id, end-to-end id or account of the other side.
		items = append(items, map[string]any{"id": it.GetId(), "type": it.GetType(), "direction": dir, "amount": moneyJSON(it.GetAmount()),
			"counterparty_name": scrub(it.GetCounterpartyName()), "description": scrub(it.GetDescription()), "occurred_at": ts(it.GetOccurredAt())})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": resp.GetNextPageToken(), "simulated": true})
}

func (a *API) openCards(w http.ResponseWriter, r *http.Request, c *userv1.AuthorizeConsentResponse) {
	resp, err := a.c.Cards.ListCards(r.Context(), &cardv1.ListCardsRequest{AccountId: c.GetAccountId()})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	cards := []map[string]any{}
	for _, card := range resp.GetCards() {
		// Last 4 digits only: no holder name, no controls, no limits.
		cards = append(cards, map[string]any{"id": card.GetId(), "kind": enumName(card.GetKind().String(), "CARD_KIND_"),
			"status": enumName(card.GetStatus().String(), "CARD_STATUS_"), "last4": card.GetLast4(),
			"expiry_month": card.GetExpiryMonth(), "expiry_year": card.GetExpiryYear()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards, "simulated": true})
}
