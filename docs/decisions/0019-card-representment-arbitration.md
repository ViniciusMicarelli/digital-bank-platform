# ADR-0019: Card representment and arbitration (the bank absorbs the loss)

- **Status:** Accepted
- **Date:** 2026-12-27

## Context

Phase 24 lets an analyst accept a card dispute: the customer is refunded at once (`card-clearing` to the account, or to the invoice for credit). In a real card scheme the merchant can then *re-present* the charge with a reason, and the case can go to the scheme's *arbitration*, whose decision is final. The backend (DB-49, ADR-less until now, see [card-representment](../api/card-representment.md)) models this as a `case_stage` on the dispute: `CHARGEBACK_DECIDED → REPRESENTMENT → ARBITRATION → FINAL`, with a `FinalOutcome` of `WON` or `LOST` seen from the customer's side.

The open question was money: what happens to a refund the customer already holds when the final decision goes against the dispute. The CTO chose, in DB-49, the policy below. Phase 47 completes the feature around it: customer notifications, the status on the customer's screens and the back-office steps.

## Decision

1. **The customer's refund is final and is never recalled.** A re-presentation or a lost arbitration does not take money from the customer's account or invoice. That would need rules for an empty balance, a blocked or closed account, and a paid, closed or financed invoice, and a negative balance is not acceptable for a simulated bank.
2. **On a final `LOST`, the bank absorbs the loss exactly once.** The card service stores a durable settlement (`dispute_settlements`, `PENDING`) in the same transaction as the decision, then posts one balanced ledger entry through `LedgerService.PostEntry`: debit `card-dispute-loss`, credit `card-clearing`, idempotency key `card-dispute-loss:<settlement id>`. The recovery worker retries the same key after an outage; the ledger answers a repeated key with the original entry. A refund that had `FAILED` posts nothing and its reservation is released. A final `WON` posts nothing: the original refund already paid the customer.
3. **Every step is a staff command with an `Idempotency-Key`.** `representment`, `arbitration` and `arbitration/decide` store the caller, operation, key and a fingerprint of the body. The same key and body returns the stored answer; the same key with another body is `409 IDEMPOTENCY_CONFLICT`. Another key on a case that has moved on is refused by the stage check, not applied again.
4. **Segregation of duties instead of a value threshold.** The final analyst must differ from the one who accepted the dispute, the one who recorded the representment and the one who escalated it to arbitration (`SEGREGATION_OF_DUTIES`). Disputes had no four-eyes approval flow before this change, and the credit of a dispute is not new money to decide, so no value-based approval was added; the rule is enforced in the application, not only in the UI. The final decision is audited with the account (`DISPUTE_REPRESENTMENT`, `DISPUTE_ARBITRATION_START`, `DISPUTE_ARBITRATION_WON`, `DISPUTE_ARBITRATION_LOST`), written before the action and failing closed.
5. **The customer is told in Portuguese at each step.** The card service adds `case_stage` and `final_outcome` to its dispute events; notification-service turns `card.dispute.representment_submitted`, `card.dispute.arbitration_started` and `card.dispute.arbitration_decided` into notifications that say the money stays with the customer. `card.dispute.loss_settled` is internal and produces none.
6. **Customer screens read the stage.** `@bank/core` has one function, `disputeProgress`, that turns status, stage and outcome into a badge tone, a label and one sentence; the web and mobile purchase lists and the back office use it. The back-office queue shows open disputes and accepted ones still moving, with the next step as a button that carries a stable `Idempotency-Key`.

## Alternatives Considered

- **Recall the refund on a lost arbitration (reverse the provisional credit).** Closest to a real chargeback reversal, but it needs a compensating entry that can fail (insufficient funds, blocked or closed account, an invoice already paid) and a recovery story for each. Rejected by the CTO in DB-49 as unsafe for this scope.
- **Defer the refund until the final decision.** Changes the Phase 24 promise that an accepted dispute pays at once and needs a migration for disputes already settled. Rejected.
- **Value-based four-eyes (as for limits, manual credits and Pix contestation).** The money of a dispute is already paid when the case enters representment; a second approver on the later steps would not guard it. Segregation of duties on the final decision does.

## Consequences

- Customers never see money leave because of a re-presentation; the bank's loss account grows when arbitration goes against the dispute, and a ledger trial balance still sums to zero.
- A re-presentation or arbitration is simulated staff input: there is no real network or merchant, and evidence upload is staff-only (JSON or multipart on the API; the web UI sends the reason only).
- The Phase 24 accepted dispute stays in `CHARGEBACK_DECIDED` until staff act, so the back-office queue shows those only when asked for ("Ver aceitas").
- The number of simulated network rules is small on purpose: no deadlines or fees for representment and arbitration.
