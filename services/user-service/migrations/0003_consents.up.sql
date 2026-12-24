-- Simulated data-sharing consents (DB-48). Not Open Finance Brasil: the apps
-- below are fictitious.

-- The catalogue of fictitious apps and the scopes each may ask for.
CREATE TABLE consent_apps (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT NOT NULL,
    scopes      TEXT[] NOT NULL,
    active      BOOLEAN NOT NULL DEFAULT true,
    CHECK (scopes <@ ARRAY['BALANCE', 'STATEMENT', 'CARDS_MASKED']::text[])
);

INSERT INTO consent_apps (id, name, description, scopes) VALUES
    ('app-poupamais', 'PoupaMais', 'Controle de metas de economia (simulado)', ARRAY['BALANCE', 'STATEMENT']),
    ('app-contasclaras', 'ContasClaras', 'Organizador de gastos e cartões (simulado)', ARRAY['BALANCE', 'STATEMENT', 'CARDS_MASKED']);

-- A consent. Only the SHA-256 of the token is stored; the token itself is
-- derived from the id with a key, so a replayed request can return it again.
CREATE TABLE consents (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id  TEXT NOT NULL,
    app_id       TEXT NOT NULL REFERENCES consent_apps (id),
    account_id   TEXT NOT NULL,
    scopes       TEXT[] NOT NULL,
    status       TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'REVOKED', 'EXPIRED')),
    token_hash   BYTEA NOT NULL UNIQUE,
    created_at   TIMESTAMPTZ NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    revoked_at   TIMESTAMPTZ,
    -- Last ACCESS event already counted in a notification.
    notified_seq BIGINT NOT NULL DEFAULT 0,
    -- The term is at most 90 days (also enforced by the service).
    CHECK (expires_at > created_at AND expires_at <= created_at + interval '90 days'),
    CHECK (cardinality(scopes) BETWEEN 1 AND 3)
);
CREATE INDEX consents_customer ON consents (customer_id, created_at DESC);
CREATE INDEX consents_expiring ON consents (expires_at) WHERE status = 'ACTIVE';

-- The per-consent audit trail, a hash chain: each event seals the previous one.
CREATE TABLE consent_events (
    consent_id UUID NOT NULL REFERENCES consents (id),
    seq        BIGINT NOT NULL,
    action     TEXT NOT NULL CHECK (action IN ('GRANTED', 'ACCESS', 'REVOKED', 'EXPIRED')),
    scope      TEXT NOT NULL DEFAULT '',
    at         TIMESTAMPTZ NOT NULL,
    prev_hash  TEXT NOT NULL,
    hash       TEXT NOT NULL,
    PRIMARY KEY (consent_id, seq)
);

-- Idempotency keys of POST /v1/consents and .../revoke (ADR-0016).
CREATE TABLE consent_requests (
    customer_id     TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    fingerprint     TEXT NOT NULL,
    consent_id      UUID NOT NULL REFERENCES consents (id),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (customer_id, idempotency_key)
);
CREATE INDEX consent_requests_created ON consent_requests (created_at);
