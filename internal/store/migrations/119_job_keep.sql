-- keep: the job starts again with its computer (docs/agent-cli.md#jobs). One that ended with its
-- computer and still has it waits for that; it's cleared once the job started again or was stopped.
ALTER TABLE jobs ADD COLUMN keep INTEGER NOT NULL DEFAULT 0;
