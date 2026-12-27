package httpapi

import (
	"net/http"

	notificationv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/notification/v1"
)

func pushDeviceJSON(d *notificationv1.PushDevice) map[string]any {
	// The token is write-only: it is never echoed back.
	return map[string]any{"id": d.GetId(), "platform": d.GetPlatform(),
		"created_at": ts(d.GetCreatedAt()), "last_seen_at": ts(d.GetLastSeenAt())}
}

func pushPreferencesJSON(p *notificationv1.PushPreferences) map[string]bool {
	return map[string]bool{"transactions": p.GetTransactions(), "security": p.GetSecurity(), "billing": p.GetBilling()}
}

// pushRegisterLimited limits device registration per customer and per client
// address, after authentication. The customer is checked first, so one noisy
// customer does not spend the shared address's budget with refused calls.
func (a *API) pushRegisterLimited(next http.HandlerFunc) http.HandlerFunc {
	refuse := func(w http.ResponseWriter, r *http.Request, retryAfter string) {
		w.Header().Set("Retry-After", retryAfter)
		writeError(w, r.Context(), http.StatusTooManyRequests, "RATE_LIMITED", "too many device registrations, try again shortly")
	}
	return func(w http.ResponseWriter, r *http.Request) {
		// Retry-After matches the bucket that ran out: the customer's refills one
		// token every 5 s, the address's every second.
		if !a.opts.PushUserLimiter.Allow(r.Context(), "pushreg:cust:"+customerID(r.Context())) {
			refuse(w, r, "5")
			return
		}
		if !a.opts.PushIPLimiter.Allow(r.Context(), "pushreg:ip:"+a.clientIP(r)) {
			refuse(w, r, "1")
			return
		}
		next(w, r)
	}
}

// registerPushDevice is idempotent by token: 201 the first time, 200 (same id) after.
func (a *API) registerPushDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Platform string `json:"platform"`
		Token    string `json:"token"`
	}
	if !decode(w, r, &req) {
		return
	}
	resp, err := a.c.Notifications.RegisterPushDevice(r.Context(), &notificationv1.RegisterPushDeviceRequest{
		CustomerId: customerID(r.Context()), Platform: req.Platform, Token: req.Token, SessionId: principal(r.Context()).Session})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	status := http.StatusOK
	if resp.GetCreated() {
		status = http.StatusCreated
	}
	writeJSON(w, status, pushDeviceJSON(resp.GetDevice()))
}

func (a *API) listPushDevices(w http.ResponseWriter, r *http.Request) {
	resp, err := a.c.Notifications.ListPushDevices(r.Context(), &notificationv1.ListPushDevicesRequest{CustomerId: customerID(r.Context())})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	out := []map[string]any{}
	for _, d := range resp.GetDevices() {
		out = append(out, pushDeviceJSON(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

func (a *API) revokePushDevice(w http.ResponseWriter, r *http.Request) {
	_, err := a.c.Notifications.RevokePushDevice(r.Context(), &notificationv1.RevokePushDeviceRequest{
		CustomerId: customerID(r.Context()), Id: r.PathValue("id")})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) pushPreferences(w http.ResponseWriter, r *http.Request) {
	resp, err := a.c.Notifications.GetPushPreferences(r.Context(), &notificationv1.GetPushPreferencesRequest{CustomerId: customerID(r.Context())})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, pushPreferencesJSON(resp.GetPreferences()))
}

// updatePushPreferences is partial: only the groups present in the body change.
func (a *API) updatePushPreferences(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Transactions *bool `json:"transactions"`
		Security     *bool `json:"security"`
		Billing      *bool `json:"billing"`
	}
	if !decode(w, r, &req) {
		return
	}
	resp, err := a.c.Notifications.UpdatePushPreferences(r.Context(), &notificationv1.UpdatePushPreferencesRequest{
		CustomerId: customerID(r.Context()), Transactions: req.Transactions, Security: req.Security, Billing: req.Billing})
	if err != nil {
		writeGRPCError(w, r.Context(), err)
		return
	}
	writeJSON(w, http.StatusOK, pushPreferencesJSON(resp.GetPreferences()))
}
