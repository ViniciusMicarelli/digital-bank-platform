-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS profiles_identity_backfill ON profiles(customer_id) WHERE identity_enc IS NULL;
