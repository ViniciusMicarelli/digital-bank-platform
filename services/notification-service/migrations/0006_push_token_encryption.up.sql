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
-- finds (EncryptExistingTokens); a later release drops it (see the rollout
-- notes in docs/services/notification-service.md).
ALTER TABLE push_devices ALTER COLUMN token DROP NOT NULL;
-- (The old CHECK on the length of the clear token stays.) A row either still has
-- its clear token or has the ciphertext. token_idx is empty only on a duplicate
-- that was revoked while converting (see EncryptExistingTokens).
ALTER TABLE push_devices ADD CONSTRAINT push_devices_token_stored CHECK (
    token IS NOT NULL OR (token_enc IS NOT NULL AND key_version IS NOT NULL));
-- AES-GCM: 1 version byte + 12 nonce + 16..4096 token + 16 tag.
ALTER TABLE push_devices ADD CONSTRAINT push_devices_token_enc_size CHECK (token_enc IS NULL OR length(token_enc) BETWEEN 45 AND 4125);
ALTER TABLE push_devices ADD CONSTRAINT push_devices_token_idx_size CHECK (token_idx IS NULL OR length(token_idx) = 32);
-- The unique indexes that replace UNIQUE (token) are 0007 and 0008 (built
-- concurrently); the old constraint goes in 0009, after them.

-- last_error holds a short fixed code, never the provider's text (which can
-- carry the token, device data or PII).
UPDATE push_jobs SET last_error = CASE
        WHEN last_error = 'push token is no longer valid' THEN 'invalid_token'
        WHEN last_error LIKE 'gave up:%' THEN 'worker_stopped'
        ELSE 'provider_error' END
    WHERE last_error IS NOT NULL;
ALTER TABLE push_jobs ADD CONSTRAINT push_jobs_last_error_code CHECK (
    last_error IS NULL OR last_error IN ('invalid_token', 'provider_error', 'timeout', 'canceled', 'worker_stopped'));
