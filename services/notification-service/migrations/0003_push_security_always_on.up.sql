-- The "security" group (blocks, new device) can no longer be switched off.
UPDATE push_category_preferences SET security = true WHERE NOT security;
ALTER TABLE push_category_preferences ADD CONSTRAINT push_security_always_on CHECK (security);
