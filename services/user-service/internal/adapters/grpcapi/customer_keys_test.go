package grpcapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"
	"time"

	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/migrations"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestCustomerKeysNeverEnterAPIOrRetryLogs(t *testing.T) {
	pool := pgtest.NewDB(t, migrations.FS, ".")
	ctx := context.Background()
	master := bytes.Repeat([]byte{7}, 32)
	store, err := pgstore.NewStore(pool, master)
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Profile{CustomerID: "synthetic-id", FullName: "Synthetic Customer", CPF: "52998224725", BirthDate: time.Date(1990, 1, 2, 0, 0, 0, 0, time.UTC), Phone: "+5511999990000", Address: domain.Address{PostalCode: "01001000", Street: "Synthetic Street", Number: "321", City: "Test City", State: "SP"}, KYCStatus: domain.KYCPending}
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	app := application.New(store, nil, slog.New(slog.NewJSONHandler(&logs, nil)))
	srv := NewServer(app)
	response, err := srv.GetProfile(ctx, &userv1.GetProfileRequest{CustomerId: p.CustomerID})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := protojson.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if response.Profile.Phone != p.Phone || response.Profile.Address.Street != p.Address.Street {
		t.Fatal("API profile changed")
	}
	for _, name := range []string{"wrapped_dek", "wrappedDek", "data_key", "dataKey", "kek"} {
		if strings.Contains(string(raw), name) {
			t.Fatal("key metadata entered public profile")
		}
	}
	var wrapped []byte
	if err := pool.QueryRow(ctx, `SELECT wrapped_dek FROM customer_data_keys WHERE customer_id=$1`, p.CustomerID).Scan(&wrapped); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE customer_data_keys SET wrapped_dek='synthetic-secret-invalid-key'::bytea WHERE customer_id=$1`, p.CustomerID); err != nil {
		t.Fatal(err)
	}
	response, err = srv.GetProfile(ctx, &userv1.GetProfileRequest{CustomerId: p.CustomerID})
	if status.Code(err) != codes.Unavailable || response != nil {
		t.Fatal("crypto failure exposed API data")
	}
	app.RetryOnce(ctx, 0)
	if logs.Len() == 0 {
		t.Fatal("retry error was not exercised")
	}
	output := logs.String() + err.Error() + string(raw)
	for _, secret := range []string{hex.EncodeToString(master), base64.StdEncoding.EncodeToString(master), base64.StdEncoding.EncodeToString(wrapped), hex.EncodeToString(wrapped), "synthetic-secret-invalid-key"} {
		if strings.Contains(output, secret) {
			t.Fatal("key material entered API or logs")
		}
	}
	for _, pii := range []string{p.CPF, p.Phone, p.Address.Street} {
		if strings.Contains(logs.String(), pii) {
			t.Fatal("profile field entered retry logs")
		}
	}
}
