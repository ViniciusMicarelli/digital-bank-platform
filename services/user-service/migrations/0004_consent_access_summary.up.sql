-- Constant-cost access metadata for consent reads; audit events stay intact.
ALTER TABLE consents ADD COLUMN last_access_at TIMESTAMPTZ;
ALTER TABLE consents ADD COLUMN access_count BIGINT NOT NULL DEFAULT 0 CHECK (access_count >= 0);

-- One-time backfill for installations that already ran 0003.
UPDATE consents c SET last_access_at = e.last_at, access_count = e.n
FROM (SELECT consent_id, max(at) AS last_at, count(*) AS n
      FROM consent_events WHERE action = 'ACCESS' GROUP BY consent_id) e
WHERE c.id = e.consent_id;
