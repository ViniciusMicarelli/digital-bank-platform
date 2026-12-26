-- Expand: old columns remain for the startup backfill. New writes leave all
-- legacy phone/address columns empty. No SQL contains a plaintext DEK/KEK.
CREATE TABLE customer_data_keys (
    customer_id TEXT PRIMARY KEY REFERENCES profiles(customer_id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    version BIGINT NOT NULL CHECK (version > 0),
    wrapped_dek BYTEA NOT NULL,
    rotated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE profiles ADD COLUMN phone_enc BYTEA;
ALTER TABLE profiles ADD COLUMN address_enc BYTEA;
ALTER TABLE profiles ADD CONSTRAINT profiles_pii_pair CHECK ((phone_enc IS NULL) = (address_enc IS NULL));
-- Fail closed if an old process tries to reintroduce plaintext after backfill.
ALTER TABLE profiles ADD CONSTRAINT profiles_no_plaintext_pii CHECK (phone_enc IS NULL OR (
 phone='' AND btrim(postal_code)='' AND street='' AND number='' AND complement='' AND district='' AND city='' AND btrim(state)=''));
