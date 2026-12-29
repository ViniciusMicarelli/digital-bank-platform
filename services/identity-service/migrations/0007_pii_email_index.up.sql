-- migrate:no-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS credentials_email_index_key ON credentials (email_index) WHERE email_index IS NOT NULL;
