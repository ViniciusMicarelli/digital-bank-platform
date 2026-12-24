-- Fraud contestation of a sent Pix (simulated MED, not the BCB's real
-- mechanism). The row is the intent: it is written before any money moves, and
-- the *_ING states are decisions waiting for their side effects (a recovery
-- worker finishes them), so a crash never leaves a block without an owner.
CREATE TABLE pix_contestations (
    id                    UUID PRIMARY KEY,
    idempotency_key       TEXT        NOT NULL UNIQUE,
    fingerprint           BYTEA       NOT NULL,
    transfer_id           UUID        NOT NULL REFERENCES pix_transfers (id),
    end_to_end_id         TEXT        NOT NULL,
    payer_account_id      UUID        NOT NULL,
    receiver_account_id   UUID,               -- NULL: receiver at another bank (simulated)
    incoming_transfer_id  UUID        REFERENCES pix_transfers (id),
    amount                BIGINT      NOT NULL CHECK (amount > 0),
    reason                TEXT        NOT NULL CHECK (reason IN ('SCAM', 'ACCOUNT_TAKEOVER')),
    description           TEXT        NOT NULL DEFAULT '',
    status                TEXT        NOT NULL CHECK (status IN (
                              'REQUESTED', 'BLOCKED', 'ACCEPTING', 'REJECTING', 'EXPIRING',
                              'RETURNED', 'REJECTED', 'EXPIRED', 'NOT_RECOVERABLE')),
    -- Room reserved on the receiver's incoming Pix for the block (what a
    -- manual refund could otherwise spend); given back once the block is known.
    reserved_amount       BIGINT      NOT NULL DEFAULT 0 CHECK (reserved_amount >= 0),
    blocked_amount        BIGINT      NOT NULL DEFAULT 0,
    unrecoverable_amount  BIGINT      NOT NULL DEFAULT 0,
    returned_amount       BIGINT      NOT NULL DEFAULT 0,
    block_transaction_id  UUID,
    return_transfer_id    UUID,
    analysis_deadline_at  TIMESTAMPTZ,
    decision              TEXT        NOT NULL DEFAULT '' CHECK (decision IN ('', 'ACCEPT', 'REJECT', 'EXPIRE')),
    decision_reason       TEXT        NOT NULL DEFAULT '',
    decided_by            TEXT        NOT NULL DEFAULT '',
    approved_by           TEXT        NOT NULL DEFAULT '',
    decided_at            TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT contestation_blocked_within_amount CHECK (
        blocked_amount >= 0 AND unrecoverable_amount >= 0 AND blocked_amount <= amount
        AND (status IN ('REQUESTED') OR blocked_amount + unrecoverable_amount = amount)),
    -- What goes back to the payer is exactly what was blocked, and only on ACCEPT.
    CONSTRAINT contestation_return_within_block CHECK (
        returned_amount = 0 OR (status = 'RETURNED' AND returned_amount = blocked_amount)),
    CONSTRAINT contestation_four_eyes CHECK (decided_by = '' OR approved_by <> decided_by)
);

-- At most one active contestation per Pix. A rejected or expired one is over
-- and may be followed by another (the monthly limit bounds retries); one that
-- returned money, or found nothing to block, is final.
CREATE UNIQUE INDEX pix_contestations_one_active ON pix_contestations (transfer_id)
    WHERE status NOT IN ('REJECTED', 'EXPIRED');
CREATE INDEX pix_contestations_payer ON pix_contestations (payer_account_id, created_at DESC);
CREATE INDEX pix_contestations_receiver ON pix_contestations (receiver_account_id, created_at DESC)
    WHERE receiver_account_id IS NOT NULL;
CREATE INDEX pix_contestations_open ON pix_contestations (status, updated_at)
    WHERE status IN ('REQUESTED', 'BLOCKED', 'ACCEPTING', 'REJECTING', 'EXPIRING');
