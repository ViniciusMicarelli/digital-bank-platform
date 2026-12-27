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
