# card-service

## Responsibility

Debit cards: issuing, controls and real-time **purchase authorization**, then clearing and reversal. The card network is **simulated** (sandbox endpoints on the gateway play the network).

## Capabilities

| Capability | Status |
|---|---|
| Issue physical (5 years) and virtual (1 year) debit cards for active accounts, idempotent | ✅ |
| Temporary cards (single use): online only, valid for 24 hours, at most 3 live; the first approved purchase claims and cancels the card atomically (USED), so two concurrent purchases cannot both use it; a purchase declined after the claim gives the card back; never tokenized | ✅ |
| Block / unblock; cards follow the account (blocked account → cards blocked, closed → cancelled) | ✅ |
| Controls: online, international (off by default), contactless | ✅ |
| Reveal card number, expiry and CVV to the holder, behind step-up authentication (`Cache-Control: no-store`) | ✅ |
| Wallet tokens (BIN `999998`): a different number per device (Apple Pay, Google Pay, Samsung Pay, merchant), encrypted in the vault with its own blind index, suspendable/deletable without touching the card; token purchases need no CVV and resolve to the card | ✅ |
| Real-time authorization with ISO 8583-style response codes | ✅ |
| Clearing (full or partial) and merchant reversal | ✅ |
| Credit function: purchases held on the credit line (credit-service), at once or in 2 to 12 interest-free installments (credit only, at least R$ 5,00 each) | ✅ |
| Merchant refunds of cleared purchases (network `Refund`, idempotent on the network's reference): debit back to the checking account (`CARD_REFUND`), credit as a credit on the invoice | ✅ |
| Disputes (chargebacks): the customer disputes a cleared purchase within 90 days (not recognized, not received, duplicate, wrong amount, cancelled), all or part of it; one open dispute per purchase; an analyst decides in the back office, a won dispute refunds the amount | ✅ |
| "Not recognized" is fraud: the card is blocked in the same transaction (`FRAUD_SUSPECTED`) and the customer cannot unblock it (`CARD_COMPROMISED`, a new card is needed) | ✅ |
| Refunds are recorded with the purchase locked (never more than was cleared, never into an amount under dispute), the money moves after the commit and a worker retries refunds left `PENDING` | ✅ |
| Representment (the merchant contests the chargeback) and network arbitration, with the bank absorbing a final loss ([ADR-0019](../decisions/0019-card-representment-arbitration.md)) | done |
| 3-D Secure | planned |

## Disputes

```mermaid
stateDiagram-v2
    [*] --> OPEN: customer disputes a cleared purchase
    OPEN --> WON: analyst accepts → refund (PENDING → COMPLETED)
    OPEN --> LOST: analyst rejects (reason)
```

## Card Vault

- The card number (PAN) exists only in `card_vault`, **encrypted** with AES-256-GCM bound to the card id, plus an HMAC **blind index** so an authorization can find the card by PAN without decrypting anything.
- The **CVV is never stored**: it is derived as `HMAC(CVK, PAN | expiry)`, the way an issuer's HSM computes it with its card verification key. It cannot be recomputed without the key.
- PAN key, index key and CVK are derived from one master key (`CARD_VAULT_KEK`). Production would put them in an HSM and move the vault to its own service and database (PCI DSS scope reduction).
- Card numbers are 16 digits with a valid Luhn check digit under BIN `999999` (not assigned to a real issuer). Events and other services only ever see the card id and `last4`.

## Authorization Flow

```mermaid
flowchart TD
    N[Network: Authorize] --> C[Claim network_reference<br/>status PENDING_REVERSAL]
    C --> F{Card checks}
    F -- "unknown card" --> D14[Decline 14]
    F -- "blocked / cancelled" --> D62[Decline 62]
    F -- "expiry mismatch / expired" --> D54[Decline 54]
    F -- "CVV missing online / wrong" --> D82[Decline 82]
    F -- "online / intl / contactless off, blocked MCC" --> D57[Decline 57]
    F -- "above R$ 10.000" --> D61[Decline 61]
    F -- ok --> R[transaction-service: ReserveOutgoing<br/>DEBIT_CARD_PURCHASE = limit + ledger hold]
    R -- RESERVED --> A[Approve 00]
    R -- "INSUFFICIENT_FUNDS / LIMIT_EXCEEDED" --> D51[Decline 51 / 61]
    R -- "technical error" --> D91[Decline 91, stays PENDING_REVERSAL]
```

- **Idempotent on `network_reference`**: a network retry gets the same answer and never reserves twice.
- **Crash-safe**: the authorization is stored as `PENDING_REVERSAL` *before* any money is touched. If the reservation outcome is unknown (timeout, crash), the network gets `91` and a worker replays the reservation (idempotent: it returns what exists) and releases it. A declined purchase never leaves money held.
- **Clearing** captures the hold for the authorized amount or less (`CompleteTransaction` with an amount). **Reversal** releases it. Card reservations live up to 7 days (`CARD_AUTHORIZATION_TIMEOUT`) instead of a Pix's 15 minutes.
- Purchases appear in the statement as `DEBIT_CARD_PURCHASE` with the merchant's name.

Measured locally (docker compose, 54 authorizations): p50 2.6 ms, p99 9 ms, against a target of p99 < 200 ms (`card_authorization_seconds`).

## gRPC API

Defined in [`contracts/proto/bank/card/v1/card.proto`](../../contracts/proto/bank/card/v1/card.proto).

| Method | Description |
|---|---|
| `IssueCard` / `GetCard` / `ListCards` | Issue and query |
| `BlockCard` / `UnblockCard` / `UpdateControls` | Customer controls |
| `SetMonthlyLimit` | Spending limit per card and calendar month (Brasília), whole reais up to R$ 50.000,00; 0 removes it. A purchase that would go over it is declined (61, "card monthly limit"). Usage is summed from the authorizations themselves (approved, cleared net of refunds, and in flight), each stored before it is decided, so concurrent purchases see each other and the limit is never exceeded |
| `RevealCardDetails` | PAN, expiry, CVV |
| `TokenizeCard` / `ListTokens` / `UpdateToken` | Wallet tokens (the token number is returned once) |
| `Authorize` / `Clear` / `Reverse` / `Refund` | Network-facing |
| `ListAuthorizations` | A card's purchases with refunded amount and latest dispute |
| `OpenDispute` / `GetDispute` / `ListDisputes` / `DecideDispute` | Disputes (customer opens, analyst decides) |
| `SubmitRepresentment` / `StartArbitration` / `DecideArbitration` | After an accepted dispute: re-presentation (with staff-only evidence), arbitration and the final decision. Idempotent by key and body; the final analyst must differ from the earlier ones |
| `ListDisputeEvidence` / `GetDisputeEvidence` | Staff-only evidence of a representment |

## Events

| Publishes (`bank.card.events`) | Consumes |
|---|---|
| `card.issued`, `card.blocked`, `card.unblocked`, `card.controls.changed`, `card.token.created`, `card.token.suspended`, `card.token.active`, `card.token.deleted` | `account.blocked`, `account.unblocked`, `account.closed` |
| `card.authorization.approved`, `card.authorization.declined`, `card.authorization.reversed`, `card.purchase.cleared` | |
| `card.purchase.refunded`, `card.refund.failed`, `card.dispute.opened`, `card.dispute.decided`, `card.dispute.representment_submitted`, `card.dispute.arbitration_started`, `card.dispute.arbitration_decided`, `card.dispute.loss_settled` | |

## Data

`cards`, `card_vault`, `card_tokens`, `authorizations` (with `token_id` when paid by token), `outbox`, `inbox`.

## Partial security controls (HTTP)

`PATCH /v1/cards/{cardID}/controls` and
`PATCH /v1/accounts/{id}/cards/{cardID}/controls` require a customer access token.
The gateway verifies account ownership; a foreign or missing card answers 404.
The service also checks the verified account during the atomic update.

```json
{"frozen":true,"allow_online":false,"allow_international":false,"allow_contactless":true,"monthly_spend_limit_cents":1234}
```

Every field is optional: omitted fields (including JSON null) preserve their current
value. Explicit false and zero are updates. The monthly limit accepts integer
centavos from 0 through 5000000; zero removes it. The existing whole-real
`PUT /monthly-limit` contract is preserved. Invalid changes roll back together.
Concurrent partial updates merge under a card row lock, with the event committed
in the same transaction. Cancelled cards cannot change controls.

Responses retain the existing card fields and add `frozen`, `allow_online`,
`allow_international`, `allow_contactless`, and `monthly_spend_limit_cents`.
Legacy `PUT /controls` replaces the three channel switches while preserving the
freeze and monthly limit. Freeze is independent of lifecycle status; unfreezing
cannot undo an account or fraud block. New and existing cards default to unfrozen.

Authorization applies these controls to both card and wallet-token purchases:
freeze declines with code 62 and reason `card frozen`; disabled online,
international and contactless usage decline with code 57 and their existing
explicit reasons. Exceeding the monthly limit returns code 61, `card monthly limit`.
Monthly usage retains the existing Brasília calendar, authorization reservations,
refund and reversal rules. Purchases already being processed when a preference
changes may complete using the preference snapshot loaded at authorization start.
