-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS push_devices_revoked ON push_devices (revoked_at) WHERE revoked_at IS NOT NULL;
