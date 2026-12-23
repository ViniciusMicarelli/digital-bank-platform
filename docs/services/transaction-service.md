# transaction-service

## Responsibility

Orchestrates money movements that involve more than one step or service, using **sagas** ([ADR-0008](../decisions/0008-orchestrated-sagas.md)).

## Transaction Types

| Type | Initiated by | Steps |
|---|---|---|
| `INTERNAL_TRANSFER` | app | check destination → consume limit → post entry |
| `PIX_OUT` | pix-service | consume limit → hold → *(SPI)* → capture / release + restore limit |
| `PIX_IN` | pix-service | check destination → post entry |
| `DEBIT_CARD_PURCHASE` | card-service | consume limit → hold → *(clearing)* → capture (partial allowed) / release |
| `BOLETO_PAYMENT` | payment-service | consume limit → hold → *(clearing)* → capture / release |
| `CREDIT_CARD_PURCHASE`, `CREDIT_INVOICE_PAYMENT`, `CREDIT_CHARGES` | credit-service | post entry (one step) |
| `CARD_REFUND` | card-service | check destination → post entry (card clearing → customer) |
| `CREDIT_CARD_REFUND` | credit-service | post entry (card clearing → credit-receivables) |
| `PIX_MED_BLOCK` | pix-service | hold up to the available balance of the receiver *(bank-funded, no limits)* → capture to the payer / release |
| `SAVINGS_DEPOSIT` | savings-service | check source → post entry (checking → box; no limits) |
| `SAVINGS_WITHDRAWAL` | savings-service | check destination → post entry (box → checking) |
| `SAVINGS_YIELD` | savings-service | post entry (savings-yield → box) |

## State Machine

```mermaid
stateDiagram-v2
    [*] --> PENDING
    PENDING --> COMPLETED: entry posted
    PENDING --> RESERVED: hold created (two-phase)
    PENDING --> COMPENSATING: business refusal
    RESERVED --> COMPLETED: capture
    RESERVED --> COMPENSATING: compensate / reservation timeout
    COMPENSATING --> FAILED: hold released, limit restored
    COMPLETED --> [*]
    FAILED --> [*]
```

## How the Saga Stays Correct

- **Idempotent steps.** Downstream keys derive from the transaction ID (`txn:<id>:entry`, `txn:<id>:hold`, limit usage keyed by `<id>`), so replaying a step returns the original result.
- **Business vs technical failures.** A refusal (`INSUFFICIENT_FUNDS`, `LIMIT_EXCEEDED`, `DESTINATION_NOT_ACTIVE`...) compensates and ends `FAILED`. A technical error (timeout, service down) leaves the saga where it is and returns `UNAVAILABLE`; the caller can retry with the same key.
- **No blind compensation.** A `PENDING` saga is never compensated from outside: its last step may have succeeded with the response lost. It only moves forward.
- **Leases.** One runner owns a saga at a time (`locked_until`), so a client retry and the recovery worker never run it concurrently.
- **Recovery worker.** Every few seconds it resumes `PENDING`/`COMPENSATING` sagas untouched for 10 s, and compensates `RESERVED` ones older than 15 min (`RESERVATION_TIMEOUT`).
- **Audit.** Every step outcome is recorded in `saga_steps`.

## gRPC API

Defined in [`contracts/proto/bank/transaction/v1/transaction.proto`](../../contracts/proto/bank/transaction/v1/transaction.proto).

| Method | Description |
|---|---|
| `CreateTransfer` | Internal transfer (idempotent on `idempotency_key`) |
| `ReserveOutgoing` | Limit + hold, ends `RESERVED` |
| `CompleteTransaction` | Capture the hold. The caller must be allowed to post that transaction type: a `PIX_MED_BLOCK` hold is decided only by pix-service |
| `CompensateTransaction` | Release the hold and restore the limit (same caller rule) |
| `CreditIncoming` | Credit money arriving from outside |
| `GetTransaction` | Current state |

## Events

| Publishes | Consumes |
|---|---|
| `transaction.initiated` | — |
| `transaction.completed` | |
| `transaction.failed` | |

## Dependencies

- `ledger-service` (gRPC)
- `account-service` (gRPC, limit checks)

## Bank-funded types

`SAVINGS_YIELD` and `MANUAL_CREDIT` are paid out of the bank's own cost accounts, so being an allowed caller is not enough: each is accepted only from its workload's mTLS identity (`savings-service`, `backoffice-service`; `PERMISSION_DENIED CALLER_NOT_ALLOWED` otherwise). A manual credit is one step and consumes no limits; the receiving account must be active.
