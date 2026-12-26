package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/migrations"
)

func TestOperatorCustomerKeyRotation(t *testing.T) {
	pool := pgtest.NewDB(t, migrations.FS, ".")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	key := bytes.Repeat([]byte{7}, 32)
	store, err := pgstore.NewStore(pool, key)
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Profile{CustomerID: "synthetic-operator-customer", FullName: "Synthetic Customer", CPF: "52998224725", BirthDate: time.Date(1990, 1, 2, 0, 0, 0, 0, time.UTC), Phone: "+5511999990000", Address: domain.Address{PostalCode: "01001000", Street: "Synthetic Street", Number: "321", City: "Test City", State: "SP"}, KYCStatus: domain.KYCNotStarted}
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "user-service")
	build := exec.CommandContext(ctx, "go", "build", "-race", "-o", binary, ".")
	if _, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build operator command: %v", err)
	}
	for _, tc := range []struct {
		customer string
		success  bool
	}{{p.CustomerID, true}, {"synthetic-missing-customer", false}} {
		cmd := exec.CommandContext(ctx, binary, "-rotate-customer-key", tc.customer)
		encoded := base64.StdEncoding.EncodeToString(key)
		cmd.Env = append(os.Environ(), "DATABASE_URL="+pool.Config().ConnString(), "USER_KEK="+encoded, "KMS_ADDR=", "METRICS_ADDR=127.0.0.1:0", "OTEL_EXPORTER_OTLP_ENDPOINT=")
		output, err := cmd.CombinedOutput()
		if (err == nil) != tc.success {
			t.Fatalf("operator exit success=%v: %v", tc.success, err)
		}
		for _, secret := range []string{tc.customer, p.CPF, p.Phone, p.Address.Street, encoded} {
			if strings.Contains(string(output), secret) {
				t.Fatal("operator output exposed customer/key data")
			}
		}
	}
	var version int64
	if err := pool.QueryRow(ctx, `SELECT version FROM customer_data_keys WHERE customer_id=$1`, p.CustomerID).Scan(&version); err != nil || version != 2 {
		t.Fatal("operator did not rotate key")
	}
	got, err := store.Profile(ctx, p.CustomerID)
	if err != nil || got.CPF != p.CPF || got.Phone != p.Phone || got.Address != p.Address {
		t.Fatal("operator rotation did not preserve profile")
	}
}
