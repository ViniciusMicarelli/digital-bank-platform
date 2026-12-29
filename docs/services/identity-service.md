# identity-service

## Responsibility

Who the customer is. It owns credentials and sessions, issues access tokens, and publishes the public keys that let everyone else verify them. No other service holds a signing secret.

## Capabilities

| Capability | Status |
|---|---|
| Sign-up with email + password (argon2id, m=19 MiB, t=2, p=1; 10–128 characters, no composition rules) | ✅ |
| Login with lockout (5 failures → 15 min) and the same cost for unknown emails (dummy hash), so timing does not reveal accounts | ✅ |
| TOTP MFA (RFC 6238, SHA-1, 6 digits, ±1 step), enroll → confirm, replay protection (`totp_last_step`) | ✅ |
| Ed25519 (EdDSA) access tokens, 15 min, `kid` header, issuer `digital-bank-identity`, audience `digital-bank-api` | ✅ |
| Rotating refresh tokens (30 days, stored as SHA-256), reuse detection revoking the whole family, logout | ✅ |
| Sessions (one per login = refresh token family) with a readable device from the User-Agent ("Chrome no macOS", "App no iPhone"), the client IP and last use; access tokens carry `sid`; the customer lists them and ends one or all the others (`ListSessions`, `RevokeSession`, `RevokeOtherSessions`); a login from a device never used before (not the first login) publishes `identity.session.new_device`, which becomes a "Novo acesso" notification. Ending a session stops its refresh at once; access tokens already issued live out their 15 minutes | ✅ |
| JWKS (`GetJwks`) and key rotation (`RotateSigningKey`, automatic after 30 days); retired keys stay published for 20 min | ✅ |
| Signing keys and TOTP seeds encrypted at rest (AES-256-GCM under `IDENTITY_KEK`, bound to their row) | ✅ |
| Step-up tokens (`StepUp`): password (+ TOTP when enabled) re-checked with lockout; 5-minute token, audience `digital-bank-step-up`, `amr` claim, required by the gateway for sensitive actions | ✅ |
| Roles: `CUSTOMER` and `ANALYST` (back office) in the access token's `role` claim, kept across refreshes | ✅ |
| `amr` claim (RFC 8176): `pwd`, plus `otp` when TOTP is enabled (logins then require the code); the back office requires `otp` | ✅ |
| Development analysts bootstrapped from `BOOTSTRAP_ANALYSTS` (`email:TOTPSECRET`, comma separated) and `BOOTSTRAP_ANALYST_PASSWORD`, with TOTP enabled | ✅ |
| Password reset, device binding, session listing, staff from the bank's SSO with mandatory MFA | planned |

## Token Flow

```mermaid
sequenceDiagram
    participant C as Client
    participant GW as api-gateway
    participant ID as identity-service
    participant S as other services
    C->>GW: POST /v1/auth/login {email, password, totp_code}
    GW->>ID: Login
    ID-->>GW: access (EdDSA, kid) + refresh
    GW-->>C: tokens
    C->>GW: GET /v1/accounts (Bearer access)
    GW->>ID: GetJwks (cached 5 min, refetched on unknown kid)
    GW->>GW: verify signature, iss, aud, exp
    GW->>S: gRPC as customer
    C->>GW: POST /v1/auth/refresh {refresh}
    GW->>ID: Refresh → new pair, old token revoked
```

## Refresh Token Reuse Detection

Each login starts a **family**. Refreshing revokes the presented token and issues the next one in the same family. If a revoked token is ever presented again, someone has a copy (the legitimate client already moved on, or an attacker did): the whole family is revoked and both must log in again.

## Why These Choices

- **Asymmetric tokens.** The gateway (and any future verifier) only needs public keys. A compromised gateway cannot mint tokens.
- **Opaque, hashed refresh tokens.** Long-lived credentials are revocable and useless if the table leaks.
- **Encryption with associated data.** Secrets are encrypted with `aad = "totp:<customer>"` / `"signing-key:<kid>"`, so a ciphertext moved to another row does not decrypt.
- **The KEK comes from the environment** in this repository; in production it comes from a KMS, and can be rotated thanks to the version byte in every ciphertext ([ADR-0015](../decisions/0015-encryption.md)).

## Personal data at rest (DB-58 expand phase)

Migrations `0006` to `0008` add `email_enc`, `email_index` and `full_name_enc` to `credentials`. New registrations write the ciphertexts **and** the original `email` and `full_name` columns in one statement, and the `email` and `full_name` plaintext columns are still written and read as a fallback. This is the expand phase only.

- **Keys.** Service-wide keys derived from `IDENTITY_KEK` (one for the ciphertexts, one for the e-mail blind index). They are **not per-customer keys**, so this does **not** make the data crypto-shreddable. Who owns customer keys across services is a pending decision.
- **Context.** Ciphertexts are bound with `credential-email:<customer>` and `credential-name:<customer>`; a ciphertext copied to another customer or field does not open.
- **Lookup and uniqueness.** Login finds the row by `email_index` (HMAC of the e-mail normalized by `domain.NormalizeEmail`, also applied to legacy rows during the backfill, so a legacy upper-case or padded e-mail still logs in), or by the plaintext column while the row has no index yet. A unique partial index on `email_index` backs the existing `UNIQUE` on `email`. There is no per-customer key rotation here, so uniqueness does not depend on one.
- **Reads** prefer the ciphertext and use plaintext only when it is `NULL`. A present ciphertext that fails to decrypt returns an error and never falls back.
- **Backfill.** On startup `BackfillPII` converts rows lacking the copies, in batches of 100, one transaction per row under a row lock. It writes only missing copies, so repeated and concurrent runs are safe, and a failing row is rolled back whole and stops startup. Before writing, it decrypts every ciphertext already on the row and aborts without writing if any fails or disagrees with the index (fail-closed, no self-heal; a corrupt row needs manual repair). Two legacy rows whose e-mails differ only in case or spacing collide on the canonical index and also stop startup until resolved. Rerun it (restart) after the last old binary drained to cover its final inserts. Large tables need rollout sizing because readiness waits for it.
- **Error redaction.** The store, the inbox and the backfill replace raw pgx errors (whose `Detail` can carry the failing row) with a generic error holding only SQLSTATE and constraint name; the gRPC and gateway layers already map unknown errors to a generic Internal.
- **Rolling compatibility.** The preceding binary only inserts plaintext rows (it never edits e-mail or name), so no trigger is needed: those rows are picked up by the backfill and read through the plaintext fallback meanwhile.

Not done: the contract phase (stop writing and clear the plaintext), per-customer keys and cross-service key ownership, retention and shred, and the e-mail in logs, backups and already published events. Do not describe the e-mail or name as erasable yet.

## gRPC API

Defined in [`contracts/proto/bank/identity/v1/identity.proto`](../../contracts/proto/bank/identity/v1/identity.proto). `RotateSigningKey` is for operators and is not exposed by the gateway.

| Method | Errors (reason) |
|---|---|
| `Register` | `INVALID_ARGUMENT`, `EMAIL_TAKEN` |
| `Login` | `INVALID_CREDENTIALS`, `MFA_REQUIRED`, `INVALID_MFA_CODE`, `ACCOUNT_LOCKED` |
| `Refresh` | `INVALID_REFRESH_TOKEN`, `REFRESH_TOKEN_REUSED` |
| `Logout` | — (unknown tokens are ignored) |
| `EnrollTotp` / `ConfirmTotp` | `TOTP_ALREADY_ENABLED`, `INVALID_MFA_CODE` |
| `GetJwks`, `RotateSigningKey` | — |

## Events

| Publishes (`bank.identity.events`) | Consumes |
|---|---|
| `identity.customer.registered` (customer id only, no PII) | — |

## Data

`credentials`, `refresh_tokens`, `signing_keys`, `outbox`.
