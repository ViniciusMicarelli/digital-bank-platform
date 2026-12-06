# Digital Bank Platform

**[▶ Live demo](https://viniciusmicarelli.github.io/digital-bank-platform/)**: the web app with fictitious data, running entirely in your browser. One click to sign in, nothing is sent to a server.

A digital bank built in **Go** as event-driven microservices, with web and mobile apps. It covers everyday banking in Brazil—from Pix and cards to credit, boletos and savings boxes—on top of production-minded patterns for money movement, security and operations.

Explore the full stack locally in five minutes, then follow the implementation decisions behind its ledger, sagas, encryption and observability.

[![CI](https://github.com/ViniciusMicarelli/digital-bank-platform/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ViniciusMicarelli/digital-bank-platform/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

## Highlights

- **Exact, balanced money movement:** integer minor units and a double-entry ledger with database-enforced invariants and append-only postings.
- **Recoverable distributed workflows:** orchestrated sagas with transactional outbox and inbox, retries, deduplication and compensation.
- **Zero-trust service network:** mutual TLS 1.3, SPIFFE workload identities and caller-level authorization.
- **Keys stay behind a KMS:** envelope encryption, key rotation and encrypted sensitive fields.
- **Accountable operations:** four-eyes approvals and an append-only audit trail chained by hash.
- **Safe retries and concurrency:** idempotency keys, request fingerprints, database locking and recovery workers.
- **Traces and metrics across services:** OpenTelemetry, Jaeger, Prometheus, alert rules and Grafana.
- **Deployable infrastructure:** Helm and AWS Terraform, validated in CI.

See [architecture](docs/architecture/overview.md), [security](docs/architecture/security.md), [deployment](docs/deployment.md) and the [architecture decisions](docs/decisions/README.md) for details.

```bash
make up     # dev certificates, Postgres, Kafka, Redis, 14 backend services, Jaeger, Prometheus
make demo   # a customer journey through the REST API
make e2e    # end-to-end tests against the running stack
```

## Architecture

```mermaid
flowchart LR
    C([Client]) -->|REST + JWT| GW[api-gateway]
    GW -->|gRPC: login, JWKS| IDN[identity-service]
    GW -->|gRPC| ACC[account-service]
    GW -->|gRPC| TRX[transaction-service]
    GW -->|gRPC| PIX[pix-service]
    GW -->|gRPC| STM[statement-service]
    GW -->|gRPC| CRD[card-service]
    GW -->|gRPC| CRE[credit-service]
    GW -->|gRPC| PAY[payment-service]
    GW -->|gRPC stream| NTF[notification-service]
    GW -->|gRPC| USR[user-service]
    GW -->|gRPC: audit, four-eyes| BO[backoffice-service]
    GW -->|gRPC| SAV[savings-service]
    SAV -->|gRPC: deposits, yield| TRX
    SAV -->|gRPC: box accounts| LED
    BO -->|gRPC: approved actions| ACC
    ACC -->|gRPC: verified identity| USR
    PAY -->|gRPC| TRX
    CRD -->|gRPC: credit purchases| CRE
    CRE -->|gRPC| TRX
    CRD -->|gRPC| TRX
    CRD -->|gRPC| ACC
    PIX -->|gRPC| TRX
    PIX -->|gRPC| ACC
    PIX -.->|DICT / SPI| BCB[(Central Bank<br/>simulated)]
    TRX -->|gRPC| ACC
    TRX -->|gRPC| LED[ledger-service]
    ACC -->|gRPC| LED

    LED & ACC & TRX & PIX -.->|outbox relay| K[(Kafka)]
    K -.->|account.*, transaction.*| STM
    K -.->|account.closed| PIX
    K -.->|account.*| CRD
    K -.->|all domain events| NTF
```

Each service owns its PostgreSQL database and follows a hexagonal layout (`domain` → `application` → `ports` → `adapters`).

## Features by area

- **Accounts and onboarding:** account lifecycle, limits, encrypted customer profiles and KYC review. [account](docs/services/account-service.md) · [identity](docs/services/identity-service.md) · [user](docs/services/user-service.md)
- **Pix:** keys, transfers, QR codes, scheduled and recurring payments, refunds. [Pix service](docs/services/pix-service.md)
- **Cards:** debit and credit cards, wallet tokens, purchase controls, disputes and temporary virtual cards. [Card service](docs/services/card-service.md)
- **Credit:** credit lines and score, invoices, installment plans, fees and limit reviews. [Credit service](docs/services/credit-service.md)
- **Boletos:** validation, payment, overdue charges and scheduling. [Payment service](docs/services/payment-service.md)
- **Savings boxes (*caixinhas*):** goals, deposits, withdrawals, scheduled saving and daily yield. [Savings service](docs/services/savings-service.md)
- **Spending and budgets:** categorized spending, monthly budgets and threshold notifications. [Statement service](docs/services/statement-service.md)
- **Statements:** event-projected feed, search, receipts and CSV export. [Statement service](docs/services/statement-service.md)
- **Notifications:** in-app inbox, preferences and live updates. [Notification service](docs/services/notification-service.md)
- **Security:** MFA, mTLS, encryption, key management and rate limits. [Identity](docs/services/identity-service.md) · [security architecture](docs/architecture/security.md)
- **Back office:** KYC queue, customer files, account actions, card disputes, credit reviews, four-eyes approvals and verified audit trail. [Back-office service](docs/services/backoffice-service.md)
- **LGPD:** customers can access and download their data. [User service](docs/services/user-service.md)

The services communicate through the [API gateway](docs/services/api-gateway.md); money is recorded by the [ledger](docs/services/ledger-service.md) and coordinated by the [transaction service](docs/services/transaction-service.md).

## Web App

A customer app in [`apps/web`](apps/web) (React, TypeScript, Tailwind, GSAP): onboarding with KYC, Pix, cards, credit, boletos and notifications that arrive live, in light and dark themes. `make up` serves it on http://localhost:8081. An [online demo](https://viniciusmicarelli.github.io/digital-bank-platform/) of the same screens runs on GitHub Pages with simulated data in the browser (see [`apps/web/README.md`](apps/web/README.md#online-demo)).

| Light | Dark |
|---|---|
| ![Home, light theme](docs/images/web-home-light.png) | ![Home, dark theme](docs/images/web-home-dark.png) |
| ![Sign up](docs/images/web-signup-light.png) | ![Card revealed with its back flipped](docs/images/web-cards-dark.png) |

## Mobile App

The same bank on iOS and Android in [`apps/mobile`](apps/mobile) (Expo, React Native, Reanimated; native Liquid Glass tab bar on iOS 26), with the same design system and themes: onboarding, Pix with QR codes, cards with step-up, boletos, credit and live notifications, sharing the API client with the web app ([`packages/ts-core`](packages/ts-core)). `make mobile`, then scan the QR code with Expo Go.

| | | |
|---|---|---|
| <img src="docs/images/mobile-home-light.png" alt="Home, light" width="240"> | <img src="docs/images/mobile-home-dark.png" alt="Home, dark" width="240"> | <img src="docs/images/mobile-pix-dark.png" alt="Pix QR Code, dark" width="240"> |

## What Is Interesting Here

**Money is exact.** Amounts are `int64` minor units with overflow and currency checks; floats never appear, not even in JSON (`"amount": "10.50"`). → [`packages/go-common/money`](packages/go-common/money/money.go)

**The ledger cannot be wrong quietly.** Entries must sum to zero, checked in Go *and* by a deferred Postgres constraint trigger. Postings are append-only (enforced by triggers); corrections are reversals. Balance rows are locked with `SELECT … FOR UPDATE` in a fixed order, so concurrent transfers cannot deadlock or overdraw. A randomized concurrent test checks every invariant afterwards. Removing the row lock makes it fail. → [ledger tests](services/ledger-service/internal/application/service_test.go)

**Every retry is safe.** Each money-moving call carries an idempotency key plus a request fingerprint ([ADR-0016](docs/decisions/0016-idempotency.md)). The same key with a different request is rejected, not silently accepted.

**Sagas that recover.** Business refusals (insufficient funds, limit exceeded) compensate; technical failures (a service down) leave the saga in place, and a worker resumes it. A `PENDING` saga is never compensated from outside, because its last step may have succeeded with the response lost. Leases stop two runners from executing one saga. → [saga](services/transaction-service/internal/application/saga.go)

**Events without dual writes.** State and its event commit in one transaction (outbox). A relay publishes to Kafka with `FOR UPDATE SKIP LOCKED`. Consumers deduplicate with an inbox table in the same transaction as their effects, retry with backoff and dead-letter poison messages. → [events](docs/events/README.md)

**Pix, end to end.** Keys with real validation (CPF check digits, E.164 phones), lookup with masked documents, E2E IDs, cross-bank payments that reserve funds, record the SPI intent before calling it, then capture or release. BR Code QR codes ("copia e cola", EMV + CRC16) — static, one-time, and dynamic ones whose payload is a JWS signed by the bank — scheduled and recurring Pix, Pix Automático mandates, and refunds that can never exceed what was received, even concurrently. The Central Bank systems are simulated behind ports.

**Card authorization in milliseconds, safely.** A purchase is checked (status, expiry, CVV derived with an issuer key instead of stored, controls, MCC) and the money reserved through the same saga as Pix, in single-digit milliseconds at p99 locally. The authorization is recorded as "to be reversed" before any money moves, so a timeout answers `91` and a worker releases whatever was reserved. Card numbers live only in an encrypted vault. → [cards](docs/services/card-service.md)

**Authentication done properly.** Passwords hashed with argon2id, lockout, TOTP MFA with replay protection. Access tokens are Ed25519 JWTs: the gateway verifies them from a JWKS and cannot mint them. Refresh tokens rotate, and replaying an old one revokes the whole session. Signing keys and TOTP seeds are encrypted at rest. → [identity](docs/services/identity-service.md)

**Zero trust inside.** Services talk over mutual TLS 1.3 with SPIFFE identities, and each one authorizes its callers: the gateway's certificate gets `PERMISSION_DENIED` from the ledger. CPFs are encrypted at rest with a blind index (an expand/contract migration encrypted the existing rows), and rate limits are shared across gateway replicas through Redis. → [security](docs/architecture/security.md)

**Operable.** A KMS keeps master keys out of the services (envelope encryption, rotation, imported legacy keys), certificates rotate without restarts, a reconciliation job re-proves the ledger every few minutes, retention jobs keep tables small, and restarts are invisible to callers. A Helm chart (with NetworkPolicies mirroring the mTLS matrix) and AWS Terraform are validated in CI. → [deployment](docs/deployment.md)

**Observable.** One request is one trace across all services (OpenTelemetry → Jaeger). Correlation IDs travel through gRPC metadata and Kafka events. Prometheus metrics with low-cardinality labels, business counters, alert rules and a Grafana dashboard. → [observability](docs/architecture/observability.md)

## Try it in 5 minutes

You need Docker with Compose v2.24 or newer, at least 6 GB of memory assigned to Docker, Go 1.26+, Node.js 24+, and `jq`. The running stack uses about 2.8 GB; `make up` builds one service image at a time to reduce peak build memory. On a first run, allow roughly 5–10 minutes for the image builds and startup; later runs use the local image cache.

```bash
make up      # build and start everything
make seed    # demo customers, analysts and data in every feature
make totp    # current sign-in codes for the demo analysts
make demo    # walk through the public API
```

Demo accounts use the password `correct horse battery staple`. Try `ana@example.com` for the customer journey, `analista@digitalbank.dev` for the back office, or `revisora@digitalbank.dev` to approve a four-eyes request. Run `make totp` to get analyst sign-in codes. See [all demo accounts and scenarios](docs/testing.md).

```text
▶ Ana's statement (built asynchronously from Kafka events)
2026-11-17T16:56:09  D     80.00  PIX_OUT  Maria Oliveira
2026-11-17T16:56:09  D    120.00  INTERNAL_TRANSFER  Bruno Lima
2026-11-17T16:56:09  C    500.00  PIX_IN  Empresa X
```

| URL | |
|---|---|
| http://localhost:8081 | Web app (customers and back office) |
| http://127.0.0.1:8000 | REST API ([reference](docs/api/README.md)) |
| http://127.0.0.1:16686 | Jaeger traces |
| http://127.0.0.1:9090 | Prometheus (metrics, alerts) |
| http://localhost:3000 | Grafana (`make up-obs`) |

If one of these host ports is already in use, set its environment variable before starting the stack. Defaults are `WEB_PORT=8081`, `GATEWAY_PORT=8000`, `POSTGRES_PORT=54329`, `JAEGER_PORT=16686`, `PROMETHEUS_PORT=9090` and `GRAFANA_PORT=3000`. For example, `WEB_PORT=8181 GATEWAY_PORT=8100 make up`; use the same `WEB_PORT` for `make web-e2e`. `make seed` and `make demo` follow `GATEWAY_PORT` by default (or accept an explicit `API` URL). If using the mobile web app from a different origin, set `CORS_ALLOWED_ORIGINS` to that origin; its default remains `http://localhost:8082`.

### Troubleshooting

- **Docker exits during the build:** this usually means Docker ran out of memory. Assign at least 6 GB to Docker, close other memory-heavy workloads, and retry with `make up`, which builds images sequentially. `make up-fast` uses Docker's parallel build and is intended for machines with more memory.
- **A port is already in use:** set the corresponding `*_PORT` variable from the list above to a free host port, then rerun `make up`. Update any browser URL you open manually; `make web-e2e`, `make seed` and `make demo` use the configured web or gateway port.

For Grafana, start with `make up-obs`; it starts the stack with the observability profile.

Internal gRPC services listen on `:9001`–`:9007` over mTLS, with reflection enabled:

```bash
grpcurl -cacert infrastructure/certs/ca.pem -cert infrastructure/certs/dev-client.pem \
  -key infrastructure/certs/dev-client-key.pem 127.0.0.1:9001 list
```

## Tests

```bash
make test   # unit + integration (real Postgres, one fresh database per test)
make e2e    # black-box tests against docker compose, over gRPC, Kafka and REST
make lint   # gofmt, go vet, buf lint
```

- **Domain**: pure Go, no I/O (ledger rules, limits and the night window, CPF, Pix keys, E2E IDs).
- **Integration**: every repository and use case against PostgreSQL, including concurrency tests (N parallel debits, parallel limit consumption, concurrent saga runs) and a randomized invariant check.
- **End to end**: transfers, two-phase Pix, refusals with compensation, events reaching Kafka with the right correlation ID, Kafka consumers removing keys of closed accounts, the statement converging, and the public API's authorization.

CI runs lint, a check that generated code is up to date, all tests with Postgres, Docker builds of every service, and the e2e suite plus the demo against docker compose.

## Repository

```text
contracts/      Protobuf (buf) + generated Go code
packages/       go-common (money, document) · go-platform (postgres, outbox, inbox, kafka, grpcserver, telemetry…)
services/       one Go module per service
tests/e2e/      end-to-end tests
infrastructure/ Helm chart, Terraform (AWS), Postgres init, Prometheus, alerts, Grafana
docs/           architecture, services, events, API, ADRs, roadmap
```

What is done and what comes next: [ROADMAP.md](docs/ROADMAP.md). Decisions: [ADRs](docs/decisions/README.md).

## What is simulated

This is a local portfolio project, not a bank connected to real financial networks. The Central Bank's **DICT/SPI**, the KYC bureau, card network, boleto clearing and push delivery are simulated behind service boundaries. The apps include sandbox actions for trying those flows. See the [roadmap](docs/ROADMAP.md) for completed phases and what's next.

## License

[MIT](LICENSE)
