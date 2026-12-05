-- MCP servers that Studio owns (docs/mcp.md). Studio serves each at
-- https://mcp.studio.internal/<slug> to the computers it is assigned to, and is the MCP client
-- towards the server itself.
CREATE TABLE mcp_servers (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    slug           TEXT NOT NULL,
    title          TEXT NOT NULL,
    source         TEXT NOT NULL,            -- custom, later template or registry
    server_json    TEXT NOT NULL,            -- the server.json it was set up from
    target         TEXT NOT NULL,            -- remote:<index into remotes>
    field_values   TEXT NOT NULL DEFAULT '{}', -- the non-secret fields, by name
    auth           TEXT NOT NULL DEFAULT 'none', -- none or header
    secret_mode    TEXT NOT NULL DEFAULT 'value',
    assign_all     INTEGER NOT NULL DEFAULT 1, -- every agent and plain computer, present and future
    status         TEXT NOT NULL DEFAULT 'ready', -- ready, failed, needs-login or off
    status_note    TEXT NOT NULL DEFAULT '',
    artifact       TEXT NOT NULL DEFAULT '',
    broker_id      TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    UNIQUE (environment_id, slug)
);

-- The secrets a server's secret fields take their values from. A secret in use can't be
-- deleted: the reference has no ON DELETE action, which SQLite checks at the end of the
-- statement, so deleting the environment, which takes both, still works.
CREATE TABLE mcp_secret_refs (
    mcp_id    TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    field     TEXT NOT NULL,
    secret_id TEXT NOT NULL REFERENCES secrets(id),
    PRIMARY KEY (mcp_id, field)
);
CREATE INDEX mcp_secret_refs_secret ON mcp_secret_refs (secret_id);

-- The computers a server is assigned to while its assign_all is 0.
CREATE TABLE mcp_assignments (
    mcp_id     TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    sandbox_id TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    PRIMARY KEY (mcp_id, sandbox_id)
);
CREATE INDEX mcp_assignments_sandbox ON mcp_assignments (sandbox_id);

-- Each tool's definition as Studio last saw it, pinned by its hash. A new or changed tool is
-- listed at once with the policy review (state changed) until the user reads its card;
-- prev_def is the definition the user saw before the change, empty for a new tool. A removed
-- tool is left out of the list.
CREATE TABLE mcp_tools (
    mcp_id     TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    def        TEXT NOT NULL,
    def_hash   TEXT NOT NULL,
    prev_def   TEXT NOT NULL DEFAULT '',
    policy     TEXT NOT NULL CHECK (policy IN ('allow', 'review', 'off')),
    state      TEXT NOT NULL CHECK (state IN ('seen', 'changed', 'removed')),
    seen_at    INTEGER NOT NULL,
    changed_at INTEGER NOT NULL,
    PRIMARY KEY (mcp_id, name)
);

-- The tool calls agents made, for the server's page: kept 7 days, at most 5,000 per server.
CREATE TABLE mcp_calls (
    id         TEXT PRIMARY KEY,
    mcp_id     TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    sandbox_id TEXT NOT NULL DEFAULT '',
    chat_id    TEXT NOT NULL DEFAULT '',
    tool       TEXT NOT NULL,
    args_hash  TEXT NOT NULL,
    decided_by TEXT NOT NULL,                -- policy, user or rule
    status     TEXT NOT NULL,                -- ok, error, denied, off or queued
    approval_id TEXT NOT NULL DEFAULT '',
    ms         INTEGER NOT NULL DEFAULT 0,
    at         INTEGER NOT NULL
);
CREATE INDEX mcp_calls_server ON mcp_calls (mcp_id, at);
