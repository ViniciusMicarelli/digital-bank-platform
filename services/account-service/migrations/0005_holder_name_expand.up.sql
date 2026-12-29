-- DB-58 expand phase: encrypted copy of the holder name. The plaintext column
-- stays (NOT NULL) so the preceding binary keeps working during a rolling
-- deploy; stopping the plaintext writes and clearing it is a later contract
-- phase. The document is already encrypted-only (0002, 0003).
ALTER TABLE accounts ADD COLUMN holder_name_enc BYTEA;
