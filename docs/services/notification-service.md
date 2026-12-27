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

## Push token encryption: rollout and keys (DB-57)

**Rollout (expand / contract).** The change is compatible with the previous version, so replicas can be replaced one by one.

1. *Expand.* Deploy this version. Migrations `0006` to `0009` add the encrypted columns, make `token` optional and move its uniqueness to a concurrently built index. Old replicas are tolerated during the rollout, not supported: they still write clear tokens, but they look tokens up in the old column, so on them pushes and device listing can fail for converted rows until they are gone. Keep that window short (replace them all in one rollout). Every new replica converts the clear tokens it finds at start and every 10 minutes (`EncryptExistingTokens`). A token that an old replica registered next to an encrypted copy is merged: the active row keeps it (with two active rows, the most recently registered one, because that customer holds the phone now), the other is revoked and its queued pushes are cancelled.
2. *Wait until no old replica is left*, then check that `SELECT count(*) FROM push_devices WHERE token IS NOT NULL` is `0`.
3. *Contract.* In a later release, drop the `token` column and the `push_devices_token_plain` index (tracked in the roadmap and in the DB-57 follow-up issue). Do not drop it before step 2.

**Interrupted index builds.** A `CREATE UNIQUE INDEX CONCURRENTLY` (migrations `0007`, `0008`) that is interrupted or fails leaves an INVALID index that still exists, so a retry with `IF NOT EXISTS` skips it and the uniqueness is not enforced. After the rollout (and after any failed run) check `SELECT c.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE NOT i.indisvalid AND c.relname IN ('push_devices_token_plain', 'push_devices_token_idx')` returns no rows; if it does, `DROP INDEX CONCURRENTLY` the invalid one and run the migration again.

**Self-repair.** Registering the same token again seals it anew, so a row whose ciphertext was damaged repairs itself.

**Keys.** The key-encryption key (KEK) comes from kms-service (`notification-service/push-tokens`) or, for local runs only, `PUSH_TOKEN_KEK`. It wraps the data keys in `push_data_keys`; each token is bound to its device row. The blind index (`token_idx`) is derived from the KEK.

**Rotating the KEK.** A new KEK cannot open the old data keys and gives different `token_idx` values, so a rotation needs the old and the new KEK together: unwrap each data key with the old one and wrap it with the new one, then recompute `token_idx` for every device (decrypt, hash with the new KEK, update). That job does not exist yet; until it does, rotate the KEK only inside kms-service, which keeps the old versions readable. Rotating only the data key means adding a row to `push_data_keys` with a higher version: new tokens use it, old ones stay readable.

**Last error.** `push_jobs.last_error` is one of `invalid_token`, `provider_error`, `timeout`, `canceled`, `worker_stopped`. A token that cannot be decrypted fails only its own job (`provider_error`, logged with the job and device ids) and never stops the queue.
