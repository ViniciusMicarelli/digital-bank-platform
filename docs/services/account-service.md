# account-service

## Responsibility

The lifecycle of customer checking accounts. It does **not** store balances: those belong to `ledger-service`.

## Capabilities

- Open an account only after KYC approval (user-service `GetIdentity`): the holder name and CPF are the verified ones; a different CPF in the request is refused (`DOCUMENT_MISMATCH`); branch + account number
- Block, unblock and close accounts
- Transaction limits (daily, per transaction, night time) configurable by the customer
- Balance queries (delegated to `ledger-service`)

## Account State Machine

```mermaid
stateDiagram-v2
    [*] --> ACTIVE: opened
    ACTIVE --> BLOCKED
    BLOCKED --> ACTIVE
    ACTIVE --> CLOSED: zero balance required
    CLOSED --> [*]
```

## gRPC API

Defined in [`contracts/proto/bank/account/v1/account.proto`](../../contracts/proto/bank/account/v1/account.proto).

| Method | Description |
|---|---|
| `OpenAccount` | Create the ledger account, then the account (idempotent on `idempotency_key`) |
| `GetAccount` / `ListAccounts` | Account details, accounts of a customer |
| `GetBalance` | Proxy to the ledger balance |
| `BlockAccount` / `UnblockAccount` | Change status |
| `CloseAccount` | Close the account (zero balance, nothing held) |
| `GetBalanceAt` | The posted balance at an instant (from the ledger; the annual income report) |
| `GetLimits` / `UpdateLimits` | Limits and current usage |
| `ConsumeLimit` | Check **and record** an outgoing amount atomically (idempotent on `transaction_id`) |
| `RestoreLimit` | Give the usage back (saga compensation) |

## Limits

- Per transaction, daily (resets at local midnight, `America/Sao_Paulo`) and nightly (20:00–06:00, a window that crosses midnight).
- Defaults: R$ 5.000 per transaction, R$ 20.000 per day, R$ 1.000 per night. The daily limit is capped at R$ 100.000 without manual review.
- `ConsumeLimit` locks the account row, sums the usage and inserts a usage row in one transaction, so concurrent transfers cannot jointly exceed a limit. A separate read-only check would allow that race.

## Opening Flow

1. The account ID is derived from the idempotency key (UUIDv5), so retries target the same ledger account.
2. `ledger.CreateLedgerAccount` (idempotent on ID).
3. Insert the account, its default limits and `account.opened` in the outbox, in one transaction.

If step 3 fails, retrying with the same key completes it. An orphan ledger account would only ever hold a zero balance.

## Events

| Publishes | Consumes |
|---|---|
| `account.opened` | — (asks user-service synchronously when opening) |
| `account.blocked` | |
| `account.unblocked` | |
| `account.closed` | pix-service removes the keys, card-service cancels the cards, notification-service tells the customer |
| `account.limits.changed` | |

## Dependencies

- `ledger-service` (gRPC): creates ledger accounts and reads balances

## Personal data at rest (DB-58 expand phase)

- **Holder name.** Migrations `0005`/`0006` add `holder_name_enc` (AES-256-GCM under the service key, bound to `account-holder:<account id>`). New accounts write it and the original `holder_name` together; reads prefer the ciphertext and use the plaintext only when it is `NULL`. A present ciphertext that cannot be decrypted returns an error and never falls back. On startup `BackfillHolderNames` converts the remaining rows (batches of 100, one transaction per row under a row lock, idempotent, existing ciphertexts and `updated_at` untouched, a failing row rolled back whole). Rerun it after the last old binary drained.
- **Document.** The CPF was already stored only as `document_enc` plus the `document_index` blind index (migrations `0002`/`0003`, bound to `account-document:<account id>`), so no new column or backfill was needed. The document is not unique by design (a customer can hold several accounts); the unique keys are the idempotency key and the account number.
- **Keys.** Both fields use the service-wide key from `ACCOUNT_KEK`, not per-customer keys. There is no key rotation in this service. This does **not** make them crypto-shreddable; cross-service key ownership, retention and shred are pending decisions.
- **Still in plaintext:** `holder_name` (until a contract phase), plus copies in the ledger, events, logs and backups.

## Data

`accounts`, `account_limits`, `outbox`, `inbox`.
