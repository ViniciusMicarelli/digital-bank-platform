-- DB-49: Post-chargeback representment, arbitration, evidence, durable idempotency
-- and bank-loss settlement tracking (Policy 2).

ALTER TABLE disputes
    ADD COLUMN case_stage            TEXT NOT NULL DEFAULT ''
        CHECK (case_stage IN ('', 'CHARGEBACK_DECIDED', 'REPRESENTMENT', 'ARBITRATION', 'FINAL')),
    ADD COLUMN final_outcome         TEXT NOT NULL DEFAULT ''
        CHECK (final_outcome IN ('', 'WON', 'LOST')),
    ADD COLUMN representment_by      TEXT NOT NULL DEFAULT '',
    ADD COLUMN representment_reason  TEXT NOT NULL DEFAULT '',
    ADD COLUMN representment_at      TIMESTAMPTZ,
    ADD COLUMN arbitration_by        TEXT NOT NULL DEFAULT '',
    ADD COLUMN arbitration_reason    TEXT NOT NULL DEFAULT '',
    ADD COLUMN arbitrated_at         TIMESTAMPTZ,
    ADD COLUMN final_decided_by      TEXT NOT NULL DEFAULT '',
    ADD COLUMN final_decision_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN final_decided_at      TIMESTAMPTZ,
    ADD COLUMN version               BIGINT NOT NULL DEFAULT 1;

-- Replace the open-only uniqueness invariant so post-chargeback active stages
-- also prevent competing disputes on the same authorization.
DROP INDEX IF EXISTS disputes_one_open;
CREATE UNIQUE INDEX disputes_one_active ON disputes (authorization_id)
    WHERE status = 'OPEN' OR case_stage IN ('CHARGEBACK_DECIDED', 'REPRESENTMENT', 'ARBITRATION');
CREATE INDEX disputes_case_stage ON disputes (case_stage, created_at);

CREATE TABLE dispute_evidence (
    id          UUID PRIMARY KEY,
    dispute_id  UUID        NOT NULL REFERENCES disputes (id),
    account_id  UUID        NOT NULL,
    seq         INT         NOT NULL,
    filename    TEXT        NOT NULL,
    mime_type   TEXT        NOT NULL CHECK (mime_type IN ('application/pdf', 'image/png', 'image/jpeg')),
    size_bytes  BIGINT      NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 1048576),
    sha256      TEXT        NOT NULL,
    content     BYTEA       NOT NULL,
    uploaded_by TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX dispute_evidence_dispute ON dispute_evidence (dispute_id, created_at, id);

CREATE TABLE dispute_operations (
    caller_id       TEXT        NOT NULL,
    operation       TEXT        NOT NULL,
    idempotency_key TEXT        NOT NULL,
    dispute_id      UUID        NOT NULL REFERENCES disputes (id),
    fingerprint     TEXT        NOT NULL,
    response_pb     BYTEA       NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (caller_id, operation, idempotency_key)
);

CREATE TABLE dispute_settlements (
    id               UUID PRIMARY KEY,
    dispute_id       UUID        NOT NULL UNIQUE REFERENCES disputes (id),
    authorization_id UUID        NOT NULL REFERENCES authorizations (id),
    amount           BIGINT      NOT NULL CHECK (amount >= 0),
    status           TEXT        NOT NULL CHECK (status IN ('PENDING', 'COMPLETED')),
    ledger_entry_id  TEXT        NOT NULL DEFAULT '',
    failure_reason   TEXT        NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX dispute_settlements_pending ON dispute_settlements (updated_at) WHERE status = 'PENDING';
