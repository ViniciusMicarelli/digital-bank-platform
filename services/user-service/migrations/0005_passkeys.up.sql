-- Ceremonies are server-side, shared across replicas, consumed before validation.
CREATE TABLE staff_passkey_challenges (
 id UUID PRIMARY KEY,
 analyst_id TEXT NOT NULL,
 kind TEXT NOT NULL CHECK (kind IN ('REGISTER','LOGIN')),
 session JSONB NOT NULL,
 expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX staff_passkey_challenges_expiry ON staff_passkey_challenges(expires_at);
CREATE TABLE staff_passkeys (
 id TEXT PRIMARY KEY,
 analyst_id TEXT NOT NULL,
 credential JSONB NOT NULL,
 created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX staff_passkeys_analyst ON staff_passkeys(analyst_id);
-- No public key, assertion, challenge or personal data in the trail.
CREATE TABLE staff_passkey_audit (
 seq BIGSERIAL PRIMARY KEY,
 analyst_id TEXT NOT NULL,
 credential_id TEXT NOT NULL,
 action TEXT NOT NULL CHECK (action IN ('REGISTERED','REMOVED','LOGIN_VERIFIED')),
 at TIMESTAMPTZ NOT NULL
);
