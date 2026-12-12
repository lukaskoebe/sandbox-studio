-- A teammate's check-ins continue one thread, as a task's scheduled runs do
-- (docs/teammates.md#check-ins-heartbeats): heartbeat_chat_id is that chat, NULL until the
-- first check-in of a schedule whose thread is "same" ('', the default, also for existing
-- teammates) opens it, and again once the chat is deleted. heartbeat_thread 'new' gives each
-- check-in a chat of its own; heartbeat_quiet makes a check-in that changed nothing quiet.
ALTER TABLE teammates ADD COLUMN heartbeat_chat_id TEXT REFERENCES chats(id) ON DELETE SET NULL;
ALTER TABLE teammates ADD COLUMN heartbeat_thread TEXT NOT NULL DEFAULT '' CHECK (heartbeat_thread IN ('', 'new'));
ALTER TABLE teammates ADD COLUMN heartbeat_quiet INTEGER NOT NULL DEFAULT 0 CHECK (heartbeat_quiet IN (0, 1));

-- teammate_heartbeats is rebuilt as task_runs was (migration 107): a check-in may be queued,
-- waiting in its thread's queue behind the turn that runs there; turn_seq is the turn of its
-- chat it went into, by which quiet is judged per check-in; quiet marks one that changed
-- nothing.
CREATE TABLE teammate_heartbeats_new (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    teammate_id    TEXT NOT NULL,
    at             INTEGER NOT NULL,
    outcome        TEXT NOT NULL CHECK (outcome IN ('started', 'queued', 'skipped')),
    reason         TEXT NOT NULL DEFAULT '',
    chat_id        TEXT REFERENCES chats(id) ON DELETE SET NULL,
    quiet          INTEGER NOT NULL DEFAULT 0,
    turn_seq       INTEGER,
    FOREIGN KEY (environment_id, teammate_id) REFERENCES teammates (environment_id, id) ON DELETE CASCADE
);
INSERT INTO teammate_heartbeats_new (id, environment_id, teammate_id, at, outcome, reason, chat_id)
    SELECT id, environment_id, teammate_id, at, outcome, reason, chat_id FROM teammate_heartbeats;
DROP TABLE teammate_heartbeats;
ALTER TABLE teammate_heartbeats_new RENAME TO teammate_heartbeats;
CREATE INDEX teammate_heartbeats_teammate ON teammate_heartbeats (teammate_id, at);
