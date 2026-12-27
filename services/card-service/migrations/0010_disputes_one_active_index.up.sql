-- migrate:no-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS disputes_one_active ON disputes (authorization_id) WHERE status = 'OPEN' OR case_stage IN ('CHARGEBACK_DECIDED', 'REPRESENTMENT', 'ARBITRATION');
