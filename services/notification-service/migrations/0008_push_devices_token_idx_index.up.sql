-- migrate:no-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS push_devices_token_idx ON push_devices (token_idx) WHERE token_idx IS NOT NULL;
