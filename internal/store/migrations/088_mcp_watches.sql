-- Watches Studio runs for agents: a read tool of an MCP server called every so often on the
-- host, until its answer changes or a jq condition holds, which wakes the chat that started it
-- (docs/design/mcp-scripting.md#watches). They live here so a restart resumes them.
CREATE TABLE mcp_watches (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    sandbox_id     TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    mcp_id         TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    tool           TEXT NOT NULL,
    arguments      TEXT NOT NULL DEFAULT '{}',
    every_s        INTEGER NOT NULL,
    -- how long it watches, from when it starts: a watch whose card waits starts on Allow
    for_s          INTEGER NOT NULL DEFAULT 0,
    ends_at        INTEGER NOT NULL,
    select_expr    TEXT NOT NULL DEFAULT '',
    until_expr     TEXT NOT NULL DEFAULT '',
    note           TEXT NOT NULL DEFAULT '',
    chat_id        TEXT NOT NULL DEFAULT '',
    -- pending (its card waits), active, fired, expired, stopped, failed
    state          TEXT NOT NULL,
    approval_id    TEXT NOT NULL DEFAULT '',
    baseline       TEXT NOT NULL DEFAULT '',
    calls          INTEGER NOT NULL DEFAULT 0,
    errors         INTEGER NOT NULL DEFAULT 0,
    last_error     TEXT NOT NULL DEFAULT '',
    last_at        INTEGER NOT NULL DEFAULT 0,
    next_at        INTEGER NOT NULL DEFAULT 0,
    result         TEXT NOT NULL DEFAULT '',
    reason         TEXT NOT NULL DEFAULT '',
    -- why it ended, for the user's words: stopped-user, stopped-agent, scripting-off,
    -- server-off, unassigned, deleted, tool-off, tool-review, tool-changed, tool-gone,
    -- not-read, refused, dismissed, unanswered, time, errors
    cause          TEXT NOT NULL DEFAULT '',
    -- where a fired or failed watch's news went: wait (the --wait command), chat, home
    delivered      TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    ended_at       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX mcp_watches_due ON mcp_watches (state, next_at);
CREATE INDEX mcp_watches_sandbox ON mcp_watches (sandbox_id, state);
CREATE INDEX mcp_watches_started ON mcp_watches (sandbox_id, created_at);
CREATE INDEX mcp_watches_mcp ON mcp_watches (mcp_id, state);
