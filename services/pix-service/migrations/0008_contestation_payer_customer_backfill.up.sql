-- Contestations opened before 0007 have no payer_customer_id, so the monthly
-- limit saw only the account they were opened from. Fill it in.
--
-- Each service owns its database (ADR-0003): this migration cannot join the
-- account-service tables. It copies the customer from the contestations of the
-- same payer account that already know it (every account has one customer
-- forever), in one statement. Rows whose account has no known customer yet are
-- resolved at startup by the service through account-service
-- (Service.BackfillContestationCustomers), paginated and in small batches;
-- until then the monthly count falls back to the account for them.
UPDATE pix_contestations c
   SET payer_customer_id = k.customer_id
  FROM (SELECT DISTINCT ON (payer_account_id) payer_account_id, payer_customer_id AS customer_id
          FROM pix_contestations
         WHERE payer_customer_id IS NOT NULL
         ORDER BY payer_account_id, created_at, id) k
 WHERE c.payer_customer_id IS NULL AND c.payer_account_id = k.payer_account_id;

-- The backlog gauges look only at parked or blocked rows, a handful among all
-- contestations; the startup backfill looks only at rows with no customer.
CREATE INDEX IF NOT EXISTS pix_contestations_backlog_idx
    ON pix_contestations (analysis_deadline_at)
 WHERE manual_review_at IS NOT NULL OR status = 'BLOCKED';
CREATE INDEX IF NOT EXISTS pix_contestations_no_customer_idx
    ON pix_contestations (payer_account_id)
 WHERE payer_customer_id IS NULL;
