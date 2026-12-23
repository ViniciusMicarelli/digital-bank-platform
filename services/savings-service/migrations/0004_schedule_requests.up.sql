-- Idempotency of SetSchedule (ADR-0016): the key of a request and the SHA-256 fingerprint of its body, per box.
-- The key is claimed in the same transaction as the schedule change, under the box lock.
CREATE TABLE schedule_requests (
    box_id          UUID        NOT NULL REFERENCES boxes (id),
    idempotency_key TEXT        NOT NULL,
    fingerprint     TEXT        NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (box_id, idempotency_key)
);
-- For a future clean-up by age (keys are kept forever for now, ADR-0016).
CREATE INDEX schedule_requests_created_at ON schedule_requests (created_at);
