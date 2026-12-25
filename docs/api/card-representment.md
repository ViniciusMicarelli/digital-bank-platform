# DB-49: card representment and arbitration (contract proposal)

Status: **DRAFT, pending CTO financial policy decision**. No endpoint, protobuf
addition, database migration or runtime behaviour described below is implemented
by this document. This is an early review artifact, not a released API contract.
Only synthetic data and simulated network events are in scope. No UI, merge,
production deployment or real money movement is authorized.

## Verified baseline

Inspected base: `ea3ed01a829bf12acb8db623c9374f006d0793ca`.

- `internal/domain/dispute.go` defines `OPEN`, `WON`, `LOST`.
  `WON` means the **customer** wins, not the merchant.
- `DecideDispute` in `services/card-service/internal/application/disputes.go`
  locks the authorization before the dispute. `OPEN -> WON` saves the decision,
  inserts a `DISPUTE` refund, updates the authorization's refunded amount and
  writes an outbox event in the same PostgreSQL transaction.
- Money moves after commit. The refund UUID is durable and its downstream key
  is `card-refund:<refund UUID>`. The recovery worker reuses that key for pending
  refunds; a new UUID must never be generated on a settlement retry.
- Debit refunds use transaction-service `CreditIncoming`, type `CARD_REFUND`,
  from card clearing to the customer account. Credit refunds use credit-service
  `RefundCredit`: clearing to credit receivables, a negative invoice item and
  release of the credit limit. Neither card refund port exposes a refund recall.
- `authorization.refunded_amount` includes both pending and completed refunds;
  failed refunds release that reserved amount. It also affects refundable money
  and monthly card usage. Changing only a dispute status cannot reverse money.
- The current migration only reserves purchases with `status = 'OPEN'` against
  competing disputes. New active stages must participate in the reservation
  invariant and unique index, without double counting an existing refund.
- Staff decisions currently require the gateway staff/MFA middleware and a
  successful backoffice audit write before mutation. Keep that fail-closed path.

Paths above are relative to `services/card-service` unless explicitly qualified.

## Financial decision required

The proposed lifecycle is a merchant challenge after an accepted chargeback:
`WON -> REPRESENTMENT -> ARBITRATION -> WON | LOST`. A final result is always
from the customer's perspective. A final `WON` must not credit the same amount
again. A final `LOST` occurs after a refund may already have completed.

The CTO must select one explicit policy before the lifecycle and settlement
contract are frozen:

1. Recall the initial refund on final `LOST`. Specify debit insufficiency and
   blocked/closed-account handling, and how to restore a charge on credit when
   invoices may already be paid, closed, financed or carrying a credit balance.
   The immutable ledger needs a compensating entry, never an edited posting.
2. The bank absorbs the network loss and the customer's refund remains final.
   Specify the bank loss account, amount and posting direction, and whether any
   additional internal settlement is required beyond the existing refund.
3. Defer the initial refund until final arbitration. This changes the existing
   `DecideDispute(won=true)` promise and therefore needs explicit compatibility
   approval and a migration policy for already settled disputes.

Also decide whether representment is allowed while the initial refund remains
`PENDING` or `FAILED`. An in-flight refund must never race a recall and pay the
customer after a final adverse decision. No implicit choice is made here.

## Proposed additive API surface, subject to the decision

Keep existing RPCs, field numbers and HTTP routes. Do not repurpose the existing
`DecideDispute` call to decide arbitration. The proposed staff-only additions are:

| Proposed HTTP route | Proposed RPC | Purpose |
|---|---|---|
| `POST /v1/backoffice/disputes/{id}/representment` | `SubmitRepresentment` | Record simulated merchant challenge and attached evidence |
| `POST /v1/backoffice/disputes/{id}/arbitration` | `StartArbitration` | Escalate the challenge |
| `POST /v1/backoffice/disputes/{id}/arbitration/decide` | `DecideArbitration` | Record the simulated network outcome |
| `GET /v1/backoffice/disputes/{id}/evidence` | `ListDisputeEvidence` | List metadata, without file bytes |
| `GET /v1/backoffice/disputes/{id}/evidence/{evidenceID}` | `GetDisputeEvidence` | Authenticated attachment download |

All new writes require an `Idempotency-Key` and a bounded reason. The analyst
identity comes from the authenticated session, not an HTTP request field.
Representment accepts evidence; arbitration decision accepts `won` and `reason`.
Exact request/response schemas, limits and protobuf additions follow policy
approval. The frontend must not assume these proposed routes are available.

Persist request identity (caller, operation, key) and a canonical fingerprint
covering the dispute ID and body. Do not include the target in the unique key. Same key and body returns the stored operation result;
changed body or target conflicts with `409 IDEMPOTENCY_CONFLICT` (gRPC
`AlreadyExists`). Compare fingerprints before rejecting a replay for its now
advanced state. Persist the result snapshot so concurrent later transitions do
not change the response to a completed request. No process-local idempotency map.

Transition records, operation result, evidence, financial intent and outbox
must commit atomically under the existing authorization-before-dispute lock
order. A durable settlement intent must precede the downstream call and keep a
stable key and body across timeout, lost reply, restart and recovery. Reuse
existing refund recovery for that original credit, not a second refund for the
final `WON`. Any new compensating flow requires approved policy and its own
persisted recovery state.

## Attachment security requirements

A reusable card attachment facility was not found in the inspected baseline.
Do not accept public URLs, local paths, external fetches or client-selected
storage keys. Persist bytes or an authenticated storage reference owned by the
same dispute; authorization must check both dispute and evidence IDs on every
read. Unknown or foreign attachments return the same `404`.

Before implementation, select explicit small per-file, per-request and
per-dispute byte/count limits; enforce them before decoding oversized bodies.
Use a narrow MIME allowlist with content inspection, safe download headers,
`nosniff`, attachment disposition and `Cache-Control: no-store`; reject active
HTML/SVG and executable content. Store checksums and server-generated IDs.
Exclude file bytes, filenames, free text and personal data from logs and audit
metadata. Audit IDs, action, actor and outcome; retain evidence under the same
access boundary as its dispute. Synthetic fixtures only.

## Required implementation evidence

- All allowed and refused transitions, terminal re-entry and stale commands.
- Same key/body replay; changed body/target conflicts; concurrent identical and
  opposing decisions with separate application instances on real PostgreSQL.
- Fault injection after intent commit, after downstream success before local
  acknowledgement, and recovery after restart. Assert one durable financial
  movement and immutable key/body on all retries.
- Both debit and credit, partial refunds, overlapping merchant refunds and new
  disputes, original refund pending/failed/completed, and policy-specific edge
  cases selected above. Final `WON` never produces a second refund.
- Cross-account and cross-dispute evidence access, MIME/size/count limits,
  customer/non-MFA staff rejection and fail-closed audit errors.
- `go vet` and `go test -race` for every affected module, using a disposable real
  PostgreSQL and `PGTEST_REQUIRED=1`; protobuf generation/compatibility and
  gateway checks when those files change. Remote CI only reported with logs.

This proposal does not satisfy DB-49 implementation acceptance. Financial
policy, executable API, persistence, settlement, tests and independent reviews
remain pending.

## Baseline checks, 2026-12-24

On the inspected base plus this documentation-only proposal:
`go vet ./...` and `go test -race ./...` passed in `services/card-service`.
Integration tests required PostgreSQL (`PGTEST_REQUIRED=1`) and used a dedicated
local PostgreSQL 17 container with isolated per-test databases. These tests
exercise the existing flow, not DB-49. The application suite uses fake
transaction/credit ports; no full cross-service ledger settlement, new DB-49
scenario, full repository gate or remote CI is claimed.
