# notification-service

## Responsibility

Tells customers what happened to their money: turns the other services' events into notifications, keeps an in-app inbox, delivers pushes and e-mails according to preferences, and streams new notifications live.

## Capabilities

| Capability | Status |
|---|---|
| Notifications from events: Pix received / sent / failed, transfers received, card purchases approved / declined (debit or credit), invoice closed / overdue / payment received, boleto paid / scheduled / not paid, account blocked / unblocked, Pix contestation opened / blocked / decided for payer and receiver (the receiver never sees the payer's data or reason) (texts in Portuguese, amounts as `R$ 1.234,56`) | ✅ |
| Exactly once per event (inbox + `UNIQUE (event_id, account_id)`), even when Kafka redelivers | ✅ |
| Account → customer from `account.opened` events, or asked to account-service when another topic's event arrives first | ✅ |
| Inbox: list (newest first, unread filter, cursor), unread count, mark some or all read | ✅ |
| Preferences: push (default on) and e-mail (default off, important notifications only: failures, bills, security) | ✅ |
| Push / e-mail sent after the commit by a dispatcher, retried up to 5 times (providers simulated by logging) | ✅ |
| Live stream (Server-Sent Events through the gateway): new notifications in milliseconds, across replicas, with `Last-Event-ID` replay after a reconnection | ✅ |
| A new deployment only notifies recent events (the consumer group starts 10 minutes back; events older than 24 h are never announced) | ✅ |
| Push devices (`push_devices`, token unique, per customer, max 10 active), registration idempotent by token, revoke; push preferences by group (transactions, security, billing) on top of the master switch | ✅ |
| Push queue (`push_jobs`): one job per active device, sent by a `PushSender` port with a **sandbox implementation** (no APNs / FCM), retry with backoff, an invalid token revokes the device, payload is a generic title and a deep link only | ✅ |
| Devices revoked on logout (`identity.session.ended`) and when the customer's last account closes (`account.closed`) | ✅ |
| Push hardening: another customer's live token is never taken over; preferences updated atomically per group; `security` pushes always on; the attempt is counted when the job is claimed; finished pushes and revoked devices purged after `PUSH_RETENTION` (default 30 days) | ✅ |
| Push hardening II (DB-57): device tokens encrypted at rest with envelope encryption (AES-GCM data key in `push_data_keys`, wrapped by a key from kms-service / `PUSH_TOKEN_KEK` for local runs; the ciphertext is bound to its device row), looked up by a keyed hash (`token_idx`); tokens saved in clear by DB-56 are converted at startup (`EncryptExistingTokens`) and a later migration drops the clear `token` column. `push_jobs.last_error` holds only a fixed code (`invalid_token`, `provider_error`, `timeout`, `canceled`, `worker_stopped`), enforced by a CHECK; retries wait between half and the whole backoff (jitter), so a provider outage is not retried all at once | ✅ |
| Real APNs / FCM and e-mail providers, quiet hours | planned |

## Live Stream Across Replicas

```mermaid
sequenceDiagram
    participant K as Kafka
    participant A as notification-service (replica A)
    participant DB as PostgreSQL
    participant B as notification-service (replica B)
    participant GW as api-gateway
    participant C as Browser (EventSource)
    C->>GW: GET /v1/notifications/stream
    GW->>B: Subscribe (gRPC server stream)
    K->>A: pix.transfer.received
    A->>DB: INSERT notification + pg_notify('notifications', customer) (one transaction)
    DB-->>B: NOTIFY (on commit)
    B->>DB: notifications after the last one sent
    B-->>GW: notification
    GW-->>C: id / event / data
```

Whichever replica consumes the event, the one holding the client's stream is woken by `LISTEN / NOTIFY` and reads what is new (measured: ~6 ms in the test across two instances). Streams also re-read every 15 s, so a lost NOTIFY only delays a notification. The gateway sends a ping comment every 15 s, lifts the server write timeout for the stream and ends it after 10 minutes so the client reconnects with a fresh token, resuming from `Last-Event-ID`.

## gRPC API

Defined in [`contracts/proto/bank/notification/v1/notification.proto`](../../contracts/proto/bank/notification/v1/notification.proto). Callers: api-gateway.

| Method | Description |
|---|---|
| `ListNotifications` / `MarkRead` | Inbox |
| `GetPreferences` / `UpdatePreferences` | Channels |
| `Subscribe` | Server stream of new notifications |

## Events

| Publishes | Consumes |
|---|---|
| — | `bank.account.events`, `bank.transaction.events`, `bank.pix.events`, `bank.card.events`, `bank.credit.events`, `bank.payment.events`, `bank.user.events`, `bank.statement.events` (budget alerts) |

## Dependencies

- `account-service` (owner of an account not yet seen)
- Kafka

## Data

`notifications`, `deliveries`, `preferences`, `account_owners`, `inbox`.

Consent events (`user.consent.granted|revoked|expired|access_summary`) become profile notifications to the customer ("PoupaMais leu seu saldo e seu extrato (7 consultas)"). The summary with zero reads is dropped.
