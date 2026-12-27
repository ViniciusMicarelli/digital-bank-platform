// Command server runs the notification-service: the Kafka consumer that
// turns events into notifications, the push / e-mail dispatcher, the
// LISTEN loop that wakes live streams, and the gRPC API.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // contestation notices show dates in America/Sao_Paulo; the scratch image has no zoneinfo

	accountv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/account/v1"
	notificationv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/notification/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/config"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/kafka"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/kms"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/telemetry"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/adapters/clients"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/adapters/grpcapi"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/adapters/push"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/migrations"
)

func main() {
	grpcserver.HealthcheckIfAsked(":9011")
	log := config.Logger("notification-service")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	defer telemetry.SetupTracing(ctx, "notification-service", log)()
	go telemetry.ServeMetrics(ctx, config.String("METRICS_ADDR", ":9111"), log)

	pool, err := postgres.Connect(ctx, config.String("DATABASE_URL",
		"postgres://bank:bank@localhost:54329/notification?sslmode=disable"))
	if err != nil {
		log.Error("connect database", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := postgres.Migrate(ctx, pool, migrations.FS, "."); err != nil {
		log.Error("migrate", "error", err)
		os.Exit(1)
	}
	accountConn, err := grpcserver.Dial(config.String("ACCOUNT_ADDR", "127.0.0.1:9002"))
	if err != nil {
		log.Error("dial accounts", "error", err)
		os.Exit(1)
	}
	defer accountConn.Close()

	// Device tokens are encrypted at rest (envelope encryption): the key comes
	// from kms-service (KMS_ADDR) or, for local development, PUSH_TOKEN_KEK.
	kek, err := kms.MasterKey(ctx, log, pool, "notification-service/push-tokens", "PUSH_TOKEN_KEK")
	if err != nil {
		log.Error("push token key", "error", err)
		os.Exit(1)
	}
	tokens, err := pgstore.NewTokenCrypto(ctx, pool, kek)
	if err != nil {
		log.Error("push token crypto", "error", err)
		os.Exit(1)
	}
	store := pgstore.NewStore(pool, tokens).WithLogger(log)
	if n, err := store.EncryptExistingTokens(ctx, 500); err != nil {
		log.Error("encrypt existing push tokens", "error", err)
		os.Exit(1)
	} else if n > 0 {
		log.Info("existing push tokens encrypted", "devices", n)
	}
	// During a rolling deploy an old replica can still write a clear token: convert those too.
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if n, err := store.EncryptExistingTokens(ctx, 500); err != nil {
					log.Error("encrypt existing push tokens", "error", err)
				} else if n > 0 {
					log.Info("existing push tokens encrypted", "devices", n)
				}
			}
		}
	}()
	// Pushes go to a sandbox provider: there is no APNs / FCM integration and no provider key.
	app := application.New(store, clients.NewAccounts(accountv1.NewAccountServiceClient(accountConn)), application.LogSender{Log: log}, log).
		WithPush(&push.Fake{Log: log})

	if brokers := kafka.Brokers(config.String("KAFKA_BROKERS", "")); len(brokers) > 0 {
		defer kafka.Start(ctx, kafka.ConsumerConfig{
			// A new deployment notifies what happens from (just before) now on.
			Brokers: brokers, Group: "notification-service", NewGroupLookback: 10 * time.Minute,
			Topics: []string{"bank.account.events", "bank.transaction.events", "bank.pix.events", "bank.card.events",
				"bank.credit.events", "bank.payment.events", "bank.user.events", "bank.statement.events", "bank.identity.events"},
		}, log, app.HandleEvent)()
	}
	go store.Listen(ctx, log, app.Wake)
	go app.RunDeliveries(ctx, config.Duration("DELIVERY_INTERVAL", time.Second))
	// Finished pushes and revoked devices are purged after PUSH_RETENTION (default 30 days).
	go postgres.RunRetention(ctx, pool, log, append([]postgres.RetentionRule{
		postgres.InboxRetention(30 * 24 * time.Hour),
	}, pgstore.PushRetention(config.Duration("PUSH_RETENTION", 30*24*time.Hour))...), time.Hour)

	srvOpts, err := grpcserver.OptionsFromEnv()
	if err != nil {
		log.Error("tls", "error", err)
		os.Exit(1)
	}
	srv := grpcserver.New(log, srvOpts)
	notificationv1.RegisterNotificationServiceServer(srv, grpcapi.NewServer(app, config.Duration("STREAM_POLL_INTERVAL", 15*time.Second)))
	if err := grpcserver.Serve(ctx, log, srv, config.String("GRPC_ADDR", ":9011")); err != nil {
		log.Error("serve", "error", err)
		os.Exit(1)
	}
}
