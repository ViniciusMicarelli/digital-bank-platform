-- DB-58 expand phase: encrypted copies of the e-mail and the name, plus a keyed
-- blind index of the e-mail so login lookup and uniqueness do not need the
-- plaintext. The plaintext columns stay (and stay UNIQUE/NOT NULL) so the
-- preceding binary keeps working during a rolling deploy; stopping the plaintext
-- writes and clearing them is a later contract phase.
ALTER TABLE credentials
    ADD COLUMN email_enc     BYTEA,
    ADD COLUMN email_index   BYTEA,
    ADD COLUMN full_name_enc BYTEA;
