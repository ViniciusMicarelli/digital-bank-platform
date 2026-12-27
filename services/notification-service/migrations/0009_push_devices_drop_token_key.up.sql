-- The clear-token uniqueness now lives in push_devices_token_plain (0007) and the
-- ciphertext one in push_devices_token_idx (0008), so the old constraint can go.
ALTER TABLE push_devices DROP CONSTRAINT IF EXISTS push_devices_token_key;
