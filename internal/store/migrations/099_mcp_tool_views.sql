-- The sentence an mcp.call card shows for a tool (docs/mcp.md#a-sentence-per-call), as the
-- utility model wrote it for one definition of the tool, at the tool's first review. One row a
-- tool: a new definition writes it again. view is the view's JSON, or '' when Studio refused the
-- model's answer, which refused says why of; either way it isn't asked again for that
-- definition until the user resets it. Views shipped with templates aren't stored.
CREATE TABLE mcp_tool_views (
    mcp_id     TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    tool       TEXT NOT NULL,
    def_hash   TEXT NOT NULL,
    view       TEXT NOT NULL DEFAULT '',
    refused    TEXT NOT NULL DEFAULT '',
    model      TEXT NOT NULL DEFAULT '',
    written_at INTEGER NOT NULL,
    PRIMARY KEY (mcp_id, tool)
);
