// Command server runs the user-service: gRPC API (profile, KYC), the
// bureau retry worker and the outbox relay.
package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/config"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/kafka"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/kms"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/telemetry"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/adapters/bureau"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/adapters/grpcapi"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/user-service/migrations"
)

func main() {
	grpcserver.HealthcheckIfAsked(":9012")
	rotateCustomer := flag.String("rotate-customer-key", "", "rotate the data key for one customer, then exit (operator only)")
	flag.Parse()
	log := config.Logger("user-service")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	defer telemetry.SetupTracing(ctx, "user-service", log)()
	go telemetry.ServeMetrics(ctx, config.String("METRICS_ADDR", ":9112"), log)

	pool, err := postgres.Connect(ctx, config.String("DATABASE_URL",
		"postgres://bank:bank@localhost:54329/users?sslmode=disable"))
	if err != nil {
		log.Error("connect database", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := postgres.Migrate(ctx, pool, migrations.FS, "."); err != nil {
		log.Error("migrate", "error", err)
		os.Exit(1)
	}
	// Service key unwrapped by KMS; wraps per-customer DEKs and keeps the stable CPF index.
	key, err := kms.MasterKey(ctx, log, pool, "user-service/documents", "USER_KEK")
	if err != nil {
		log.Error("data key", "error", err)
		os.Exit(1)
	}
	store, err := pgstore.NewStore(pool, key)
	if err != nil {
		log.Error("store", "error", err)
		os.Exit(1)
	}
	if err := store.BackfillCustomerEncryption(ctx); err != nil {
		log.Error("customer encryption backfill failed")
		os.Exit(1)
	}
	if *rotateCustomer != "" {
		if err := store.RotateCustomerKey(ctx, *rotateCustomer); err != nil {
			log.Error("customer data key rotation failed")
			os.Exit(1)
		}
		log.Info("customer data key rotated")
		return
	}
	app := application.New(store, bureau.Simulator{}, log)
	consents := application.NewConsents(pgstore.NewConsentStore(pool), key, log)

	var passkeys *application.Passkeys
	if rp := config.String("WEBAUTHN_RP_ID", ""); rp != "" || config.String("WEBAUTHN_ORIGINS", "") != "" {
		passkeys, err = application.NewPasskeys(pgstore.NewPasskeyStore(pool), rp, strings.Split(config.String("WEBAUTHN_ORIGINS", ""), ","))
		if err != nil {
			log.Error("passkey config", "error", err)
			os.Exit(1)
		}
	}
	go kafka.RunOutboxRelay(ctx, pool, log, kafka.Brokers(config.String("KAFKA_BROKERS", "")))
	go app.RunRetries(ctx, config.Duration("RETRY_INTERVAL", 10*time.Second), 10*time.Second)
	go consents.Run(ctx, config.Duration("CONSENT_EXPIRY_INTERVAL", time.Minute), config.Duration("CONSENT_SUMMARY_INTERVAL", time.Hour))
	go postgres.RunRetention(ctx, pool, log, []postgres.RetentionRule{
		postgres.OutboxRetention(7 * 24 * time.Hour),
		{Name: "staff_passkey_challenges", Table: "staff_passkey_challenges", Where: "expires_at < $1", Keep: time.Hour},
		// An idempotency key only has to outlive any client retry (ADR-0016).
		{Name: "consent_requests", Table: "consent_requests", Where: "created_at < $1", Keep: 30 * 24 * time.Hour},
	}, time.Hour)

	srvOpts, err := grpcserver.OptionsFromEnv()
	if err != nil {
		log.Error("tls", "error", err)
		os.Exit(1)
	}
	if mtls.FromEnv().Enabled() {
		srvOpts.UnaryInterceptors = append(srvOpts.UnaryInterceptors, grpcapi.AuthorizePasskeys())
	}
	srv := grpcserver.New(log, srvOpts)
	userv1.RegisterUserServiceServer(srv, grpcapi.NewServer(app).WithConsents(consents).WithPasskeys(passkeys))
	if err := grpcserver.Serve(ctx, log, srv, config.String("GRPC_ADDR", ":9012")); err != nil {
		log.Error("serve", "error", err)
		os.Exit(1)
	}
}
