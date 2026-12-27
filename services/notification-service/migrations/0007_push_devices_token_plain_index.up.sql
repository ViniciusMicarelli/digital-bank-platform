-- migrate:no-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS push_devices_token_plain ON push_devices (token) WHERE token IS NOT NULL;
