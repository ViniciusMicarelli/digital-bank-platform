# user-service

## Responsibility

Onboarding: the customer's profile and **KYC** (know your customer). An account can only be opened for a customer this service has verified, and it carries the verified name and CPF.

## Capabilities

| Capability | Status |
|---|---|
| Profile: full name, CPF (check digits), birth date, phone (+55), address (CEP, UF); normalized and validated | ✅ |
| Document, phone and address encrypted at rest with independent customer DEKs, wrapped by the KMS-backed service key; stable CPF blind index | ✅ |
| Atomic per-customer DEK rotation and resumable legacy backfill (DB-52) | ✅ |
| One person, one customer: a CPF can be in verification or verified for a single customer (partial unique index on the blind index) | ✅ |
| KYC: under 18 rejected locally; then the identity bureau answers approve, reject (with a reason) or manual review | ✅ |
| Name, CPF and birth date lock once verification starts; contact data stays editable; a rejected profile can be corrected and submitted again | ✅ |
| Bureau down: the verification stays `PENDING` and a worker asks again | ✅ |
| Manual review queue (`ListKycReviews`, oldest first) decided by an analyst in the back office (`ReviewKyc` records `reviewed_by`); the sandbox still lets the customer play the analyst | ✅ |
| account-service asks `GetIdentity` before opening an account (`KYC_REQUIRED`, `DOCUMENT_MISMATCH`) | ✅ |
| Simulated data-sharing consents (not Open Finance Brasil): fictitious apps, scoped (`BALANCE`, `STATEMENT`, `CARDS_MASKED`), up to 90 days, token shown once and stored as a hash, revoke effective at once, per-consent hash-chained audit of every read, lazy and periodic expiry, hourly access summary | ✅ |
| Document photos and liveness (selfie), address proof, periodic re-verification | planned |

## KYC States

```mermaid
stateDiagram-v2
    [*] --> NOT_STARTED: profile saved
    NOT_STARTED --> REJECTED: under 18
    NOT_STARTED --> PENDING: submitted
    PENDING --> APPROVED: bureau approves
    PENDING --> REJECTED: bureau rejects (e.g. CPF_IRREGULAR)
    PENDING --> MANUAL_REVIEW: bureau flags (e.g. PEP)
    MANUAL_REVIEW --> APPROVED: analyst
    MANUAL_REVIEW --> REJECTED: analyst
    REJECTED --> NOT_STARTED: profile corrected
```

## Simulated Bureau

| CPF starts with | Answer |
|---|---|
| `111` | Rejected, `CPF_IRREGULAR` |
| `222` | Manual review, `PEP` (politically exposed person) |
| anything else | Approved |

## gRPC API

Defined in [`contracts/proto/bank/user/v1/user.proto`](../../contracts/proto/bank/user/v1/user.proto). Callers: api-gateway, account-service.

| Method | Description |
|---|---|
| `GetProfile` / `UpsertProfile` | Profile (CPF masked in answers) |
| `SubmitKyc` / `ReviewKyc` | Verification |
| `GetIdentity` | Verified identity with the full CPF (account-service) |
| `ListConsentApps` / `CreateConsent` / `ListConsents` / `GetConsent` / `ListConsentEvents` / `RevokeConsent` | Consents of the customer (idempotent create, per-customer limit of 20 active) |
| `AuthorizeConsent` | Decides one read by the app: row lock, lazy expiry, and the access event in the same transaction, so it is serialized with a revoke |

## Events

| Publishes (`bank.user.events`) | Consumes |
|---|---|
| `user.kyc.approved`, `user.kyc.rejected`, `user.kyc.review`, `user.consent.granted`, `.revoked`, `.expired`, `.access_summary` (all notified to the customer) | — |

## Data

`profiles`, `customer_data_keys`, `data_keys`, `outbox`, `consent_apps`, `consents`, `consent_events`, `consent_requests`.

Switches: `CONSENT_EXPIRY_INTERVAL` (default `1m`, how often due consents are expired) and `CONSENT_SUMMARY_INTERVAL` (default `1h`, the access summary). `consent_requests` (idempotency keys) is pruned after 30 days. Decision: granting has **no step-up** in this version (the simulation moves no money and exposes only masked reads); adding it is optional hardening.


## Customer data encryption (DB-52)

`packages/go-platform/secretbox.Envelope` reuses the existing AES-256-GCM Box.
Each customer gets a random 32-byte DEK. Only its wrapped ciphertext and numeric
version are persisted in `customer_data_keys`. The wrapping key is a separated
subkey of the existing `user-service/documents` service key, which is unwrapped
by kms-service at startup (or `USER_KEK` for local development). This keeps the
existing KMS identity, master-key rewrapping and consent key derivation intact.

The three logical fields are encrypted separately: `cpf_enc` (document),
`phone_enc`, and `address_enc` (the complete structured address). Authenticated
context binds the key to customer/version, and each ciphertext to
customer/version/field. DB-58 adds a fourth field, `identity_enc`, containing
name and birth date. Its expand phase still retains their plaintext copies for
rolling compatibility (see below). KYC metadata remains outside this slice.
The keyed CPF duplicate index is independent of the customer DEK, so rotating a
customer does not weaken duplicate-document checks or alter consent tokens.

Reads join profile and wrapped key in one PostgreSQL snapshot. Save, migration
and rotation serialize on a per-customer transaction lock across service
replicas. Rotation creates a fresh DEK, reencrypts all four logical fields and replaces
the wrapped key/version in one transaction. It does not change KYC, business
`updated_at`, the CPF index or outbox events. Failed decryption returns no partial
profile. Database error details are not propagated to retry logs; key holder
objects redact ordinary formatting/structured logging and have no JSON fields.
Temporary raw key buffers are cleared, but Go-managed cipher state and profile
strings remain in process memory until reclaimed; this does not promise secure
memory erasure or protection from a compromised process.

### Upgrade and operation

Migrations `0006`/`0007` add the wrapped-key table, ciphertext fields, plaintext
write guard and a concurrent partial backfill index. At startup, before gRPC or
workers, `BackfillCustomerEncryption` converts legacy CPF ciphertext, encrypts
phone/address and empties their old columns. It processes 100 IDs per batch and
commits each customer separately. Retries and concurrent new replicas are safe;
an unreadable legacy row fails startup and preserves that row for recovery.
Old columns remain empty for compatibility with database tooling. Historical
WAL, backups and physical dead tuples require the existing retention and backup
controls; clearing live columns is not a guarantee of physical erasure.

Coordinate deployment: stop/drain **old user-service binaries before backfill**.
They cannot read the new CPF format; the database rejects restoring legacy
plaintext alongside migrated ciphertext. Do not roll an old binary back onto the
converted database. No production migration or rollout is performed by this PR.
Large datasets may need a planned migration window because readiness waits for
backfill. Keep the existing service key available; replacing `USER_KEK` with
unrelated bytes is not customer-key rotation and makes stored data unreadable.

Rotation is an operator-only command using the same database/KMS credentials and
access controls as user-service. It is not exposed as a customer API and returns
no key metadata:

```sh
# Example only; run in an authorized maintenance environment.
go run ./services/user-service/cmd/server -rotate-customer-key CUSTOMER_ID
```

On success it emits a generic confirmation and exits. On failure it emits a
generic failure and exits nonzero; it does not print the customer or key. Profile
API fields remain unchanged. The web privacy indicator is a separate frontend
change, not a new key-management API.


### DB-58 identity expansion (partial delivery)

Migrations `0008`/`0009` add nullable `identity_enc`, a compatibility trigger,
and a concurrent partial backfill index. Name and birth date use the customer's
existing DEK with the authenticated field label `identity`; no new key source or
external dependency is introduced. There is no name/birth-date lookup or unique
constraint, so they need no new blind index. The CPF index is unchanged.

New writes atomically update encrypted identity and the original `full_name` and
`birth_date` columns. Readers prefer ciphertext and use those original columns
only when `identity_enc IS NULL`. A present ciphertext that cannot be decrypted
fails closed without returning a partial profile or falling back to plaintext.
The trigger invalidates identity ciphertext if a preceding DB-52 binary changes
name/birth date or rewrites CPF without replacing `identity_enc`. This includes
its key-rotation command, preventing reads of identity under a discarded DEK.

The startup backfill also finds rows without `identity_enc`, in batches of 100,
committing one customer at a time. An identity-only upgrade preserves existing
ciphertexts, wrapped key/version, business timestamps and outbox. It takes the
customer advisory lock and row lock; repeat runs skip completed rows. After all
old binaries have drained, rerun the same startup backfill to cover their final
writes. Readiness still waits for backfill; large datasets need rollout sizing.

Rolling compatibility applies to the already converted DB-52 schema and its
preceding binary. It does not make the earlier DB-52 CPF format conversion safe
for pre-DB-52 binaries. No plaintext columns are dropped or cleared by the new
identity expansion. A later contract phase must stop plaintext identity writes
and remove/clear those copies before key deletion can erase the identity.

This is **not completion of DB-58 or a crypto-shredding guarantee**. Identity-service email/name and account-service holder name now have
encrypted copies under service-wide keys (see their pages); it does not
change prior
outbox payloads, logs, backups or ledger data. Cross-service key ownership,
retention duration/start event, coordinated shred with four-eyes authorization,
removed-data API/UI states and the back-office e2e still need implementation
following the CTO's policy/architecture decision. There is no shred endpoint,
job or automatic deletion in this partial delivery. Existing log-redaction
behavior is retained; no new identity data is logged or published.
