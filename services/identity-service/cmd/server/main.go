// Command server runs the identity-service.
package main

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	identityv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/identity/v1"
	userv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/user/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/config"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/kafka"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/kms"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/secretbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/telemetry"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/adapters/grpcapi"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/identity-service/migrations"
)

func main() {
	grpcserver.HealthcheckIfAsked(":9006")
	log := config.Logger("identity-service")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	defer telemetry.SetupTracing(ctx, "identity-service", log)()
	go telemetry.ServeMetrics(ctx, config.String("METRICS_ADDR", ":9106"), log)

	pool, err := postgres.Connect(ctx, config.String("DATABASE_URL",
		"postgres://bank:bank@localhost:54329/identity?sslmode=disable"))
	if err != nil {
		log.Error("connect database", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := postgres.Migrate(ctx, pool, migrations.FS, "."); err != nil {
		log.Error("migrate", "error", err)
		os.Exit(1)
	}

	// Data key for signing keys and TOTP seeds, unwrapped by kms-service.
	key, err := kms.MasterKey(ctx, log, pool, "identity-service/secrets", "IDENTITY_KEK")
	if err != nil {
		log.Error("data key", "error", err)
		os.Exit(1)
	}
	box, err := secretbox.New(key)
	if err != nil {
		log.Error("data key", "error", err)
		os.Exit(1)
	}
	store, err := pgstore.NewStore(pool, key)
	if err != nil {
		log.Error("store", "error", err)
		os.Exit(1)
	}
	// Expand phase (DB-58): encrypt the e-mail and name copies of legacy rows
	// before serving. Idempotent; the plaintext columns are kept.
	if err := store.BackfillPII(ctx); err != nil {
		log.Error("credential pii backfill failed")
		os.Exit(1)
	}
	app := application.New(store, box, log)
	usersConn, err := grpcserver.Dial(config.String("USER_ADDR", "127.0.0.1:9012"))
	if err != nil {
		log.Error("dial user-service", "error", err)
		os.Exit(1)
	}
	defer usersConn.Close()
	users := userv1.NewUserServiceClient(usersConn)
	app.WithPasskeyVerifier(func(ctx context.Context, ceremony string, body []byte) (string, error) {
		result, err := users.FinishPasskeyLogin(ctx, &userv1.FinishPasskeyLoginRequest{CeremonyId: ceremony, CredentialJson: body})
		if err != nil {
			return "", err
		}
		return result.GetAnalystId(), nil
	})
	// Development / demo: back-office analysts from the environment, as
	// "email:TOTPSECRET" pairs (the back office requires MFA, and four-eyes
	// approvals need two analysts).
	for _, entry := range strings.Split(config.String("BOOTSTRAP_ANALYSTS", ""), ",") {
		email, secret, _ := strings.Cut(strings.TrimSpace(entry), ":")
		if email == "" {
			continue
		}
		if _, err := app.EnsureAnalyst(ctx, email, config.String("BOOTSTRAP_ANALYST_PASSWORD", ""), "Analista Digital Bank", secret); err != nil {
			log.Error("bootstrap analyst", "error", err)
			os.Exit(1)
		}
		log.Info("back-office analyst ready", "email", email, "mfa", secret != "")
	}
	if err := app.EnsureSigningKey(ctx); err != nil {
		log.Error("signing key", "error", err)
		os.Exit(1)
	}
	go app.RunKeyRotation(ctx, config.Duration("SIGNING_KEY_MAX_AGE", 30*24*time.Hour))
	brokers := kafka.Brokers(config.String("KAFKA_BROKERS", ""))
	go kafka.RunOutboxRelay(ctx, pool, log, brokers)
	if len(brokers) > 0 {
		defer kafka.Start(ctx, kafka.ConsumerConfig{Brokers: brokers, Group: "identity-service.accounts", Topics: []string{"bank.account.events"}}, log, store.HandleAccountEvent)()
	}

	// Delete published outbox rows, old inbox rows, expired data.
	go postgres.RunRetention(ctx, pool, log, []postgres.RetentionRule{
		postgres.OutboxRetention(7 * 24 * time.Hour),
		postgres.InboxRetention(30 * 24 * time.Hour),
		{Name: "refresh_tokens", Table: "refresh_tokens", Where: "expires_at < $1", Keep: 24 * time.Hour},
	}, time.Hour)

	srvOpts, err := grpcserver.OptionsFromEnv()
	if err != nil {
		log.Error("tls", "error", err)
		os.Exit(1)
	}
	srv := grpcserver.New(log, srvOpts)
	identityv1.RegisterIdentityServiceServer(srv, grpcapi.NewServer(app))
	if err := grpcserver.Serve(ctx, log, srv, config.String("GRPC_ADDR", ":9006")); err != nil {
		log.Error("serve", "error", err)
		os.Exit(1)
	}
}
