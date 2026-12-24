# ADR-0017: Simulated Data-Sharing Consents

- **Status:** Accepted
- **Date:** 2026-12-24

## Context

The product needs to show how a customer shares read access to their data with a third-party app and takes it back. This is a **simulation**: the apps are fictitious and it is not Open Finance Brasil (no participants, no certificates, no real data).

## Decision

- user-service owns consents: `consent_apps` (fixed catalogue with allowed scopes), `consents`, `consent_events`, `consent_requests` (idempotency).
- The app authenticates with an opaque token `mbc_` + base64url(HMAC-SHA256(master key, consent id)). It is returned on create and its idempotent replay while the request key is retained (30 days); only its SHA-256 is stored. It is a different credential from the customer JWT and is refused on customer endpoints, and the JWT is refused on `/v1/open/*`.
- Scopes `BALANCE`, `STATEMENT`, `CARDS_MASKED`; term at most 90 days (CHECK in the database and refusal `CONSENT_TERM_TOO_LONG`); at most 20 active consents per customer.
- Create and revoke are idempotent on `(customer, Idempotency-Key)` with a request fingerprint (ADR-0016); a per-customer advisory lock serializes them.
- Every open read calls `AuthorizeConsent`, which locks the consent row, expires it lazily and appends an ACCESS event in the same transaction. A read and a revoke are therefore ordered: a read that wins is audited, one that loses gets 401. No cache in the gateway.
- Audit is a per-consent hash chain (`prev_hash`, `hash`); `VerifyChain` also rejects an ACCESS after REVOKED or EXPIRED.
- The customer is notified of grant, revoke, expiry and an hourly access summary through the outbox.
- Responses on `/v1/open/*` are whitelisted and masked, `no-store`, `X-Simulated`, and rate limited by IP and token.
- **Step-up required on grant.** `POST /v1/consents` uses the same fresh password (+ TOTP when enabled) confirmation as data export, bound to the same customer. Revoke needs only the normal customer JWT so access can be cut promptly.
- The IP limiter runs before authorization. A second bucket uses only the validated consent ID after `AuthorizeConsent`, so arbitrary tokens do not grow the in-memory consent bucket map. Authorization may record ACCESS even if this later limiter or the account check refuses the HTTP read. Redis failures retain the existing fail-open limiter policy.
- `last_access_at` and `access_count` live on `consents` and update atomically with ACCESS under the consent lock. Migration 0004 backfills old events once; listing/detail no longer aggregate the lifetime ACCESS history. Audit history is retained; hourly summaries scan only events after `notified_seq`.
- The gateway checks account ownership and ACTIVE status on grants and every open read. Blocked/closed/missing accounts fail closed. This check is at the gateway, not the user-service RPC: user-service has no account client. Account status and consent authorization are separate calls, so an account lifecycle change concurrent with an in-flight read is not serialized with it.

## Consequences

- Revoke is effective for the next read, at the cost of one gRPC call per open read.
- A leaked token gives read access until revoked or expired (at most 90 days); it is not recoverable from the database.

## Alternatives Considered

- **JWT per consent**: cannot be revoked at once without a lookup, which removes its advantage.
- **Consents in the gateway**: the gateway keeps no state.

## Replay, key rotation and data minimization limits

Create replay returns the current consent and rederives its token; it does not replay an immutable original response. The request key is retained for 30 days (purged by the service cleanup job); after cleanup the same key may create another consent. GET/list never return a token.

`USER_KEK` supplies the master key only in the local legacy mode. With `KMS_ADDR`, the persisted data key is loaded from KMS; changing the environment variable does not rotate that stored key. Replacing the effective master key changes the derived token: create replay then returns a different token whose hash does not match the original stored hash and authorization rejects that new token. Previously issued tokens still match the stored hash and remain usable until revoked/expired. Therefore rotation must explicitly revoke existing consents and grant new ones; do not treat a key change alone as automatic revocation. A key-versioned migration is future work.

`CARDS_MASKED` whitelists last4/expiry/status and omits holder/CVV/PAN. `STATEMENT` includes counterparty names and descriptions. `scrub()` masks digit sequences of 11 or more digits with usual punctuation (CPF/CNPJ/PAN and long phone numbers); it does not anonymize names, e-mail addresses, shorter phone numbers or arbitrary free text. No profile document/contact fields are selected, but text sanitization is not a general PII filter. Fixtures and apps remain synthetic.
