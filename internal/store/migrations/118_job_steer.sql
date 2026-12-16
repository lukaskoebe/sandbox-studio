-- A job may have the news of its end go into the turn that runs (`studio job start --steer`)
-- instead of waiting for it to end.
ALTER TABLE jobs ADD COLUMN steer INTEGER NOT NULL DEFAULT 0;
