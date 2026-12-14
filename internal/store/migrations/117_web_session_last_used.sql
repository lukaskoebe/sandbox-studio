-- When a browser session was last used (internal/webauth), at most every 10 minutes, so that
-- Settings can list the sessions by it and fold the ones unused for a week. 0 is never since
-- this column came: the list falls back to when it was made.
ALTER TABLE web_sessions ADD COLUMN last_used_at INTEGER NOT NULL DEFAULT 0;
