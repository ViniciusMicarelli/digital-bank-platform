# Consents (simulated data sharing)

> **Simulado.** This is a teaching simulation of "share my data with an app". It is **not** Open Finance Brasil: no regulator, no real institutions, no real apps, no FAPI/mTLS, no real customers. The two apps in the catalogue are fictitious. Screens and texts must say "simulado".

A customer lets a fictitious app **read** a small part of their data, for a limited time, and can take it back at any moment. The consent lives in `user-service`; `api-gateway` exposes it.

## Concepts

| | |
|---|---|
| **Scope** | `BALANCE` (account balance), `STATEMENT` (statement items), `CARDS_MASKED` (cards, last 4 digits only) |
| **Term** | 1 to **90 days**, chosen by the customer. More than 90 → `422 CONSENT_TERM_TOO_LONG` |
| **Status** | `ACTIVE` → `REVOKED` (customer) or `EXPIRED` (term ended). Never goes back to `ACTIVE`; to share again, grant a new consent |
| **Token** | Opaque string `mbc_…`, shown **once**, in the answer that creates the consent (replaying the same request returns it again). The bank stores only its hash. The app sends it as `Authorization: Bearer mbc_…` to `/v1/open/*` |
| **Account** | A consent is for **one** account of the customer; the open endpoints read only that account |

Read-only: a consent never moves money and never changes anything. The open endpoints have no `POST`.

## Two kinds of caller

| Caller | Credential | Endpoints |
|---|---|---|
| The **customer** (web, mobile) | the usual customer access token (JWT) | `/v1/consent-apps`, `/v1/consents…` |
| The **app** (fictitious third party) | the consent token `mbc_…` | `/v1/open/…` |

A consent token never works on a customer endpoint, and a customer JWT never works on `/v1/open/*` (both are `401`).

## Customer endpoints

All need `Authorization: Bearer <customer JWT>` and are rate limited per customer (`429 RATE_LIMITED`).

### `GET /v1/consent-apps`

The fictitious apps that can be authorised.

```json
{ "apps": [
  { "id": "app-poupamais", "name": "PoupaMais", "description": "Controle de metas de economia (simulado)",
    "scopes": ["BALANCE", "STATEMENT"], "simulated": true },
  { "id": "app-contasclaras", "name": "ContasClaras", "description": "Organizador de gastos e cartões (simulado)",
    "scopes": ["BALANCE", "STATEMENT", "CARDS_MASKED"], "simulated": true }
] }
```

`scopes` are the ones the app may ask for.

### `POST /v1/consents`

Grants a consent. **`X-Step-Up-Token` required**, obtained from `POST /v1/auth/step-up` for the same customer (5-minute validity); absent/invalid/another customer gives `403 STEP_UP_REQUIRED`. Revocation does not require step-up. **`Idempotency-Key` required** (8–100 chars, as everywhere).

```json
{ "app_id": "app-poupamais", "account_id": "<uuid of the customer's account>",
  "scopes": ["BALANCE", "STATEMENT"], "expires_in_days": 30 }
```

`201`:

```json
{ "id": "<uuid>", "app": { "id": "app-poupamais", "name": "PoupaMais", "simulated": true },
  "account_id": "<uuid>", "scopes": ["BALANCE", "STATEMENT"], "status": "ACTIVE",
  "created_at": "2031-01-01T12:00:00Z", "expires_at": "2031-01-31T12:00:00Z",
  "revoked_at": null, "last_access_at": null, "access_count": 0,
  "simulated": true,
  "token": "mbc_…" }
```

`token` is present **only** in this answer (and in a replay of the same request while its idempotency key remains, retained for 30 days). Replay returns current consent state, not a frozen response. Key rotation requires revoke/regrant; see ADR-0017 for the distinction between old issued tokens and rederived replay tokens.

| Case | Answer |
|---|---|
| Same key, same body | the **same** consent and token, `201` (nothing new is created) |
| Same key, different body | `409 IDEMPOTENCY_CONFLICT` |
| No / malformed key | `400 IDEMPOTENCY_KEY_REQUIRED` |
| Not a valid body, `scopes` empty, repeated or unknown, `expires_in_days` < 1 | `400 INVALID_ARGUMENT` |
| `expires_in_days` > 90 | `422 CONSENT_TERM_TOO_LONG` |
| Unknown app | `422 APP_NOT_FOUND` |
| A scope the app may not ask for | `422 SCOPE_NOT_ALLOWED_FOR_APP` |
| 20 active consents already | `422 TOO_MANY_CONSENTS` |
| Account is not the caller's (or does not exist) | `404 NOT_FOUND` |

### `GET /v1/consents`

The caller's consents, newest first (at most 100). Optional `?status=ACTIVE|REVOKED|EXPIRED`. Same shape as above inside `{"consents": [...]}`, **without** `token`.

### `GET /v1/consents/{id}`

One consent (same shape, no `token`). Somebody else's or unknown id → `404 NOT_FOUND`.

### `GET /v1/consents/{id}/events`

What happened, newest first (at most 50): `{"events": [{"seq": 3, "action": "ACCESS", "scope": "BALANCE", "at": "…"}, …]}`. `action` is `GRANTED`, `ACCESS` (with `scope`), `REVOKED` or `EXPIRED`. No hashes, no data that was read.

### `POST /v1/consents/{id}/revoke`

Takes the consent back **immediately**. **`Idempotency-Key` required.** No body (or `{}`).

`200` with the consent (`status: "REVOKED"`, `revoked_at` set). From this moment every `/v1/open/*` call with its token is `401 CONSENT_REVOKED`.

| Case | Answer |
|---|---|
| Same key again | the same `200` |
| Same key on **another** consent | `409 IDEMPOTENCY_CONFLICT` |
| Already revoked (new key) | `200`, nothing changes |
| Already expired | `422 CONSENT_EXPIRED` |
| Somebody else's or unknown id | `404 NOT_FOUND` |

## Open endpoints (for the app)

Read-only. `Authorization: Bearer mbc_…`. Answers carry `Cache-Control: no-store` and `X-Simulated: true`. Rate limited per consent and per client address (`429 RATE_LIMITED`, `Retry-After`).

| Method | Path | Scope | Answer |
|---|---|---|---|
| `GET` | `/v1/open/balance` | `BALANCE` | `{"account_id", "available": Money, "posted": Money, "pending": Money, "simulated": true}` |
| `GET` | `/v1/open/statement?limit=&cursor=` | `STATEMENT` | `{"items": [{"id", "type", "direction", "amount": Money, "counterparty_name", "description", "occurred_at"}], "next_cursor", "simulated": true}` (limit up to 100) |
| `GET` | `/v1/open/cards` | `CARDS_MASKED` | `{"cards": [{"id", "kind", "status", "last4", "expiry_month", "expiry_year"}], "simulated": true}` |

No profile document/contact fields, PAN or CVV are selected. Statement `counterparty_name` and `description` pass through `scrub()`: it masks sequences of 11+ digits with usual punctuation, but preserves names, e-mails and shorter phone numbers. It is not a general PII anonymizer. Only synthetic data is supported. Blocked/closed/unavailable accounts return `403 ACCOUNT_NOT_ACTIVE` on grant/open reads; ownership is rechecked per open read.

| Case | Answer |
|---|---|
| No token, not `mbc_…`, or unknown | `401 INVALID_CONSENT_TOKEN` |
| Consent revoked | `401 CONSENT_REVOKED` — at once, no cache |
| Consent expired (term ended) | `401 CONSENT_EXPIRED` — at once, even before the expiry job runs |
| Token is valid but the scope was not granted | `403 INSUFFICIENT_SCOPE` |
| Too many requests | `429 RATE_LIMITED` |

Order of checks: token (401) → status (401) → scope (403).

Each answered read is recorded (`ACCESS`, with the scope) in the consent's audit trail, in the same database transaction that decides to allow it; a read refused with 401 or 403 is not.

## Notifications

At most **once per hour per consent** (interval `CONSENT_SUMMARY_INTERVAL`), if the app read anything since the last summary, the customer gets one aggregated notification, for example *"PoupaMais leu seu saldo e extrato (5 consultas)"*. Nothing is sent when nothing was read. The customer is also notified when a consent expires.

## Audit

Every consent has a hash chain: each event (`GRANTED`, `ACCESS`, `REVOKED`, `EXPIRED`) stores the SHA-256 of its fields and of the previous event, so a changed, removed or reordered record is detected. A revoke and a read of the same consent are serialised: every `ACCESS` comes before `REVOKED`, never after. The reader does not see hashes; `user-service` can verify a chain.

## Errors

Same envelope as the rest of the API: `{"error": {"code", "message", "correlation_id"}}`.

## Not in this simulation

OAuth/OIDC redirects, FAPI, DCR, consent by institution, payment initiation, fine-grained permissions, an app console, real third parties. Step-up (`X-Step-Up-Token`) is **not** required to grant a consent in this version; a production system should require it.
