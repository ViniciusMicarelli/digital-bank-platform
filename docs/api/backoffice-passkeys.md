# DB-51: Back Office passkeys

Backend contract, pending independent Code Reviewer, QA and Security review.
No production deployment is part of this change. CTO authorized adding
identity-service and the go-webauthn dependency to the backend scope.

## HTTP endpoints

| Method | Path | Authorization | Result |
|---|---|---|---|
| POST | `/v1/backoffice/passkeys/registration/options` | ANALYST bearer token with MFA | 200 ceremony/options |
| POST | `/v1/backoffice/passkeys/registration/verify` | ANALYST bearer token with MFA, same analyst | 204 |
| GET | `/v1/backoffice/passkeys` | ANALYST bearer token with MFA | 200 own credentials |
| DELETE | `/v1/backoffice/passkeys/{credentialID}` | ANALYST bearer token with MFA | 204 |
| POST | `/v1/auth/passkeys/login/options` | Public, authentication IP rate limit | 200 ceremony/options |
| POST | `/v1/auth/passkeys/login/verify` | Public, authentication IP rate limit | 200 token pair |

Options endpoints accept an empty body. Both return:

```json
{
  "ceremony_id": "server-generated UUID",
  "expires_at": "RFC3339 UTC timestamp",
  "options": { "publicKey": { "challenge": "base64url" } }
}
```

The example abbreviates `options.publicKey`: pass the **entire** returned
`options.publicKey` to the browser after decoding its base64url fields. For
registration decode `challenge`, `user.id`, and each `excludeCredentials[].id`.
For login decode `challenge` and any credential descriptor IDs. Use
`navigator.credentials.create({publicKey})` for registration and
`navigator.credentials.get({publicKey})` for login. Use browser JSON option
parsers where available or the frontend's WebAuthn helper. Keep `ceremony_id`
unmodified alongside the request; it is not the WebAuthn challenge.

Both verification endpoints accept:

```json
{
  "ceremony_id": "UUID from options",
  "credential": {
    "id": "base64url credential ID",
    "rawId": "base64url credential ID",
    "type": "public-key",
    "response": { "clientDataJSON": "base64url" }
  }
}
```

This example also abbreviates the browser response. Send the complete browser
credential JSON (for example `credential.toJSON()`). Registration additionally
includes `response.attestationObject`; login includes `response.authenticatorData`,
`response.signature` and `response.userHandle`. Binary fields are base64url,
not arrays or Go's base64-encoded `bytes` RPC representation. Preserve extension
outputs and authenticator attachment when supplied by the browser.
Never send `analyst_id`, a role or a public key separately. The gateway gets
management identity from the verified bearer token; login derives it from the
verified discoverable credential's user handle.

Login is passwordless and requires user verification (PIN/biometric on the
platform authenticator). A successful login returns the same HTTP shape as
`POST /v1/auth/login`: `customer_id`, `access_token`, `token_type: Bearer`,
`expires_at`, `refresh_token`, `refresh_expires_at`. Identity rechecks that the
account exists, is currently ANALYST, and is not locked before issuing tokens.
The access token has `role=ANALYST`, `amr=["webauthn"]`, and a new `sid`.
Refresh rotation persists this method per refresh token family; it does not
infer that a passkey was used from enrollment. Existing logout, session
revocation and refresh reuse detection apply. Existing access tokens retain
their normal expiry; deleting a credential prevents new passkey logins and
does not immediately invalidate previously issued tokens or refresh families.

The credential list is `{ "credentials": [{ "id": "base64url", "created_at":
"RFC3339" }] }`. It never exposes public keys, counters or attestation data.
A user may register at most ten credentials. Duplicate credential IDs are
rejected globally. Removing the last passkey is allowed; retain TOTP for
recovery and the first enrollment. First enrollment requires an existing MFA
analyst session, so a password alone cannot enroll an attacker's device.

## Ceremony and error semantics

- Challenges expire after **120 seconds**, are random and stored only server-side
  in PostgreSQL, and survive replica changes. The client cannot supply session
  state, expected origin, RP ID, TTL or verification policy.
- Every verification attempt with a known ceremony ID consumes it atomically
  before parsing/verifying, including invalid, expired and mismatched attempts.
  After an error or a lost response, request fresh options; do not retry verify
  with the same ID. These operations have no Idempotency-Key semantics.
- RP ID, origin, challenge, signature, user handle, credential ownership, user
  presence and user verification are checked by go-webauthn. Cross-origin
  ceremonies are disabled. Counter rollback/clone warnings are rejected;
  zero counters are supported according to the library's WebAuthn behavior.
- Credential updates compare the persisted previous credential, preventing a
  stale concurrent update from overwriting counters or recreating a removed key.
- Errors use the gateway's existing `{error:{code,message,correlation_id}}`
  envelope: 401 `PASSKEY_INVALID` for a failed/expired/used ceremony or invalid
  credential operation, 401 `ACCOUNT_LOCKED` for locked accounts, 403
  `STAFF_ONLY`/`MFA_REQUIRED` for management authorization, 400 `INVALID_JSON`
  for malformed outer JSON, 503 `PASSKEY_DISABLED` when unconfigured, and
  sanitized 500 errors on storage/audit failure. Unknown/deleted accounts may
  return the existing 404 `NOT_FOUND` identity error. Do not distinguish a
  missing credential from another analyst's credential in the UI.

## Storage, audit and internal RPCs

`user-service` owns `staff_passkeys`, with the full library credential record
(including COSE public key, authenticator counters/flags and attestation data)
as JSONB associated with the analyst UUID, and `staff_passkey_challenges`.
Expired ceremonies are deleted by retention after at most the next hourly run
once one hour past expiry; validity always uses the 120-second TTL.

`staff_passkey_audit` records `REGISTERED`, `REMOVED` and `LOGIN_VERIFIED` in the
same transaction as the credential mutation. Audit failure rolls back that
mutation. Identity separately writes `identity.staff.passkey.login` to its
transactional outbox with the session/refresh token transaction. No token,
assertion or challenge is put into these audit events. The verification event
means the credential passed verification; only the identity event means a
session was issued. The local audit table is not exposed through the existing
backoffice-service audit API in this delivery. Failed ceremonies are consumed
but do not produce local success audit events.

Six typed RPCs on `bank.user.v1.UserService` mirror the management and ceremony
operations. `bank.identity.v1.IdentityService.LoginPasskey` calls
`UserService.FinishPasskeyLogin` directly and is the only issuer of tokens.
With mTLS enabled the user-service passkey interceptor restricts management,
listing and login-options RPCs to `api-gateway`; assertion finishing is limited
to `identity-service`. Identity is denied access to other user-service RPCs.
Compose and Helm caller lists and identity's `USER_ADDR` include this new link.
Plaintext is retained only for the repository's existing local/test mode;
production must retain the established mTLS and workload allowlists.

## Configuration and validation

On user-service set `WEBAUTHN_RP_ID` to the browser site's domain (without scheme
or port) and `WEBAUTHN_ORIGINS` to exact comma-separated allowed origins. HTTPS
is required except for `http://localhost` development. Example local settings:
`WEBAUTHN_RP_ID=localhost` and `WEBAUTHN_ORIGINS=http://localhost:8081`.
Passkeys remain disabled when both are empty; partial/invalid configuration
fails startup. No defaults are inferred from Host or forwarding headers.
Set identity-service `USER_ADDR` to the internal user-service gRPC address.

The integration suite uses isolated, automatically removed PostgreSQL databases
and a locally generated virtual Ed25519 authenticator. It makes no external
FIDO/SSO calls. Run on a disposable local PostgreSQL instance with
`PGTEST_REQUIRED=1` and `TEST_DATABASE_URL` configured, plus a disposable local
Redis at `REDIS_TEST_ADDR` for the gateway's existing rate-limit tests:

```sh
GOPROXY=off GOSUMDB=off go vet ./...
gofmt -l .
GOPROXY=off GOSUMDB=off PGTEST_REQUIRED=1 go test -race -count=1 ./...
```

Run these in each of `services/user-service`, `services/identity-service` and
`services/api-gateway`. Contract lint is `cd contracts && buf lint`.
No physical authenticator, browser UI, live SSO or production deployment is
claimed by these backend tests. Frontend enrollment/login wiring and independent
Code Reviewer, QA and Security reviews follow this PR.

Dependency reference: [go-webauthn v0.18.2 documentation](https://pkg.go.dev/github.com/go-webauthn/webauthn@v0.18.2/webauthn)
and [official release notes](https://github.com/go-webauthn/webauthn/releases/tag/v0.18.2),
consulted 2026-12-25.
