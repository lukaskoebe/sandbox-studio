-- Jobs agents start with `studio job start` (docs/agent-cli.md#jobs): long-running programs the
-- guest agent runs apart from the chat's agent. Studio records each so that the chat and the
-- computer's page list them, and so that a job's end reaches its chat across a restart.
CREATE TABLE jobs (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    sandbox_id     TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    -- a JSON array: one shell command line, or a program and its arguments
    command        TEXT NOT NULL,
    dir            TEXT NOT NULL DEFAULT '',
    port           INTEGER NOT NULL DEFAULT 0,
    quiet          INTEGER NOT NULL DEFAULT 0,
    -- the chat and teammate that started it; empty for one started from a terminal
    chat_id        TEXT NOT NULL DEFAULT '',
    teammate_id    TEXT NOT NULL DEFAULT '',
    -- running, exited, stopped, ended
    state          TEXT NOT NULL,
    exit_code      INTEGER NOT NULL DEFAULT 0,
    signal         TEXT NOT NULL DEFAULT '',
    -- user or agent, for a stopped job
    stopped_by     TEXT NOT NULL DEFAULT '',
    -- computer (it stopped) or gone (its guest agent no longer knew it), for an ended job
    end_reason     TEXT NOT NULL DEFAULT '',
    -- where the news of its end went: chat, home, or none for one that tells nobody
    news           TEXT NOT NULL DEFAULT '',
    started_at     INTEGER NOT NULL,
    ended_at       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX jobs_sandbox ON jobs (sandbox_id, state, started_at);
CREATE INDEX jobs_chat ON jobs (chat_id, started_at);
CREATE INDEX jobs_state ON jobs (state);
