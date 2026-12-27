-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS push_jobs_finished ON push_jobs (updated_at) WHERE status <> 'PENDING';
