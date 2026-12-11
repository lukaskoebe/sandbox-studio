-- The model a teammate's check-ins start on, one it offers; empty for its default.
ALTER TABLE teammates ADD COLUMN heartbeat_model TEXT NOT NULL DEFAULT '';
