# Trying it out

Everything runs locally with Docker; nothing is hosted. The card network,
the Central Bank (DICT/SPI), the identity bureau and the boleto clearing are
simulated, and the web and mobile apps show *Ambiente de testes* boxes to
play them (receive a Pix from another bank, swipe the card, issue a boleto).

Use Docker with Compose v2.24 or newer and assign at least 6 GB of memory to
Docker. The running stack uses about 2.8 GB. `make up` builds service images
sequentially to limit peak memory; allow roughly 5–10 minutes on the first run.
The `make up-fast` target builds in parallel for machines with more memory.

## Start

```bash
make up       # build and start the stack (first time: a few minutes)
make seed     # demo customers with data in every feature (safe to rerun)
make totp     # current TOTP codes of the analysts
```

`make up-obs` adds Grafana. `make down` stops everything; `docker compose down -v` also wipes the data.

If Docker exits during an image build, it likely ran out of memory: give Docker
at least 6 GB, close other memory-heavy workloads, and retry with `make up`.
If a host port is occupied, choose a free one with the corresponding variable:
`WEB_PORT` (8081), `GATEWAY_PORT` (8000), `POSTGRES_PORT` (54329),
`JAEGER_PORT` (16686), `PROMETHEUS_PORT` (9090), or `GRAFANA_PORT` (3000).
For example: `WEB_PORT=8181 GATEWAY_PORT=8100 make up`. Open the web app at the
selected web port; `make web-e2e` uses `WEB_PORT`, and `make seed` / `make demo`
use `GATEWAY_PORT` (or an explicit `API` URL). When serving the mobile web app
from a different origin, set `CORS_ALLOWED_ORIGINS` to that origin; the default
is `http://localhost:8082`.

The Pix contestation (simulated MED, phase 46) is covered by: domain state-machine tests; Postgres integration tests in pix-service (block only what is left, accept exactly once with concurrent analysts, reject and expiry release once, decision × expiration × spending races, recovery worker, database CHECKs); ledger `HoldUpTo` races; the saga in transaction-service; and `tests/e2e/pix_contestation_test.go` through the gateway.

## Customer money lifecycle regression

`tests/e2e/money_lifecycle_test.go` follows R$ 500 through a complete customer
journey against real services in the Compose stack. It runs as part of `make e2e`
and the existing CI e2e job. To run only this regression after `make up`:

```bash
TLS_CA="$PWD/infrastructure/certs/ca.pem" \
TLS_CERT="$PWD/infrastructure/certs/dev-client.pem" \
TLS_KEY="$PWD/infrastructure/certs/dev-client-key.pem" \
go test -race -tags e2e -count=1 -timeout 3m -v ./tests/e2e \
  -run '^TestCustomerMoneyLifecycle$'
```

The test creates fresh customers and checks:

- KYC is required before opening an account; retrying opening preserves its ID.
- Savings deposits and withdrawals preserve centavos, reject insufficient funds
  and cross-customer writes, and move money once when retried.
- Same-bank Pix and partial refunds preserve transfer identity, refund lineage
  and both balances; an excessive refund moves no money.
- Closing refuses checking and savings balances. Closing a funded savings box
  returns its balance once, and a retried final transfer drains the account once.
- Account closure rejects another customer, closes an empty box, and eventually
  cancels the card and removes the Pix key. Repeated closure is refused.
- Posted and available ledger balances match at every stage, with no pending
  holds and exactly the original R$ 500 across the two customers and their boxes.
- Both customers' complete, paginated statements contain precisely the expected
  movements and reconcile to their final balances, including closed-account
  history. Paginated ledger postings independently match every expected signed
  amount; each referenced journal entry balances to zero and contains its posting.

All business writes go through REST. Read-only ledger gRPC calls use the
development client certificate for independent accounting assertions. The test
uses fresh IDs, no seeded customers or analyst TOTP state, and bounded polling
for asynchronous consumers. Services and storage are real; external Pix and KYC
networks remain the platform's simulators. This covers the successful lifecycle
and business refusals, not crash recovery, network fault injection, browser flows
or production integrations. Do not run sandbox tests against production.

## Environments

| URL | What |
|---|---|
| http://localhost:8081 | Web app: customers and, for analysts, the back office |
| http://localhost:8000 | REST API ([reference](api/README.md)) |
| `make mobile` | Mobile app with Expo: scan the QR code with Expo Go on a phone on the same network. The Expo dev server also forwards the API (`/v1/*`) to the gateway, so if the app loads, the API answers; `w` opens it in the browser. On iPhone, allow Expo Go to use the local network (Settings → Privacy → Local Network) |
| http://localhost:16686 | Jaeger: a trace per request across services |
| http://localhost:9090 | Prometheus: metrics and alert rules |
| http://localhost:3000 | Grafana (`make up-obs`), anonymous viewer |

## Automated banking journeys

With the local stack running, `make e2e-banking` runs three REST journeys with
Go's race detector. They also run automatically as part of `make e2e` in CI.
Each run creates fresh customers and accounts; no demo seed is required.

- **Payment to reconciliation:** registration, login, approved KYC, idempotent
  account opening, sandbox funding, dynamic one-time QR creation and decoding,
  payment and exact retries. Changed retry bodies return an idempotency conflict;
  a different customer using the same header gets an independent request and
  cannot retrieve the first customer's payment. A new key cannot pay a used charge.
- **Partial refund:** the receiver's incoming Pix is linked by E2E ID, the refund
  can be retried without moving money twice, and over-refunds are refused.
  Both accounts' posted and available balances, zero pending balances, transfer
  records and refunded total are checked.
- **Read-side reconciliation:** the event-driven statements converge to exact
  movement sets, paginated one item at a time with duplicate checks. Both sides
  reference the same transaction. Receipts match the statement, public checks
  mask names, cross-customer reads are refused, and parsed CSV rows match the
  amounts, signs, descriptions, counterparties, E2E IDs and oldest-first order.
- **Insufficient funds:** a failed attempt leaves both balances intact, remains
  failed after funding, and releases the charge for payment with a fresh key.
- **Competing payers:** simultaneous HTTP requests from two funded customers
  produce exactly one successful payment, one receiver credit and no pending
  money. The winning request can be replayed.

```bash
make e2e-banking
# Alternative gateway port for an isolated local stack:
GATEWAY_URL=http://127.0.0.1:18000 make e2e-banking
```

These are integration tests against real local services, PostgreSQL, Redis and
Kafka. The identity bureau and external funding use the existing sandbox.
They do not validate a real bank connection, browser/mobile UI or crash recovery.
Statement polling has a 20-second convergence budget; journey JSON and CSV
requests have 20-second transport timeouts.

## Money flow, end to end (`make e2e-money`)

`make e2e-money` (`scripts/e2e-money.sh`) runs `tests/e2e/money_flow_test.go`
against the real stack: real services, PostgreSQL, Redis and Kafka, no mocks.
If no gateway answers on `GATEWAY_URL` (default `http://127.0.0.1:8000`) it
starts its own Compose project (`E2E_PROJECT`, default `digital-bank-e2e-money`),
runs the test with the race detector and removes the containers, networks and
volumes it created (`KEEP_STACK=1` keeps them). With `make up` already running
it uses that stack and leaves it alone.

It covers, through the public REST API (gRPC only to audit the ledger):

- **Sign-up and login:** wrong password and unknown e-mail give 401, no token
  gives 401, account opening is refused until KYC is approved, opening is
  idempotent.
- **Money movement:** sandbox funding, Pix to another customer and to another
  bank, internal transfer, with balances checked on both sides at every step
  (posted equals available, nothing pending).
- **Idempotency:** the same `Idempotency-Key` retried moves money once; sent 12
  times at once it still moves money once (Pix and internal transfer); the same
  key with another body is `409 IDEMPOTENCY_CONFLICT`; a different key moves
  money again; a client that gives up after 1 to 80 ms (an uncertain failure)
  and retries with the same key ends with exactly one debit.
- **Limits of funds:** an overdraft is refused and moves nothing; twelve
  competing 30.00 payments from 100.00 let exactly three through.
- **Access:** another customer gets 404 on the account's balance, statement,
  Pix list, keys, closure check, transfers and closing, and reusing someone
  else's key is an independent request.
- **Outage:** `TestMoneyFlowServiceOutage` freezes `ledger-service` while a Pix
  is sent, then unfreezes it and retries with the same key: one debit, one
  transfer. It needs Docker, so it runs when the script started the stack or
  when `E2E_COMPOSE_PROJECT` names the running project (a stack you started
  yourself). The script unpauses `ledger-service` on exit, Ctrl-C or timeout; if
  you run `go test` directly and it is killed, run
  `docker compose -p <project> unpause ledger-service`.
- **Statements:** both sides' statements, paged, list no movement twice and
  add up to the balance.
- **Closure:** blocked with `BALANCE` and `409 CLOSURE_BLOCKED` while there is
  money, with nothing changed.
- **Ledger:** every journal entry of the three customers nets to zero, each
  account's postings add up to its balance, and the customers together hold
  exactly the funded money minus what was sent to other banks.

The existing `TestCustomerMoneyLifecycle` (`make e2e`) covers the closing
path after the balance is drained; `TestDynamicQRBanking*` covers QR payments.

## Accounts

Password for every account: `correct horse battery staple`.

| Login | Who | What to try |
|---|---|---|
| `ana@example.com` | Customer with a balance, Pix key, virtual card, credit line with an open invoice and a savings box (*Caixinhas*) | Pix (key, QR code, refund, schedule), card (reveal with step-up, wallet, purchases, dispute), savings boxes (save, withdraw, simulate a month of yield), spending by category (*Gastos*), invoice payment, the boleto printed by `make seed`, notifications live; her "LOJA ONLINE BRASIL" purchase is under dispute |
| `bruno@example.com` | Customer whose account an analyst blocked | Everything is refused while blocked; an unblock request waits for a second analyst |
| `carla@example.com` | Politically exposed person | Her KYC is in manual review: no account until an analyst decides |
| `analista@digitalbank.dev` | Analyst (TOTP) | Back office: KYC queue (Carla), customer files, card disputes (Ana), block accounts, ask to unblock |
| `revisora@digitalbank.dev` | Second analyst (TOTP) | Approve the unblock `analista` asked for (four-eyes: the requester cannot), audit trail with chain verification |

Analysts sign in with a code: run `make totp`, or add the secret to an
authenticator app (development only):

| Analyst | TOTP secret |
|---|---|
| analista@digitalbank.dev | `JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP` |
| revisora@digitalbank.dev | `KRSXG5CTMVRXEZLUKRSXG5CTMVRXEZLU` |

A code works once, and five wrong ones lock the login for 15 minutes.

New customers: sign up at http://localhost:8081/criar-conta. Any valid CPF
is approved; a CPF starting with `111` is rejected (irregular) and one
starting with `222` goes to manual review (PEP).

## Card numbers

Cards are issued with BIN `999999` (wallet tokens `999998`), which no real
issuer uses; the number, expiry and CVV are shown after confirming the
password. Purchases are made with *Passar o cartão* in the card screen.
