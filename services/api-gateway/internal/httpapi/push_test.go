package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	notificationv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/notification/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/api-gateway/internal/ratelimit"
)

type fakePushNotifications struct {
	notificationv1.NotificationServiceClient
	lastReg *notificationv1.RegisterPushDeviceRequest
	created bool
	revoked *notificationv1.RevokePushDeviceRequest
	prefs   *notificationv1.UpdatePushPreferencesRequest
}

func (f *fakePushNotifications) RegisterPushDevice(_ context.Context, in *notificationv1.RegisterPushDeviceRequest, _ ...grpc.CallOption) (*notificationv1.RegisterPushDeviceResponse, error) {
	f.lastReg = in
	return &notificationv1.RegisterPushDeviceResponse{Device: &notificationv1.PushDevice{Id: "dev-1", Platform: in.GetPlatform()}, Created: f.created}, nil
}

func (f *fakePushNotifications) RevokePushDevice(_ context.Context, in *notificationv1.RevokePushDeviceRequest, _ ...grpc.CallOption) (*notificationv1.RevokePushDeviceResponse, error) {
	f.revoked = in
	if in.GetId() != "dev-1" {
		return nil, status.Error(codes.NotFound, "device not found")
	}
	return &notificationv1.RevokePushDeviceResponse{}, nil
}

func (f *fakePushNotifications) UpdatePushPreferences(_ context.Context, in *notificationv1.UpdatePushPreferencesRequest, _ ...grpc.CallOption) (*notificationv1.UpdatePushPreferencesResponse, error) {
	f.prefs = in
	return &notificationv1.UpdatePushPreferencesResponse{Preferences: &notificationv1.PushPreferences{Transactions: true, Security: true, Billing: in.GetBilling()}}, nil
}

func TestPushEndpoints(t *testing.T) {
	fake := &fakePushNotifications{created: true}
	srv, sign, _ := serverWith(t, Clients{Notifications: fake}, Options{})
	do := func(method, path, body string) (*http.Response, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+sign("ana"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}

	resp, body := do("POST", "/v1/push/devices", `{"platform":"ios","token":"abcdefghijklmnop1234"}`)
	if resp.StatusCode != http.StatusCreated || body["id"] != "dev-1" {
		t.Fatalf("register: %d %v", resp.StatusCode, body)
	}
	if _, leaked := body["token"]; leaked {
		t.Fatal("token must never be echoed")
	}
	if fake.lastReg.GetCustomerId() != "ana" || fake.lastReg.GetToken() != "abcdefghijklmnop1234" {
		t.Fatalf("request: %v", fake.lastReg)
	}
	fake.created = false
	if resp, body = do("POST", "/v1/push/devices", `{"platform":"ios","token":"abcdefghijklmnop1234"}`); resp.StatusCode != http.StatusOK || body["id"] != "dev-1" {
		t.Fatalf("re-register: %d %v", resp.StatusCode, body)
	}
	if resp, _ = do("POST", "/v1/push/devices", `{"platform":"ios","token":"x","extra":1}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", resp.StatusCode)
	}

	if resp, _ = do("DELETE", "/v1/push/devices/dev-1", ""); resp.StatusCode != http.StatusNoContent || fake.revoked.GetCustomerId() != "ana" {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}
	if resp, _ = do("DELETE", "/v1/push/devices/other", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("someone else's device: %d", resp.StatusCode)
	}

	resp, body = do("PUT", "/v1/push/preferences", `{"billing":false}`)
	if resp.StatusCode != http.StatusOK || body["billing"] != false || fake.prefs.Transactions != nil || fake.prefs.Billing == nil {
		t.Fatalf("partial update: %d %v %v", resp.StatusCode, body, fake.prefs)
	}

	// no token, no access
	req, _ := http.NewRequest("GET", srv.URL+"/v1/push/devices", nil)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: %d", r.StatusCode)
	}
}

// DB-57: registering a device is limited per customer and per client address.
func TestPushRegistrationIsRateLimitedPerCustomerAndPerIP(t *testing.T) {
	fake := &fakePushNotifications{created: true}
	srv, sign, _ := serverWith(t, Clients{Notifications: fake}, Options{
		PushUserLimiter: ratelimit.NewMemory(0.001, 2), // 2 per customer
		PushIPLimiter:   ratelimit.NewMemory(0.001, 3), // 3 per address
	})
	post := func(customer string) *http.Response {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/push/devices", strings.NewReader(`{"platform":"ios","token":"abcdefghijklmnop1234"}`))
		req.Header.Set("Authorization", "Bearer "+sign(customer))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	codes := func(rs ...*http.Response) []int {
		out := []int{}
		for _, r := range rs {
			out = append(out, r.StatusCode)
		}
		return out
	}

	// Per customer: the third call of "ana" is refused, with Retry-After.
	a1, a2, a3 := post("ana"), post("ana"), post("ana")
	if got := codes(a1, a2, a3); got[0] != 201 || got[1] != 201 || got[2] != http.StatusTooManyRequests {
		t.Fatalf("ana: %v", got)
	}
	if got := a3.Header.Get("Retry-After"); got != "5" {
		t.Fatalf("customer limit: Retry-After = %q, want 5", got)
	}
	// Per address: the same client address already used 2 of its 3 (ana's refused
	// call did not spend it), so a second customer gets one more and then is refused.
	b1, b2 := post("bia"), post("bia")
	if got := codes(b1, b2); got[0] != 201 || got[1] != http.StatusTooManyRequests {
		t.Fatalf("bia (address budget): %v", got)
	}
	if got := b2.Header.Get("Retry-After"); got != "1" {
		t.Fatalf("address limit: Retry-After = %q, want 1", got)
	}
	// The other routes are not affected.
	req, _ := http.NewRequest("GET", srv.URL+"/v1/push/devices", nil)
	req.Header.Set("Authorization", "Bearer "+sign("ana"))
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode == http.StatusTooManyRequests {
		t.Fatalf("listing was limited: %v %v", resp, err)
	}
}
