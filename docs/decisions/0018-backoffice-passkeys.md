# ADR-0018: Back Office passkeys

- **Status:** Proposed (implementation scope and dependency approved by CTO; independent review pending)
- **Date:** 2026-12-25

## Context

Back Office analysts currently authenticate through identity-service and TOTP.
DB-51 adds phishing-resistant passkeys while keeping existing sessions, refresh
rotation and MFA authorization. The assignment places credentials in user-service.
The CTO explicitly approved extending the work to identity-service and using
go-webauthn for protocol validation.

## Decision

User-service owns full passkey credential records and one-use, 120-second
server-side ceremonies in PostgreSQL. Use go-webauthn v0.18.2 with discoverable
credentials and required user verification, explicit RP/origins and disabled
cross-origin ceremonies. Do not implement signature or attestation validation
ourselves. Registration requires an existing analyst MFA session.

Identity-service calls the assertion verifier directly and rechecks current role
and lockout, then issues its existing signed tokens with `amr=["webauthn"]`.
Persist AMR on rotating refresh tokens so refresh preserves the method actually
used. The gateway recognizes this method as MFA. Keep TOTP as bootstrap/recovery.

Consume ceremonies before verification so failures cannot be replayed. Commit
credential mutations and a local audit event atomically, and commit successful
session issuance with an identity outbox event. Restrict workload access per
passkey RPC when mTLS is enabled. Keep passkeys disabled until RP/origins are set.

## Alternatives Considered

- Put keys in identity-service: simpler authentication ownership, but contrary
  to the assigned storage boundary; no data ownership move is made in DB-51.
- Let the gateway pass a boolean verification result to the token issuer:
  rejected because the issuer should call the trusted verifier itself.
- A gateway-only temporary MFA flag: rejected because it would not follow the
  established signed session and refresh model.

## Consequences

Identity-service gains a user-service dependency for passkey login, while
password/TOTP login keeps its existing path. Verifier or audit failure denies
passkey login; a new ceremony is needed after failure or a lost response.
Credential data stays with user-service and only public keys are persisted.
The local passkey audit and identity outbox are separate from the existing
backoffice audit API. Credential deletion prevents new assertions but does not
revoke existing sessions; session revocation keeps its current semantics.
SSO integration, physical-device/browser qualification, audit UI and account
recovery beyond existing TOTP remain outside this backend delivery.
