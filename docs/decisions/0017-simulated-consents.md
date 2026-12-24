# ADR-0017: Simulated Data-Sharing Consents

- **Status:** Accepted
- **Date:** 2026-12-24

## Context

The product needs to show how a customer shares read access to their data with a third-party app and takes it back. This is a **simulation**: the apps are fictitious and it is not Open Finance Brasil (no participants, no certificates, no real data).

## Decision

- user-service owns consents: `consent_apps` (fixed catalogue with allowed scopes), `consents`, `consent_events`, `consent_requests` (idempotency).
- The app authenticates with an opaque token `mbc_` + base64url(HMAC-SHA256(master key, consent id)). It is shown once; only its SHA-256 is stored. It is a different credential from the customer JWT and is refused on customer endpoints, and the JWT is refused on `/v1/open/*`.
- Scopes `BALANCE`, `STATEMENT`, `CARDS_MASKED`; term at most 90 days (CHECK in the database and refusal `CONSENT_TERM_TOO_LONG`); at most 20 active consents per customer.
- Create and revoke are idempotent on `(customer, Idempotency-Key)` with a request fingerprint (ADR-0016); a per-customer advisory lock serializes them.
- Every open read calls `AuthorizeConsent`, which locks the consent row, expires it lazily and appends an ACCESS event in the same transaction. A read and a revoke are therefore ordered: a read that wins is audited, one that loses gets 401. No cache in the gateway.
- Audit is a per-consent hash chain (`prev_hash`, `hash`); `VerifyChain` also rejects an ACCESS after REVOKED or EXPIRED.
- The customer is notified of grant, revoke, expiry and an hourly access summary through the outbox.
- Responses on `/v1/open/*` are whitelisted and masked, `no-store`, `X-Simulated`, and rate limited by IP and token.
- **No step-up on grant.** The simulation moves no money and exposes masked reads only; step-up is optional hardening.

## Consequences

- Revoke is effective for the next read, at the cost of one gRPC call per open read.
- A leaked token gives read access until revoked or expired (at most 90 days); it is not recoverable from the database.

## Alternatives Considered

- **JWT per consent**: cannot be revoked at once without a lookup, which removes its advantage.
- **Consents in the gateway**: the gateway keeps no state.
