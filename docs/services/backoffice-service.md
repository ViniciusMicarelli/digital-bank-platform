# backoffice-service

## Responsibility

Makes what bank staff do **accountable**: a tamper-evident audit trail of every back-office action and **four-eyes approvals**, where a sensitive action requested by one analyst only runs once a different analyst approves it. The api-gateway calls it, and pix-service calls `ListApprovals` (filtered by kind and target on the server) to confirm a Pix contestation approval before applying a decision above the four-eyes amount; it calls account-service, credit-service and transaction-service to carry out approved actions.

## Capabilities

| Capability | Status |
|---|---|
| Audit trail: append-only table (triggers refuse `UPDATE`, `DELETE`, `TRUNCATE`) | ✅ |
| Hash chain: each event stores the SHA-256 of the previous hash and its own fields (length-prefixed, details sorted, UTC microseconds); appends are serialized with an advisory lock, so the chain never forks | ✅ |
| `VerifyAudit` recomputes the chain and reports the first event that does not match (edited, removed or reordered) | ✅ |
| `ListAudit` by target (customer, account) and/or actor, newest first | ✅ |
| Four-eyes approvals for unblocking an account: one open request per account, 24 h to decide, the requester can never decide (`SAME_ANALYST`, also a database `CHECK`), a rejection needs a reason | ✅ |
| Approved actions run right away; a transient failure leaves the approval `APPROVED` and a recovery loop retries it (the unblock is idempotent: an account already active counts as done); a refusal settles it `FAILED` with the reason | ✅ |
| Every approval step (requested, approved / rejected, executed / failed, expired) is written to the trail in the same transaction | ✅ |
| Four-eyes on credit limits above R$ 10.000,00 (`LIMIT_INCREASE`, params `account_id` and `granted_minor`): the first analyst's approval opens the request, the second one's runs `DecideLimitRequest` in credit-service with both names (idempotent: a request already granted with this approval counts as done); credit-service refuses such a grant without a different second approver (`FOUR_EYES_REQUIRED`), and its automatic analysis never grants above that line | ✅ |
| Four-eyes manual credits (`MANUAL_CREDIT`, up to R$ 50.000,00, reason shown to the customer): approving posts a `MANUAL_CREDIT` from the ledger's `manual-adjustments` account (0008), idempotent on the approval; the customer sees it in the statement and is notified | ✅ |
| Four-eyes Pix contestations (`PIX_CONTESTATION`, `ACCEPT` or `REJECT`, above R$ 10.000,00): approving runs the decision in pix-service, the requester recorded as first analyst and the approver as the second | ✅ |
| Audit export to WORM storage | planned |

## Approval States

```mermaid
stateDiagram-v2
    [*] --> PENDING: analyst A requests
    PENDING --> APPROVED: analyst B approves
    PENDING --> REJECTED: analyst B rejects (reason)
    PENDING --> EXPIRED: 24 h without a decision
    APPROVED --> EXECUTED: action done
    APPROVED --> FAILED: action refused (e.g. ACCOUNT_NOT_BLOCKED)
    APPROVED --> APPROVED: outage, retried by the recovery loop
```

## Audit events

The gateway writes an event **before** each staff action and refuses the action when it cannot (fail closed, 503 `AUDIT_UNAVAILABLE`); when the action itself then fails, it adds `<ACTION>_FAILED` with the error.

| Action | Target | Written by |
|---|---|---|
| `CUSTOMER_FILE_VIEW` | customer | gateway (every look at personal data, LGPD) |
| `KYC_APPROVE`, `KYC_REJECT` | customer | gateway |
| `ACCOUNT_BLOCK` | account | gateway |
| `DISPUTE_ACCEPT`, `DISPUTE_REJECT` | account | gateway (card disputes) |
| `DISPUTE_REPRESENTMENT`, `DISPUTE_ARBITRATION_START`, `DISPUTE_ARBITRATION_WON`, `DISPUTE_ARBITRATION_LOST` | account | gateway (card representment and arbitration) |
| `LIMIT_APPROVE`, `LIMIT_REJECT` | account | gateway (credit limit requests) |
| `APPROVAL_REQUESTED`, `APPROVAL_APPROVED`, `APPROVAL_REJECTED`, `APPROVAL_EXECUTED`, `APPROVAL_FAILED`, `APPROVAL_EXPIRED` | account | backoffice-service |

## Configuration

| Variable | Default |
|---|---|
| `GRPC_ADDR` | `:9013` |
| `METRICS_ADDR` | `:9113` |
| `DATABASE_URL` | `postgres://bank:bank@localhost:54329/backoffice` |
| `ACCOUNT_ADDR` | `127.0.0.1:9002` |
| `RECOVERY_INTERVAL` | `30s` |

## Caller limits

`ALLOWED_CALLERS` only lets a workload connect; `CallerPolicy` (grpcapi/callers.go) then decides, per method, what it may do. It is an allowlist for every caller: a workload or a method that is not listed is `PERMISSION_DENIED` / `CALLER_NOT_ALLOWED`, including methods added later until someone lists them. Without a verified identity (mTLS off, local development) the call passes, as in `mtls.Authorize`.

| Caller | May call | Why |
| --- | --- | --- |
| api-gateway | RecordAudit, ListAudit, VerifyAudit, RequestApproval, ListApprovals, DecideApproval | The staff console; the only place an analyst is authenticated. |
| pix-service | ListApprovals | Confirms a four-eyes approval. It cannot decide approvals, so a compromised pix-service cannot forge the second analyst of any approval (manual credits included). |
| anyone else (dev-client, other services) | nothing | The e2e suite uses the back office over HTTP through the gateway, not over gRPC. |
