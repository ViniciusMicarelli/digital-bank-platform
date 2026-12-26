-- Keep the original request identity so paid/expired charge retries can be
-- checked before decoding or contacting the dynamic payload endpoint.
ALTER TABLE pix_transfers ADD COLUMN qr_request_hash TEXT NOT NULL DEFAULT ''
    CHECK (qr_request_hash = '' OR qr_request_hash ~ '^[0-9a-f]{64}$');
