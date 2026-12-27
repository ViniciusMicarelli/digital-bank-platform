-- DB-57. Device tokens are encrypted at rest (envelope: a data key wrapped by
-- a key-encryption key from KMS / the environment) and searched through a
-- keyed hash (blind index), so a database dump does not hold usable tokens.
CREATE TABLE push_data_keys (
    version     INT         PRIMARY KEY CHECK (version > 0),
    wrapped     BYTEA       NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE push_devices
    ADD COLUMN token_enc   BYTEA,
    ADD COLUMN token_idx   BYTEA,
    ADD COLUMN key_version INT REFERENCES push_data_keys (version);

-- The plaintext column stays only until the service re-encrypts the rows it
-- finds at startup (EncryptExistingTokens); a later migration drops it.
ALTER TABLE push_devices ALTER COLUMN token DROP NOT NULL;
ALTER TABLE push_devices DROP CONSTRAINT IF EXISTS push_devices_token_check;
ALTER TABLE push_devices DROP CONSTRAINT push_devices_token_key;
CREATE UNIQUE INDEX push_devices_token_plain ON push_devices (token) WHERE token IS NOT NULL;
CREATE UNIQUE INDEX push_devices_token_idx ON push_devices (token_idx) WHERE token_idx IS NOT NULL;
ALTER TABLE push_devices ADD CONSTRAINT push_devices_token_stored CHECK (
    token IS NOT NULL OR (token_enc IS NOT NULL AND token_idx IS NOT NULL AND key_version IS NOT NULL));

-- last_error holds a short fixed code, never the provider's text (which can
-- carry the token, device data or PII).
UPDATE push_jobs SET last_error = CASE
        WHEN last_error = 'push token is no longer valid' THEN 'invalid_token'
        WHEN last_error LIKE 'gave up:%' THEN 'worker_stopped'
        ELSE 'provider_error' END
    WHERE last_error IS NOT NULL;
ALTER TABLE push_jobs ADD CONSTRAINT push_jobs_last_error_code CHECK (
    last_error IS NULL OR last_error IN ('invalid_token', 'provider_error', 'timeout', 'canceled', 'worker_stopped'));
