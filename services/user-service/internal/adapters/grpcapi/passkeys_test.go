package grpcapi

import (
	"context"
	"net"
	"testing"

	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/testpasskey"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/migrations"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func passkeyClient(t *testing.T, s *application.Passkeys) userv1.UserServiceClient {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	userv1.RegisterUserServiceServer(server, NewServer(nil).WithPasskeys(s))
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(func() { server.Stop(); _ = lis.Close() })
	conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return userv1.NewUserServiceClient(conn)
}
func TestPasskeyGRPCCrossReplica(t *testing.T) {
	pool := pgtest.NewDB(t, migrations.FS, ".")
	appA, err := application.NewPasskeys(pgstore.NewPasskeyStore(pool), "localhost", []string{"http://localhost:8081"})
	if err != nil {
		t.Fatal(err)
	}
	appB, err := application.NewPasskeys(pgstore.NewPasskeyStore(pool), "localhost", []string{"http://localhost:8081"})
	if err != nil {
		t.Fatal(err)
	}
	a, b := passkeyClient(t, appA), passkeyClient(t, appB)
	ctx := context.Background()
	actor := uuid.NewString()
	auth := testpasskey.New(t, actor)
	o, err := a.BeginPasskeyRegistration(ctx, &userv1.BeginPasskeyRegistrationRequest{AnalystId: actor})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.FinishPasskeyRegistration(ctx, &userv1.FinishPasskeyRegistrationRequest{AnalystId: actor, CeremonyId: o.GetCeremonyId(), CredentialJson: auth.Registration(t, o.GetOptionsJson())}); err != nil {
		t.Fatal(err)
	}
	login, err := b.BeginPasskeyLogin(ctx, &userv1.BeginPasskeyLoginRequest{})
	if err != nil {
		t.Fatal(err)
	}
	req := &userv1.FinishPasskeyLoginRequest{CeremonyId: login.GetCeremonyId(), CredentialJson: auth.Assertion(t, login.GetOptionsJson(), 1, 0x05)}
	result, err := a.FinishPasskeyLogin(ctx, req)
	if err != nil || result.GetAnalystId() != actor {
		t.Fatalf("login: %v %v", result, err)
	}
	if _, err = b.FinishPasskeyLogin(ctx, req); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("replay across replicas: %v", err)
	}
	list, err := a.ListPasskeys(ctx, &userv1.ListPasskeysRequest{AnalystId: actor})
	if err != nil || len(list.GetCredentials()) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if _, err = b.DeletePasskey(ctx, &userv1.DeletePasskeyRequest{AnalystId: actor, CredentialId: list.GetCredentials()[0].GetId()}); err != nil {
		t.Fatal(err)
	}
}
func TestPasskeyGRPCDisabled(t *testing.T) {
	client := passkeyClient(t, nil)
	if _, err := client.BeginPasskeyLogin(context.Background(), &userv1.BeginPasskeyLoginRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("disabled: %v", err)
	}
}
