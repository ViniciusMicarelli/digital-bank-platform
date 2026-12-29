-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS accounts_holder_name_backfill ON accounts (id) WHERE holder_name_enc IS NULL;
