ALTER TABLE credentials ADD COLUMN closed BOOLEAN NOT NULL DEFAULT false;
CREATE TABLE inbox (
 consumer TEXT NOT NULL,
 event_id TEXT NOT NULL,
 processed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY (consumer,event_id)
);
