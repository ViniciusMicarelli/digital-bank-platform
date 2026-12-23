-- Contestation hardening (simulated MED).
--
-- payer_customer_id: the monthly limit counts the customer, not each of their
-- accounts. attempts / last_attempt_at: a contestation whose effect keeps
-- failing backs off instead of crowding out the others in the recovery scan.
-- manual_review_*: a step that can never succeed (the transaction it points to
-- is in a state the decision cannot use) is parked for a person, not retried
-- forever; the row stays in its *_ING state, so the Pix stays locked.
ALTER TABLE pix_contestations
    ADD COLUMN payer_customer_id    UUID,
    ADD COLUMN attempts             INT         NOT NULL DEFAULT 0,
    ADD COLUMN last_attempt_at      TIMESTAMPTZ,
    ADD COLUMN manual_review_at     TIMESTAMPTZ,
    ADD COLUMN manual_review_reason TEXT        NOT NULL DEFAULT '';

CREATE INDEX pix_contestations_customer ON pix_contestations (payer_customer_id, created_at DESC)
    WHERE payer_customer_id IS NOT NULL;
CREATE INDEX pix_contestations_transfer ON pix_contestations (transfer_id, status);
