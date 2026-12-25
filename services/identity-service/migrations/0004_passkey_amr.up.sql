-- Persist the method actually used by this refresh family. NULL retains the
-- legacy behavior for pre-migration sessions until they next rotate.
ALTER TABLE refresh_tokens ADD COLUMN amr TEXT[];
