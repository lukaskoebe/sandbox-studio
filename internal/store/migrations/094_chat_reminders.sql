-- Reminders an agent sets for itself with `studio remind`: Studio writes the note into the
-- same chat once, at its time (docs/design/scheduled-tasks.md#reminders). A chat has one
-- pending reminder at most; a chat deleted takes its reminders with it.
CREATE TABLE chat_reminders (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    sandbox_id     TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    chat_id        TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    note           TEXT NOT NULL,
    created_at     INTEGER NOT NULL,
    due_at         INTEGER NOT NULL,
    -- pending, sent, cancelled (by the user or the agent, or replaced), dropped (the chat went
    -- to the terminal), failed (Studio couldn't write into the chat)
    state          TEXT NOT NULL DEFAULT 'pending'
                   CHECK (state IN ('pending', 'sent', 'cancelled', 'dropped', 'failed')),
    -- why it ended, or why a pending one waits past its time
    reason         TEXT NOT NULL DEFAULT '',
    ended_at       INTEGER NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX chat_reminders_pending ON chat_reminders (chat_id) WHERE state = 'pending';
CREATE INDEX chat_reminders_due ON chat_reminders (due_at) WHERE state = 'pending';
CREATE INDEX chat_reminders_environment ON chat_reminders (environment_id, created_at);
