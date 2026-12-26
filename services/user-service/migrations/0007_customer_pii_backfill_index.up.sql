-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS profiles_pii_backfill ON profiles(customer_id) WHERE phone_enc IS NULL;
