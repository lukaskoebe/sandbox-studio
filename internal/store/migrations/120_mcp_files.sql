-- Files a computer's agent copied to a local MCP server's VM (studio mcp put, docs/mcp.md#files),
-- which a call's card names. path is where the copy is there: it has the content's hash.
CREATE TABLE mcp_files (
    mcp_id     TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    sandbox_id TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    path       TEXT NOT NULL,
    name       TEXT NOT NULL,
    size       INTEGER NOT NULL,
    source     TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (mcp_id, sandbox_id, path)
);
