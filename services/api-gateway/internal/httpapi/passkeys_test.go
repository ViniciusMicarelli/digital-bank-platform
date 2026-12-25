package httpapi

import (
	"context"
	"net/http"
	"testing"

	identityv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/identity/v1"
	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestPasskeyManagementRequiresMFAAnalyst(t *testing.T) {
	h := newHarness(t, Options{})
	for _, route := range []struct{ method, path, body string }{
		{"POST", "/v1/backoffice/passkeys/registration/options", "{}"},
		{"POST", "/v1/backoffice/passkeys/registration/verify", "{}"},
		{"GET", "/v1/backoffice/passkeys", ""},
		{"DELETE", "/v1/backoffice/passkeys/a2V5", ""},
	} {
		for _, token := range []string{h.sign("customer"), h.analystNoMFA("staff")} {
			resp, body := h.do(t, route.method, route.path, "", route.body, map[string]string{"Authorization": "Bearer " + token})
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s: %d %v", route.path, resp.StatusCode, body)
			}
		}
		resp, _ := h.do(t, route.method, route.path, "", route.body, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s: %d", route.path, resp.StatusCode)
		}
	}
}

func (fakeUsers) BeginPasskeyLogin(context.Context, *userv1.BeginPasskeyLoginRequest, ...grpc.CallOption) (*userv1.BeginPasskeyLoginResponse, error) {
	return &userv1.BeginPasskeyLoginResponse{CeremonyId: "login-ceremony", OptionsJson: []byte(`{"publicKey":{"challenge":"example"}}`), ExpiresAt: timestamppb.Now()}, nil
}
func (fakeUsers) BeginPasskeyRegistration(_ context.Context, r *userv1.BeginPasskeyRegistrationRequest, _ ...grpc.CallOption) (*userv1.BeginPasskeyRegistrationResponse, error) {
	return &userv1.BeginPasskeyRegistrationResponse{CeremonyId: r.GetAnalystId(), OptionsJson: []byte(`{"publicKey":{"challenge":"example"}}`), ExpiresAt: timestamppb.Now()}, nil
}
func (fakeUsers) FinishPasskeyRegistration(_ context.Context, r *userv1.FinishPasskeyRegistrationRequest, _ ...grpc.CallOption) (*userv1.FinishPasskeyRegistrationResponse, error) {
	if r.GetAnalystId() != "staff" || r.GetCeremonyId() != "ceremony" || string(r.GetCredentialJson()) != `{"id":"test"}` {
		return nil, status.Error(codes.InvalidArgument, "wrong identity or payload")
	}
	return &userv1.FinishPasskeyRegistrationResponse{}, nil
}
func (fakeUsers) ListPasskeys(context.Context, *userv1.ListPasskeysRequest, ...grpc.CallOption) (*userv1.ListPasskeysResponse, error) {
	return &userv1.ListPasskeysResponse{}, nil
}
func (fakeUsers) DeletePasskey(_ context.Context, r *userv1.DeletePasskeyRequest, _ ...grpc.CallOption) (*userv1.DeletePasskeyResponse, error) {
	if r.GetAnalystId() != "staff" || r.GetCredentialId() != "a2V5" {
		return nil, status.Error(codes.InvalidArgument, "wrong identity")
	}
	return &userv1.DeletePasskeyResponse{}, nil
}
func (f *fakeIdentity) LoginPasskey(_ context.Context, r *identityv1.LoginPasskeyRequest, _ ...grpc.CallOption) (*identityv1.LoginPasskeyResponse, error) {
	if r.GetCeremonyId() != "ceremony" || string(r.GetCredentialJson()) != `{"id":"test"}` {
		return nil, status.Error(codes.Unauthenticated, "invalid assertion")
	}
	return &identityv1.LoginPasskeyResponse{CustomerId: "staff", Tokens: &identityv1.TokenPair{AccessToken: f.sign("staff"), AccessExpiresAt: timestamppb.Now(), RefreshToken: "refresh", RefreshExpiresAt: timestamppb.Now()}}, nil
}
func TestPasskeyRoutesAndPayload(t *testing.T) {
	h := newHarness(t, Options{})
	headers := map[string]string{"Authorization": "Bearer " + h.analyst("staff")}
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/v1/auth/passkeys/login/options", "{}", 200},
		{"POST", "/v1/auth/passkeys/login/verify", `{"ceremony_id":"ceremony","credential":{"id":"test"}}`, 200},
		{"POST", "/v1/backoffice/passkeys/registration/options", "{}", 200},
		{"POST", "/v1/backoffice/passkeys/registration/verify", `{"ceremony_id":"ceremony","credential":{"id":"test"}}`, 204},
		{"GET", "/v1/backoffice/passkeys", "", 200},
		{"DELETE", "/v1/backoffice/passkeys/a2V5", "", 204},
		{"POST", "/v1/backoffice/passkeys/registration/verify", `{"analyst_id":"other","credential":{}}`, 400},
	} {
		resp, body := h.do(t, tc.method, tc.path, "", tc.body, headers)
		if resp.StatusCode != tc.want {
			t.Fatalf("%s %s: %d %v", tc.method, tc.path, resp.StatusCode, body)
		}
	}
}
