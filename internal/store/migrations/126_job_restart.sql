-- restart: when Studio starts a job again (docs/agent-cli.md#restarting): never, on-failure or
-- always. It takes keep's place, whose jobs become on-failure. max_retries bounds the starts in a
-- row, attempt is which of them the run is, and series_id joins a job's runs, so that lists show
-- one. waits says what an ended job that starts again waits for: its computer, or retry_at.
ALTER TABLE jobs ADD COLUMN restart TEXT NOT NULL DEFAULT 'never';
ALTER TABLE jobs ADD COLUMN max_retries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN attempt INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN series_id TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN waits TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN retry_at INTEGER NOT NULL DEFAULT 0;
UPDATE jobs SET restart = 'on-failure', max_retries = 5, series_id = id WHERE keep = 1;
UPDATE jobs SET waits = 'computer' WHERE keep = 1 AND state = 'ended';
ALTER TABLE jobs DROP COLUMN keep;
CREATE INDEX jobs_series ON jobs (series_id);
