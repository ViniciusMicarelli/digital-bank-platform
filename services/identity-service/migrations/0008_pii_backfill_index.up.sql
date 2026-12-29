-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS credentials_pii_backfill ON credentials (customer_id) WHERE email_enc IS NULL OR email_index IS NULL OR full_name_enc IS NULL;
