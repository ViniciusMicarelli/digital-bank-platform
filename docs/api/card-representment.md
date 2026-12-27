# DB-49: card representment and arbitration

> The decision is recorded in [ADR-0019](../decisions/0019-card-representment-arbitration.md) and the product summary is Phase 47 of the roadmap. Customer notifications and screens were added there; the sections below keep the original design record.

Status: **Implemented (CTO Policy 2 — Bank Absorbs Loss)**.
Only synthetic data and simulated network events are in scope. No UI, merge,
production deployment or real money movement is authorized.

## Adopted financial policy (CTO decision)

**Policy 2 (Bank Absorbs Loss)** was selected as the safest, backwards-compatible
policy with the existing `OPEN -> WON` behavior:

- `DecideDispute(won=true)` (`OPEN -> WON`) continues to credit the customer
  immediately (`card-clearing -> customer account` for debit, `card-clearing ->
  credit-receivables` for credit) and transitions `case_stage` to
  `CHARGEBACK_DECIDED`.
- `SubmitRepresentment` requires the initial `DISPUTE` refund to be settled
  (`status != 'PENDING'`, refusing with `REFUND_PENDING` otherwise) so an
  in-flight refund can never race final arbitration.
- On `DecideArbitration(won=true)` (`FINAL` / `WON`), the customer keeps the
  initial refund and no second refund is issued.
- On `DecideArbitration(won=false)` (`FINAL` / `LOST`), the customer's initial
  refund remains final and untouched. If the initial refund `COMPLETED`,
  `card-service` persists a durable `dispute_settlements` intent (`PENDING`)
  and posts a balanced ledger entry via `LedgerService.PostEntry` with
  idempotency key `card-dispute-loss:<settlement-id>`:
  - Debit `card-dispute-loss` (`00000000-0000-0000-0000-000000000009`): `-amount`
  - Credit `card-clearing` (`00000000-0000-0000-0000-000000000003`): `+amount`
  If the ledger is temporarily unavailable, `RecoverOnce` retries the exact
  same settlement key until acknowledged. If the initial refund `FAILED`, no
  bank-loss posting is needed and the unrefunded dispute reservation is released.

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

A status value alone cannot identify whether `WON` is challengeable or final.
The proposed additive model uses a separate `case_stage`:
`CHARGEBACK_DECIDED -> REPRESENTMENT -> ARBITRATION -> FINAL`, with
`arbitrated_at` and the final outcome recorded durably. `SubmitRepresentment`
requires an accepted initial chargeback AND `case_stage = CHARGEBACK_DECIDED`;
`FINAL` never transitions, including after final `WON`. Existing rows have no
post-chargeback stage until migration/eligibility rules are approved. All
updates use the locked stage and an expected version; status alone is never
sufficient. These fields are proposed, not yet protobuf/HTTP fields.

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

### Reservation accounting for each financial policy

Separate the active-case uniqueness invariant from amount reservation.
One active case per authorization must include the post-chargeback stages,
regardless of whether the amount is already reserved by a refund. The current
`OpenDispute` lookup must not simply return a full active-case amount as the
`disputed` argument to `Refundable`.

For each active case, the amount still requiring a dispute reservation is its
amount minus the part already counted in `authorization.refunded_amount` by
that case's `PENDING` or `COMPLETED` refund, floored at zero. Merchant refunds
remain in `refunded_amount` as today. Under the authorization lock, compute
`available = max(cleared - refunded_amount - unrefunded_active_case_amount, 0)`.
Never subtract a case amount both as refunded and as disputed.

- Policies 1 and 2: the initial refund normally accounts for the amount; reserve
  zero additional money for a pending/completed refund. If the original refund
  is `FAILED` and the case remains active, reserve its amount as disputed;
  merchant refunds cannot consume it. A failed refund is not proof that the
  customer received money. Final settlement for that case needs a CTO rule.
- Policy 3: before any refund exists, reserve the active case amount until
  terminal decision. At final `WON`, move the reservation into a durable refund
  atomically; final `LOST` releases the dispute reservation.
- If policy 1 recalls a completed refund, decrement `refunded_amount` only at
  the policy-approved acknowledged compensation step, coordinated with the
  durable case/settlement state. Never release money while an original refund
  can still settle. Policies 1 and 2 need explicit final handling of an initial
  failed/pending refund before this becomes an implementable rule.

Partial merchant refunds and concurrent case opening must test this formula
and the independent active-case uniqueness check for every approved policy.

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

These additions are strictly backoffice-only: no customer evidence upload,
listing or download is proposed. Existing customer dispute reads must not gain
attachment bytes, filenames or staff-only evidence metadata. Adding customer
access later requires a separately reviewed ownership contract.

For compatibility, keep existing `DisputeStatus` numeric values and the
existing status field/filter semantics; expose post-chargeback progress with
new stage/outcome fields and a separate stage filter rather than making `WON`
nonterminal in the existing enum. Existing `?status=WON` continues to mean an
accepted initial customer claim, not proof of final arbitration. New clients
must inspect the new stage/outcome. Existing `GET /v1/backoffice/disputes` and
`GET /v1/accounts/{id}/disputes` keep their response envelope and status filter;
no new `/v1/disputes` route is assumed. Exact additive fields and filtering
semantics must be frozen after the financial decision.

All new writes require an `Idempotency-Key` and a bounded reason. The analyst
identity comes from the authenticated session, not an HTTP request field.
Representment accepts evidence; arbitration decision accepts `won` and `reason`.
Exact request/response schemas and protobuf additions follow policy approval.
The frontend must not assume these proposed routes are available.

Persist request identity (caller, operation, key) and a canonical fingerprint
covering the dispute ID and body. Do not include the target in the unique key.
Same key and body returns the stored operation result;
changed body or target conflicts with `409 IDEMPOTENCY_CONFLICT` (gRPC
`AlreadyExists`). Compare fingerprints before rejecting a replay for its now
advanced state. Persist the result snapshot so concurrent later transitions do
not change the response to a completed request. No process-local idempotency map.

Match the gateway key format: 8-100 ASCII letters/digits or `- _ : .`; missing
or malformed keys return `400 IDEMPOTENCY_KEY_REQUIRED`. For an evidence-bearing
request, fingerprint normalized command metadata plus an ordered manifest of
verified MIME, byte length and server-computed SHA-256 per attachment. Preserve
attachment order as semantic input and ignore transport multipart boundaries;
identical bytes encoded with another boundary must replay. If a display name
is retained, define its normalization and include it in the manifest. Never
trust a checksum supplied by a client instead of hashing the received bytes.

Authentication/authorization, malformed input, size/MIME rejection, failed
preconditions and audit-unavailable errors do not consume a key or commit a
transition. Once intent/operation commits, downstream timeout or unavailability
keeps that durable operation pending; retries resume it using the identical
financial key/body. A committed operation must never be discarded to allow a
new financial attempt. Persist its eventual terminal success or approved
business refusal for replay. A transient error must not become a permanent
cached refusal. Concurrent validation and insertion occur under the lock.

Existing `DecideDispute` remains without a new mandatory `Idempotency-Key` for
compatibility. Its duplicate call may still return `DISPUTE_NOT_OPEN`; these
new replay guarantees apply to the added DB-49 commands only. Document that
boundary explicitly in the final API. Requiring keys on the legacy command
would need separate compatibility approval.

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

Proposed concrete limits: 1 MiB decoded bytes per file, at most 5 files per
request and per dispute, 5 MiB cumulative decoded bytes per dispute, and a
bounded 8 MiB HTTP request including base64/multipart overhead. Count all stored
files, including those from earlier commands; enforce aggregate limits under
the dispute lock. Reject oversized HTTP bodies before decoding. Enforce decoded
sizes/counts at gRPC/application boundaries as well, with transport receive
limits consistent with the chosen encoding. Validation failures roll back all
files and the command. No silent truncation.

Proposed allowlist: `application/pdf`, `image/png`, `image/jpeg`, checked against
received content, not only the header or extension. Reject active HTML/SVG and
executables. Do not render/execute embedded content server-side; use authenticated
download only, with `X-Content-Type-Options: nosniff`, attachment disposition,
`Cache-Control: no-store` and `Content-Security-Policy: default-src 'none'; sandbox`.
Use a server-generated safe download name. Store checksums and server-generated
IDs. Listing defaults to 20 items, caps at 50, uses an opaque cursor scoped to
the dispute and deterministic creation-time/ID ordering, and returns
`{evidence: [...], next_cursor: ...}` without bytes. Never expose storage keys.
Exclude file bytes, filenames, free text and personal data from logs and audit
metadata. Audit IDs, action, actor and outcome; retain evidence under the same
access boundary as its dispute. Auditing also covers evidence listing and
`GetDisputeEvidence` before returning metadata/bytes; audit failure denies the
read. Synthetic fixtures only.

Prefer PostgreSQL-owned evidence in this scoped implementation, with database
and backup encryption/access controls. No external object store is selected.
Any external storage proposal needs explicit ownership-bound encryption,
retention/deletion rules aligned with the case, cleanup of abandoned uploads
and a coordinated reference lifecycle, reviewed before use. No permanent
public links or orphaned bytes. Retention periods still require project policy.

### Internal authorization and segregation of duties

The baseline gRPC bootstrap uses the shared mTLS caller allowlist. A permitted
service identity alone is not evidence of an end-user staff role or MFA. Added
RPC handlers must restrict callers to the gateway identity, require a verified
staff/MFA actor and fail-closed audit evidence bound to the specific action,
dispute and authenticated actor before any mutation or download. Never accept
an arbitrary request `analyst_id` as proof. Reuse established trusted-context
mechanisms where available; if there is no verifiable actor/audit propagation,
review a concrete design with CTO/Security before implementing it. This draft
does not claim the baseline already has that end-user propagation.

Proposed SoD rule, pending CTO confirmation: the final arbitration analyst must
be different from the initial decision analyst, the representment
submitter and the analyst who started arbitration. Starting arbitration is not final approval; the final command checks
persisted actors under the dispute lock. Enforce this in the application/gRPC
path, not only in the UI. Record the analyst who performed each step; do not
invent an external merchant or network identity for a simulated staff command.
No exception/override path is proposed. This policy must be explicit before
freezing the final contract.

## Required implementation evidence

- All allowed and refused transitions, terminal re-entry and stale commands.
- Same key/body replay; changed body/target conflicts; concurrent identical and
  opposing decisions with separate application instances on real PostgreSQL.
- Fault injection after intent commit, after downstream success before local
  acknowledgement, and recovery after restart. Assert one durable financial
  movement and immutable key/body on all retries.
- Both debit and credit, partial refunds, overlapping merchant refunds and new
  disputes, original refund pending/failed/completed, and policy-specific edge
  cases selected above. Final `WON` never produces a second refund. At least one
  integration path must use actual transaction/credit/ledger adapters, not fake
  financial ports, for the selected final-`LOST` policy, including insufficient
  funds, blocked/closed account, paid/financed invoice and freed-limit handling.
- Cross-account and cross-dispute evidence access, MIME/size/count limits,
  customer/non-MFA staff rejection, internal unauthorized service/forged actor,
  SoD failures, audit-unavailable reads and writes, evidence pagination and
  malformed/foreign cursors. Assert no metadata/bytes or mutations on refusal.
- `go vet` and `go test -race` for every affected module, using a disposable real
  PostgreSQL and `PGTEST_REQUIRED=1`; protobuf generation/compatibility and
  gateway checks when those files change. Remote CI only reported with logs.

This proposal does not satisfy DB-49 implementation acceptance. Financial
policy, internal actor/audit propagation and SoD approval, executable API,
persistence, settlement, tests and implementation reviews remain pending.
Preliminary CR/Security/QA feedback has been incorporated into this proposal;
no implementation approval is inferred.

## Baseline checks, 2026-12-24

On the inspected base plus initial documentation head `03adf7c`:
`go vet ./...` and `go test -race ./...` passed in `services/card-service`.
Integration tests required PostgreSQL (`PGTEST_REQUIRED=1`) and used a dedicated
local PostgreSQL 17 container with isolated per-test databases. These tests
exercise the existing flow, not DB-49. The application suite uses fake
transaction/credit ports; no full cross-service ledger settlement, new DB-49
scenario, full repository gate or remote CI is claimed.
