-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS disputes_case_stage ON disputes (case_stage, created_at);
