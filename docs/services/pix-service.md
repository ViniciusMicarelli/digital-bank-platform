# pix-service

## Responsibility

Pix, the Brazilian instant payment system. Integrations with the Central Bank (**DICT** for keys, **SPI** for settlement) are **simulated** behind ports.

## Capabilities

| Capability | Status |
|---|---|
| Keys: register, list, delete (CPF, email, phone `+55DD9XXXXXXXX`, random EVP). Max 5 per account; a CPF key must be the holder's CPF | ✅ |
| Key lookup: receiver name, masked document (`***.982.247-**`), bank | ✅ |
| Transfer to a customer of this bank (one-step saga) | ✅ |
| Transfer to another bank: reserve → SPI → capture / release | ✅ |
| Incoming transfer from another bank (simulated SPI delivery) | ✅ |
| Keys removed when an account closes (`account.closed` consumer, inbox) | ✅ |
| QR codes: BR Code (EMV QRCPS-MPM + CRC16-CCITT) static or one-time, with amount or open amount, expiry and `txid` | ✅ |
| Paying QR codes, with one-time charges reserved before money moves | ✅ |
| Refunds ("devolução") of received Pix, partial or full, within 90 days | ✅ |
| Dynamic QR codes: the BR Code carries a URL; the charge is served as a JWS signed by the bank and verified by the payer | ✅ |
| Scheduled Pix (a future date) and recurring Pix (weekly / monthly), cancellable | ✅ |
| Pix Automático: receiver-requested, payer-approved mandates with a maximum and a frequency; charges paid on their due dates | ✅ |
| Contacts: recent receivers derived from completed outgoing transfers (no copy kept), plus up to 50 favorites with a nickname (the key must resolve and not be the account's own) | ✅ |

DB-55 frontend contract and recovery/replay guarantees: [Pix QR API](../api/pix-qr-codes.md).

## Outgoing Transfer Flow

```mermaid
stateDiagram-v2
    [*] --> CREATED
    CREATED --> COMPLETED: same bank (transaction-service transfer)
    CREATED --> REJECTED: limits / funds / inactive account
    CREATED --> FUNDS_RESERVED: other bank (limit + hold)
    FUNDS_RESERVED --> SENT_TO_SPI: intent recorded before calling SPI
    SENT_TO_SPI --> COMPLETED: SPI settled → capture
    SENT_TO_SPI --> FAILED: receiving bank refused → release + restore limit
```

- Every downstream call is idempotent: transaction keys are `pix:<transfer id>` (outgoing) and `pix-in:<E2E id>` (incoming), and SPI is idempotent on the E2E ID.
- A lease on the transfer row serializes processing; a recovery worker resumes transfers stuck in `CREATED`, `FUNDS_RESERVED` or `SENT_TO_SPI` (for example when transaction-service was down).
- `SENT_TO_SPI` is saved **before** calling SPI, so after a crash the worker asks SPI again (same E2E ID) instead of guessing.

## QR Codes (BR Code)

`CreateQrCode` renders the "Pix copia e cola" string: TLV fields (`00` format, `01` initiation `11` static / `12` one-time, `26` merchant account with GUI `br.gov.bcb.pix` and the key, `52` MCC, `53` currency `986`, optional `54` amount, `58` country, `59` name, `60` city, `62.05` txid) closed by a CRC-16/CCITT-FALSE checksum in `63`. Names are uppercased ASCII without accents and truncated to the spec's limits.

Paying a code:

1. `DecodeQrCode` checks the checksum and structure, resolves the receiver, and for charges issued here checks the code still matches what was issued (key, amount), is not expired, and is not paid.
2. `PayQrCode` creates the transfer, then **claims** the charge under its processing lease (also during crash recovery) (`UPDATE … WHERE paid_transfer_id IS NULL`) before any money moves. A second payer of a one-time code is refused with `QR_CODE_UNAVAILABLE`.
3. If the payment fails (no funds, refused), the claim is released in the same transaction that marks the transfer failed, so the charge can be paid again.

## Dynamic QR Codes

A dynamic code does not contain the key or the amount, only a URL (`26.25`), e.g. `pix.digitalbank.example/pix/qr/v2/<txid>`. The payer's bank:

1. fetches the URL and gets a compact **JWS** (EdDSA) whose claims follow the Central Bank's Pix API (`txid`, `chave`, `valor.original`, `status`, `calendario`, `solicitacaoPagador`);
2. fetches the receiver bank's JWKS (`/pix/qr/jwks.json`) and verifies the signature;
3. pays only if the status is `ATIVA`; once paid, the endpoint serves the charge as `CONCLUIDA`.

A forged payload (another key, even with the right `kid`) is rejected. The signing key is an Ed25519 key derived from a kms-service data key (`pix-service/qr-signing`). Both endpoints are public, as other banks must reach them.

## Scheduled, Recurring and Automatic Pix

- **Schedules** run on São Paulo dates. Monthly dates are computed from the first date and clamped to the month's end (the 31st runs on Feb 28 and on Mar 31 again).
- A worker (every 30 s) locks each due schedule with `FOR UPDATE SKIP LOCKED`, sends the Pix with the key `sched:<id>:<n>` and records the run, in one transaction: replicas never run an occurrence twice, and a crash mid-run is retried with the same key. A refused occurrence (no funds) is recorded and the schedule moves on.
- **Pix Automático**: the receiver requests a mandate for a payer's key (max amount, weekly or monthly); the payer approves or rejects; the receiver then charges at most once per period and never above the maximum. Each charge is a schedule on its due date. Revoking cancels pending charges, and a charge whose mandate is no longer active is skipped at execution.

## Refunds

A completed incoming Pix can be refunded, fully or in parts, for 90 days. The refund is an outgoing transfer to the payer through the usual reserve → SPI → capture flow.

- The original row is locked while the refund is created, and its `refunded_amount` is increased in the same transaction. Concurrent refunds can never add up to more than was received; a `CHECK (refunded_amount <= amount)` constraint backs this up in the database.
- A refund that fails gives its reservation back, atomically with its status change, so retries never release twice.
- Refunds appear in the statement as `PIX_REFUND`.
- **Same-bank Pix.** When a Pix between two of our customers completes, the receiver gets an incoming record (counterparty: the sender, ISPB of this bank) written in the same transaction, so it can be listed and refunded like any received Pix. Its refund is an internal transfer back to the payer. Money returned by a refund cannot itself be refunded.
- The end-to-end id is unique per direction (`UNIQUE (end_to_end_id, direction)`): the sender's and the receiver's records of a same-bank Pix share it.

## Contestation (simulated MED)

The payer of a `COMPLETED` Pix can contest it (`SCAM` or `ACCOUNT_TAKEOVER`). This simulates the Central Bank's MED; it is **not** the official regulation, and the numbers below are configuration of the simulation.

| Setting | Default | Meaning |
|---|---|---|
| `PIX_MED_OPEN_WINDOW` | 80 days | Time after the Pix in which it can be contested |
| `PIX_MED_ANALYSIS_WINDOW` | 7 days | Time an analyst has before the block is released |
| `PIX_MED_MONTHLY_LIMIT` | 5 | Contestations per payer **customer** per month (all their accounts count) |
| `PIX_MED_REJECT_COOLDOWN` | 0 (never) | Time after a `REJECTED` contestation before the same Pix can be contested again; 0 means never. An `EXPIRED` one (nobody analysed it) never blocks a new contestation |
| `BACKOFFICE_ADDR` | `127.0.0.1:9013` | Where pix-service confirms four-eyes approvals (lazy dial: back office depends on pix-service) |
| `PIX_MED_FOUR_EYES_ABOVE_MINOR` | 1000000 | Amount (in cents) above which a second analyst must approve |

- Only the payer can contest; at most one active contestation per Pix (partial `UNIQUE`). Errors: `NOT_CONTESTABLE`, `CONTESTATION_WINDOW_CLOSED`, `CONTESTATION_ALREADY_ACTIVE`, `CONTESTATION_LIMIT_REACHED` (HTTP 429 at the gateway), `CONTESTATION_REJECTED` (a rejected Pix is not contested again before the cooldown). The Idempotency-Key follows ADR-0016 (same key and body returns the same contestation; same key and another body is `IDEMPOTENCY_CONFLICT`).
- **Intent first.** The contestation is saved as `OPEN` before any money moves; a worker (and the recovery pass at startup) finishes the block, so a restart never leaves an orphan hold.
- **Who decides.** `DecideContestation` is open only to backoffice-service, and to api-gateway below the four-eyes amount. Above it, the names in the request prove nothing: pix-service asks the back office (`ListApprovals`) for an `APPROVED` `PIX_CONTESTATION` approval of that contestation and decision, with two different analysts equal to `decided_by` and `approved_by`; otherwise `APPROVAL_REQUIRED`. A retry of an already recorded decision is idempotent and asks nobody.
- **Retries and manual review.** Each failed recovery attempt is counted (`attempts`, `last_attempt_at`) and the row waits `10 s x 2^(attempts-1)` (up to 15 min) before it is offered again, so a failing row cannot starve the others. A decision whose money step is refused as `INVALID_STATE` three times is parked (`manual_review_at`, `manual_review_reason`; log at error level and metric `pix.contestation.manual_review`) instead of being reported as done: the money did not move, so a person must look. Parked rows are only visible in logs, the metric and the table; see the runbook below.
- **Block.** A `PIX_MED_BLOCK` transaction places a ledger hold on the receiver's account for `min(amount, available balance)` (`HoldUpTo`, atomic, never negative). What could not be held is `unrecoverable`; if nothing is left the contestation ends as `NOT_RECOVERABLE`. The blocked room is reserved on the incoming record's `refunded_amount`, so a normal refund cannot take it.
- **Decision.** `ACCEPT` captures the hold to the payer; `REJECT` or expiry releases it. Each happens once: the status moves in a conditional update, and CHECKs keep `blocked <= amount`, `returned <= blocked` and a second analyst different from the first. A decision after the deadline loses against the expiry, so the order is deterministic.
- Analysts are not notified; they work from the back-office queue and the approvals list.

States: `OPEN → BLOCKED → RETURNED | REJECTED | EXPIRED`, or `OPEN → NOT_RECOVERABLE`.


### Runbook: parked contestations

A contestation is **parked** when its decision was recorded (`ACCEPTING`, `REJECTING` or `EXPIRING`) but the money step failed with `INVALID_STATE` three times. The Pix stays locked in that state (no new contestation, no automatic retry) until a person looks at it. Nothing is lost: the hold is still described by `block_transaction_id`.

**Find them** (pix database):

```sql
SELECT id, status, decision, amount, blocked_amount, block_transaction_id,
       attempts, manual_review_at, manual_review_reason
  FROM pix_contestations
 WHERE manual_review_at IS NOT NULL
 ORDER BY manual_review_at;
```

You are alerted by the `ContestationManualReview` alert (gauge `pix_contestations_manual_review` above 0 for 15 minutes; see the backlog runbook below), the error log `contestation needs manual review` and the counter `pix.contestation.manual_review`. A row that is merely failing, not parked, shows `attempts > 0` and `manual_review_at IS NULL`.

**Understand it.** Look up `block_transaction_id` in transaction-service (`GetTransaction`, or the `transactions` table of its database) and read its `status` and `type` (`PIX_MED_BLOCK`):

The capture and the release are idempotent in transaction-service (capturing a `COMPLETED` hold or releasing a `FAILED` one is success), so a row is parked only when the transaction is in the opposite or an unfinished state:

| Decision | Transaction `status` | Meaning | What to do |
|---|---|---|---|
| `ACCEPTING` (capture) | `COMPENSATING` | A release is still running (for instance the reservation timeout) | Wait a few minutes; it ends `FAILED`. Then treat it as the next row |
| `ACCEPTING` | `FAILED` | The hold is gone and the money is back with the receiver; there is nothing to return | Escalate to the CTO: the analyst's decision cannot be carried out and an engineer must close the contestation. Do not unpark: it would park again |
| `ACCEPTING` / `REJECTING` / `EXPIRING` | `PENDING` | The block never finished | Let the transaction recovery worker finish it, then unpark |
| `REJECTING` / `EXPIRING` (release) | `COMPLETED` | The hold was captured although the decision releases it: money left the receiver | Serious. Stop, escalate to the CTO and Security. Do not unpark |

**Resolve.** Only when the transaction is back in a state the step accepts (`RESERVED`, or already in the wanted end state), hand the row back to the worker; it is retried from scratch:

```sql
UPDATE pix_contestations
   SET manual_review_at = NULL, manual_review_reason = '', attempts = 0, last_attempt_at = NULL
 WHERE id = '<contestation id>' AND manual_review_at IS NOT NULL;
```

Never edit `status`, `decision` or the amounts by hand: the CHECK constraints protect the four-eyes and the return-equals-block rules, and the ledger is the source of truth for the money. There is no admin screen for this yet; it is the only place where parked rows are visible besides the log and the metric.

### Runbook: contestation backlog

Two gauges from pix-service (scraped as `pix-service:9104`, refreshed every 30 s, `BACKLOG_GAUGES_INTERVAL`) feed two alerts in `infrastructure/monitoring/prometheus/alerts.yml`; both are tested by `make check-alerts`.

| Alert | Fires when | Severity | What it means |
|---|---|---|---|
| `ContestationManualReview` | `pix_contestations_manual_review > 0` for 15 min | ticket | A decision could not move the money (`INVALID_STATE`) and was parked. Follow "parked contestations" above |
| `ContestationBlockedNearDeadline` | `pix_contestations_blocked_near_deadline > 0` for 15 min | page | `BLOCKED` contestations with no decision whose 7-day analysis deadline is less than 24 h away. At the deadline the block is released and the money goes back to the receiver, so the payer loses the chance |

For the second one, list the queue and get an analyst to decide (four-eyes above the threshold still applies; nothing here skips it):

```sql
SELECT id, amount, blocked_amount, analysis_deadline_at, analysis_deadline_at - now() AS time_left
  FROM pix_contestations
 WHERE status = 'BLOCKED' AND decision = '' AND analysis_deadline_at <= now() + interval '24 hours'
 ORDER BY analysis_deadline_at;
```

If the alert fires with a short list nobody is working, the analysts' queue (back office) is the problem, not pix-service. If it fires and the queue shows nothing, check that pix-service is up: the gauges stop updating when it is down (an absent series does not fire; the usual service-down alerts cover it).

### Concurrent decisions

All decisions and settlements of one contestation run one at a time (a database advisory lock, plus a queue inside each instance, waiting up to 30 s). The first decision wins. The same decision again is `200` with the contestation as it is; a different one is refused with `CONTESTATION_DECIDED` (HTTP 422 at the gateway, unchanged). `RETRY_LATER` only reaches a caller when the ledger really failed; the decision stays recorded and repeating the request (same Idempotency-Key) finishes it. If the wait runs out, the caller gets `IN_PROGRESS`; the recovery worker never queues behind a decision in flight. Each decision in flight keeps one database connection for its lock, so at most half of the pool (`DB_MAX_CONNS`, default 10) may be holders; the others wait for a slot inside the same 30 s, so a burst of decisions on different contestations cannot exhaust the pool.

### Old contestations without a customer

Migration 0008 fills `payer_customer_id` of contestations that predate it, in one statement, from other contestations of the same payer account (and adds partial indexes for the backlog gauges and the backfill). Pix-service cannot join account-service tables (one database per service, ADR-0003), so rows whose account is unknown to the table are filled at startup from account-service (`BackfillContestationCustomers`, paginated by account, log `contestation customer backfill`). Until then the monthly count falls back to the account for rows without a customer. Check: `SELECT count(*) FROM pix_contestations WHERE payer_customer_id IS NULL;` is 0.

## Simulators

The Central Bank systems are behind ports (`Directory`, `SPI`) with in-memory simulators:

| Key | Behaviour |
|---|---|
| `maria@outrobanco.com.br`, `+5511987654321` | Accounts at "Banco Exemplo" (ISPB 12345678); payments settle |
| `recusa@outrobanco.com.br` | The receiving bank rejects every payment (`RECEIVER_BANK_REJECTED`) |

`SimulateIncoming` plays the SPI delivering a Pix from another bank to one of our keys.

## gRPC API

Defined in [`contracts/proto/bank/pix/v1/pix.proto`](../../contracts/proto/bank/pix/v1/pix.proto).

| Method | Description |
|---|---|
| `RegisterKey` / `DeleteKey` / `ListKeys` | Key management |
| `LookupKey` | Resolve a key |
| `CreateTransfer` | Send a Pix (idempotent on `idempotency_key`) |
| `GetTransfer` | Transfer status |
| `ListTransfers` | Sent and/or received Pix of an account, cursor-paginated |
| `SimulateIncoming` | Simulated SPI delivery |
| `CreateQrCode` / `DecodeQrCode` / `PayQrCode` | BR Code charges |
| `RefundTransfer` | Refund a received Pix |
| `GetDynamicQrPayload` / `GetQrJwks` | Signed payload and verification keys of dynamic codes |
| `CreateSchedule` / `ListSchedules` / `CancelSchedule` / `RunDueSchedules` | Scheduled and recurring Pix |
| `RequestMandate` / `DecideMandate` / `RevokeMandate` / `ListMandates` / `ChargeMandate` | Pix Automático |
| `OpenContestation` / `GetContestation` / `ListContestations` | Contest a sent Pix, follow it, list as payer or receiver |
| `ListContestationQueue` / `DecideContestation` | Back-office queue and decision (callers: api-gateway, backoffice-service) |

## Events

| Publishes (`bank.pix.events`) | Consumes |
|---|---|
| `pix.key.registered`, `pix.key.deleted` | `account.closed` (remove keys) |
| `pix.transfer.completed`, `pix.transfer.failed`, `pix.transfer.received` | |
| `pix.contestation.opened`, `pix.contestation.blocked`, `pix.contestation.decided` | |

## Dependencies

- `account-service` (gRPC): holder name, document and status
- `transaction-service` (gRPC): transfers, reservations, credits

## Data

`pix_keys`, `pix_transfers` (with `qr_txid`, `refund_of`, `refunded_amount`), `qr_codes`, `pix_schedules`, `pix_schedule_runs`, `pix_mandates`, `pix_contestations`, `data_keys`, `outbox`, `inbox`. Every transfer stores its `end_to_end_id` (E2E ID), the unique identifier of a Pix payment.
