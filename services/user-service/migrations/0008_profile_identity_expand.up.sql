-- Expand only: retain plaintext identity for the preceding binary. The contract
-- phase must remove these copies before claiming crypto-shredding of identity.
ALTER TABLE profiles ADD COLUMN identity_enc BYTEA;

-- Pre-DB-58 writers do not know identity_enc. Invalidate the encrypted copy
-- when such a writer changes identity or reencrypts CPF (including rotation),
-- so dual reads cannot serve stale identity. New writers update both copies in the same statement.
CREATE FUNCTION invalidate_legacy_profile_identity() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.full_name IS DISTINCT FROM OLD.full_name OR
        NEW.birth_date IS DISTINCT FROM OLD.birth_date OR
        NEW.cpf_enc IS DISTINCT FROM OLD.cpf_enc) AND
       NEW.identity_enc IS NOT DISTINCT FROM OLD.identity_enc THEN
        NEW.identity_enc := NULL;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER profiles_identity_legacy_write
BEFORE UPDATE ON profiles FOR EACH ROW
EXECUTE FUNCTION invalidate_legacy_profile_identity();
