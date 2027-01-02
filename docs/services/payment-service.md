# payment-service

## Responsibility

Bill payments: **boletos**, paid now or scheduled, through a two-phase saga against a simulated registry (CIP) and clearing network.

## Capabilities

| Capability | Status |
|---|---|
| Parse a linha digitável (47 digits, with or without punctuation) or a barcode (44): field check digits (modulo 10), general check digit (modulo 11), bank, amount, due date factor (including the February 2025 factor restart) | ✅ |
| Lookup before paying: payee from the registry, nominal amount, and charges when overdue (2% fine + 1% a month pro rata); due dates on weekends move to Monday; refused 59 days after the due date | ✅ |
| Pay now: hold the money (limits apply), settle with the clearing network, then capture or release | ✅ |
| Boletos without an amount (the payer informs it) | ✅ |
| Schedule a payment up to the due date (re-quoted on the day), cancel while scheduled | ✅ |
| A boleto is paid once: a partial unique index forbids two live payments of the same barcode | ✅ |
| Crash safety: every state is stored before the next call; a worker resumes stuck payments with the same idempotency keys | ✅ |
| Sandbox: issue valid boletos (normal, already paid, refused by the payee's bank) | ✅ |
| Utility and tax bills (arrecadação, 48 digits), bank holidays, partial payments, DDA | planned |

## Payment States

```mermaid
stateDiagram-v2
    [*] --> SCHEDULED: date in the future
    [*] --> CREATED
    [*] --> REJECTED: registry refuses (already paid, expired)
    SCHEDULED --> CREATED: on the day (re-quoted)
    SCHEDULED --> CANCELLED
    CREATED --> FUNDS_RESERVED: limit + hold (BOLETO_PAYMENT)
    CREATED --> REJECTED: funds / limits
    FUNDS_RESERVED --> SENT_TO_CLEARING
    SENT_TO_CLEARING --> COMPLETED: capture
    SENT_TO_CLEARING --> FAILED: payee's bank refuses, hold released
```

The money goes from the customer to the ledger's internal `boleto-settlement` account (`BOLETO_PAYMENT`, two-phase like Pix out; transaction-service releases a reservation stuck for 15 minutes).

## Simulated Network

| Free field starts with | Behavior |
|---|---|
| `00000` | The registry says the boleto was already paid (`BOLETO_ALREADY_PAID`) |
| `99999` | The payee's bank refuses the settlement (`SETTLEMENT_REJECTED`); the hold is released |
| anything else | Settles |

Sandbox boletos (`POST /v1/sandbox/boletos`) are registered with their payee name, so lookups show it.

## gRPC API

Defined in [`contracts/proto/bank/payment/v1/payment.proto`](../../contracts/proto/bank/payment/v1/payment.proto). Callers: api-gateway.

| Method | Description |
|---|---|
| `LookupBoleto` | Parse, validate and quote |
| `PayBoleto` | Pay now or schedule (idempotent) |
| `GetBoletoPayment` / `ListBoletoPayments` | Query |
| `CancelBoletoPayment` | Cancel a scheduled payment |
| `IssueSandboxBoleto` | Sandbox only |

## Events

| Publishes (`bank.payment.events`) | Consumes |
|---|---|
| `boleto.payment.scheduled`, `boleto.payment.completed`, `boleto.payment.failed`, `boleto.payment.rejected`, `boleto.payment.cancelled` | — |

## Dependencies

- `transaction-service` (limits, hold, capture, release)

## Data

`boleto_payments`, `sandbox_boletos`, `outbox`, `inbox`.

## Durable replay recovery (DBANK-0101)

A repeated payment request now reads its durable result by idempotency key before
registry quoting and date-sensitive scheduling validation. Registry outages cannot
turn a stored result into a new failure. The returned result is the current
persisted payment, including its original ID, status, monetary values and
transaction reference; replay does not advance an unfinished saga or move money.
The recovery worker remains responsible for unfinished payments.

Identity still includes account, normalized barcode, nominal amount and civil
payment date. For omitted dates, replay uses the original creation day in
America/Sao_Paulo, so retrying after midnight does not change request identity.
An explicitly scheduled payment must retain its original date, even when retrying
after that date. Omitting a future schedule or changing its date conflicts.
Fixed-amount validation and boleto parsing still run before lookup.
The existing unique-key Insert check remains authoritative for concurrent first
requests that both miss the early read. No migration or wire contract changes.

Database lookup errors fail closed. New requests must still quote successfully;
a failed quote does not consume the key. Replays do not reprice overdue charges.
Clients must poll the payment to observe later processing; a retry is not a
command to restart settlement.

Regression coverage uses a real isolated PostgreSQL with simulated registry,
clearing and transaction dependencies: 20 concurrent replays for each of six
states (completed, scheduled, cancelled, in-flight, rejected, failed), midnight/date
changes, altered account/barcode/date/amount, open-amount boletos, database errors,
and failed quote followed by reuse of the same key. The new replay tests fail
against the original application implementation (negative control).
