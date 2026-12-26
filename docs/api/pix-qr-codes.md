# DB-55: simulated dynamic Pix QR codes

The existing Pix QR API is the frontend contract for DB-55. This change hardens
payment replay and crash recovery; it adds no routes or protobuf fields.
DICT and SPI remain simulators. This is not a connection to the Central Bank.

All `/v1` routes require `Authorization: Bearer <access token>`. Account routes
also verify that the authenticated customer owns `{id}`. The account in the URL,
not a payer supplied in the JSON body, determines who pays.

## Generate a single-payment dynamic charge

`POST /v1/accounts/{id}/pix/qr-codes`

Example body (amounts are decimal strings in BRL):

```json
{
  "key": "bruno@example.com",
  "amount": "12.50",
  "description": "Pedido DB55",
  "one_time": true,
  "dynamic": true,
  "expires_in_seconds": 3600
}
```

`201` returns `{ "txid": "<generated>", "payload": "<Pix copia e cola>",
"expires_at": "<RFC3339 UTC timestamp>" }`. Render `payload` as a QR image or
copy it unchanged. The backend generates a 25-character alphanumeric txid.
The key must belong to the receiving account. Amount must be positive BRL.

For this single-payment flow, send both flags as `true`, a fixed positive amount
and a positive expiry. Existing reusable/open-amount/static modes stay supported:
`one_time: false` permits repeated payments; omitting amount lets the payer choose;
`expires_in_seconds: 0` means no expiry. The maximum expiry is 365 days.
Invalid expiry (including a value that would overflow a duration) returns `400`.

Dynamic signing requires the existing KMS configuration or `PIX_QR_SEED`.
`PIX_QR_LOCATION` must identify the gateway's reachable `/pix/qr/v2` location,
without a scheme. Fetches use HTTPS by default (`PIX_QR_SCHEME=http` is for local
simulation). No credentials or seeds belong in a frontend application.
`422 DYNAMIC_QR_DISABLED` means the signing configuration is absent.

## Preview before confirmation

`POST /v1/pix/qr-codes/decode` with `{ "payload": "<copied payload>" }`.

`200` response shape:

```json
{
  "key": "bruno@example.com",
  "receiver": {
    "name": "Bruno Lima",
    "document": "***.444.777-**",
    "bank": "Digital Bank",
    "ispb": "00000000"
  },
  "amount": { "amount": "12.50", "currency": "BRL" },
  "txid": "<generated>",
  "description": "Pedido DB55",
  "one_time": true,
  "issued_here": true
}
```

Values above are illustrative; display the actual response. `amount` is absent
for open-amount codes. Preview does not reserve money or the charge. It validates
the BR Code, verifies the signed dynamic payload, resolves the receiver and
checks the local charge's amount/key/status. A charge may become unavailable
between preview and payment; payment checks availability again under a lease.

## Confirm payment

`POST /v1/accounts/{id}/pix/qr-payments`

Header: `Idempotency-Key: <unique operation key>` (8–100 letters, digits or
`- _ : .`). The gateway scopes the key to the authenticated customer. Use a fresh
key for each intended payment and preserve it for retries of that payment.

Body for a fixed-amount charge: `{ "payload": "<copied payload>" }`.
Optional `description` overrides the charge's text. For an open-amount charge,
include `"amount": "12.50"`; an explicit amount on a fixed charge must match.

- `201`: completed transfer, including `id`, `end_to_end_id`, `status: COMPLETED`,
  `key`, `counterparty`, `amount`, `description`, `created_at`, and `qr_txid` for a
  charge issued here. Money uses `{ "amount": "12.50", "currency": "BRL" }`.
- `202`: nonterminal transfer; poll `GET /v1/accounts/{id}/pix/transfers` and retry
  the original payment with the same key if necessary.
- `409 IN_PROGRESS`: a concurrent request owns the transfer lease. Retry the
  same request/key after a delay.
- `409 IDEMPOTENCY_CONFLICT`: key reused with another account, payload, amount
  or description, or used for another operation. Do not automatically change
  the key and resubmit a payment whose outcome is uncertain.
- `422 QR_CODE_UNAVAILABLE`: expired or already claimed/paid charge. This can
  happen at preview, initial payment validation, or the final claim before debit.
- `422 INSUFFICIENT_FUNDS`: payment rejected; no debit. The charge claim is
  released atomically with the failed transfer. A retry of this request/key
  returns the original refusal. After funding, make a new deliberate attempt
  with a new key while the charge is still available.
- `400 INVALID_ARGUMENT` / `INVALID_AMOUNT`: malformed code or invalid amount;
  `400 IDEMPOTENCY_KEY_REQUIRED`: missing/invalid key at the gateway.

Errors use `{ "error": { "code": "...", "message": "...",
"correlation_id": "..." } }`.

A retry preserves the original payer, copied payload, optional amount and
optional description, including omission of optional values. Leading/trailing
whitespace on the copied payload is ignored. Adding an explicit amount or
description on a retry counts as changing the request, even if it happens to
match the resolved charge. Exact retries return the original transfer without
fetching the dynamic endpoint, including after payment, expiry or endpoint
outage. A new key never permits a second payment of a one-time charge.

## Persistence, recovery and audit

Migration `0009_qr_payment_request.up.sql` adds an internal request digest to
`pix_transfers`; it is not exposed in responses. Existing transfer fingerprints
for non-QR sends and refunds remain unchanged. Old rows have an empty digest:
**replaying a QR payment created before this migration returns
`409 IDEMPOTENCY_CONFLICT`**, because its original raw request was never stored.
Its history remains readable and the recovery worker can still resume it. Do
not automatically resubmit an old uncertain payment with a fresh key. This
conservative compatibility limit needs release/reviewer attention.

Every new local payment claims the charge under its transfer lease before any
debit, including worker recovery after insertion-before-claim crashes. A claim
already owned by the same transfer can resume after expiry: it may have debited
before a crash, and downstream transaction keys prevent duplicate money movement.
An expired charge with no prior claim is refused. Failure releases only that
transfer's own claim. PostgreSQL serializes competing charge claims.

Existing `pix.transfer.completed`, `pix.transfer.failed` and incoming events are
written through the transactional outbox with transfer state. Outgoing events
include `qr_txid`, transfer/E2E ids, amount, status and failure reason. No new
audit service, ledger or idempotency subsystem is introduced.

## Verification boundary

Automated tests use migrated PostgreSQL databases, a local HTTP server for the
signed dynamic payload/JWKS, and fake account/transaction ports with balances.
They cover replay identity, 24 concurrent requests, insufficient funds, expiry,
claim ownership and recovery, and a single completed outbox event. These tests
do not replace QA of the complete deployed service stack or frontend rendering.
