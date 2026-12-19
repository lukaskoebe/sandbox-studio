-- Working on its own, per teammate (docs/teammates.md#on-its-own). '' is off, suggests lets the
-- agent propose its next step, acts lets it start one. own_turns is how many such turns a day.
ALTER TABLE teammates ADD COLUMN on_its_own TEXT NOT NULL DEFAULT '';
ALTER TABLE teammates ADD COLUMN own_turns INTEGER NOT NULL DEFAULT 6;

-- 1 for a turn nobody started: a scheduled run, a reminder, a job's news, a step the agent set
-- itself. A message of the user's sent into it makes it 0 (docs/approvals.md#nobody-to-ask).
ALTER TABLE chat_turns ADD COLUMN alone INTEGER NOT NULL DEFAULT 0;

-- 1 for a request refused at once while its teammate worked on its own: it waits for the user
-- without a notification, and Home shows a teammate's as one line.
ALTER TABLE approvals ADD COLUMN alone INTEGER NOT NULL DEFAULT 0;

-- The next steps agents set with `studio next`: queued until the running turn ends, or proposed
-- on a card, at most one of a chat's live at once.
CREATE TABLE chat_next_steps (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    teammate_id    TEXT NOT NULL,
    sandbox_id     TEXT NOT NULL,
    chat_id        TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    title          TEXT NOT NULL,
    brief          TEXT NOT NULL DEFAULT '',
    state          TEXT NOT NULL, -- store.Step*
    own            INTEGER NOT NULL DEFAULT 0, -- started without the user
    reason         TEXT NOT NULL DEFAULT '',   -- why it is a card, or why it ended
    approval_id    TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    ended_at       INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX chat_next_steps_live ON chat_next_steps (chat_id) WHERE state IN ('queued', 'proposed');
CREATE INDEX chat_next_steps_chat ON chat_next_steps (chat_id, created_at);
