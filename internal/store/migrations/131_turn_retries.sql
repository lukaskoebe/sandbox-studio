-- Turns nobody is behind (a scheduled run, a check-in, a reminder, a job's news) whose model was at
-- a limit or down: when Studio tries each again (docs/design/scheduled-tasks.md#tried-again).
CREATE TABLE turn_retries (
    chat_id        TEXT PRIMARY KEY REFERENCES chats(id) ON DELETE CASCADE,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    turn_seq       INTEGER NOT NULL,        -- the turn that failed last
    tries          INTEGER NOT NULL,        -- how often it was tried again, this one included
    due_at         INTEGER NOT NULL         -- 0 while the try runs
);
