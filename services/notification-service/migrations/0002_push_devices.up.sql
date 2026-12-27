-- Phones that receive push notifications. user_id is the customer (token
-- subject). The token is UNIQUE: one physical app install belongs to one
-- customer at a time; registering it again returns the same row.
CREATE TABLE push_devices (
    id          UUID        PRIMARY KEY,
    user_id     TEXT        NOT NULL,
    platform    TEXT        NOT NULL CHECK (platform IN ('ios', 'android')),
    token       TEXT        NOT NULL CHECK (length(token) BETWEEN 16 AND 4096),
    -- Login ("sid") the app registered with: signing out of it revokes the token.
    session_id  TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at  TIMESTAMPTZ,
    CONSTRAINT push_devices_token_key UNIQUE (token)
);
CREATE INDEX push_devices_active ON push_devices (user_id) WHERE revoked_at IS NULL;
CREATE INDEX push_devices_session ON push_devices (user_id, session_id) WHERE revoked_at IS NULL;

-- Which groups of notifications may be pushed. A missing row means all on.
CREATE TABLE push_category_preferences (
    customer_id   TEXT        PRIMARY KEY,
    transactions  BOOLEAN     NOT NULL DEFAULT true,
    security      BOOLEAN     NOT NULL DEFAULT true,
    billing       BOOLEAN     NOT NULL DEFAULT true,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One push to one device, enqueued in the transaction that saves the
-- notification and sent after the commit, with retries and backoff.
CREATE TABLE push_jobs (
    id               UUID        PRIMARY KEY,
    notification_id  UUID        NOT NULL REFERENCES notifications (id),
    device_id        UUID        NOT NULL REFERENCES push_devices (id),
    status           TEXT        NOT NULL DEFAULT 'PENDING'
                     CHECK (status IN ('PENDING', 'SENT', 'FAILED', 'REVOKED', 'CANCELLED')),
    attempts         INT         NOT NULL DEFAULT 0,
    next_attempt_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_error       TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (notification_id, device_id)
);
CREATE INDEX push_jobs_due ON push_jobs (next_attempt_at) WHERE status = 'PENDING';
CREATE INDEX push_jobs_device ON push_jobs (device_id) WHERE status = 'PENDING';
