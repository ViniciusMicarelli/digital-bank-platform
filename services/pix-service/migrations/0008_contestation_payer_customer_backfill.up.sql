-- Contestations opened before 0007 have no payer_customer_id, so the monthly
-- limit saw only the account they were opened from. Fill it in.
--
-- Each service owns its database (ADR-0003): this migration cannot join the
-- account-service tables. It copies the customer from the contestations of the
-- same payer account that already know it (every account has one customer
-- forever), in batches so a large table never holds its locks for long. Rows
-- whose account has no known customer yet are resolved at startup by the
-- service through account-service (Service.BackfillContestationCustomers);
-- until then the monthly count falls back to the account for them.
DO $$
DECLARE
    moved INT;
BEGIN
    LOOP
        WITH batch AS (
            SELECT c.id, k.customer_id
              FROM pix_contestations c
              JOIN (SELECT DISTINCT ON (payer_account_id) payer_account_id, payer_customer_id AS customer_id
                      FROM pix_contestations
                     WHERE payer_customer_id IS NOT NULL
                     ORDER BY payer_account_id, created_at, id) k USING (payer_account_id)
             WHERE c.payer_customer_id IS NULL
             LIMIT 1000
               FOR UPDATE OF c SKIP LOCKED)
        UPDATE pix_contestations c SET payer_customer_id = batch.customer_id
          FROM batch WHERE c.id = batch.id;
        GET DIAGNOSTICS moved = ROW_COUNT;
        EXIT WHEN moved = 0;
    END LOOP;
END $$;
