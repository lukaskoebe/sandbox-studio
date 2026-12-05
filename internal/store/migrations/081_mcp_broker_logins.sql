-- The last sign-in of a local MCP server's own program (docs/mcp.md#signing-in-to-a-local-server):
-- the program keeps the tokens in its broker VM's home, so Studio only remembers where the user
-- signed in and how the answer reached the program. One user today; per user later.
CREATE TABLE mcp_broker_logins (
    mcp_id       TEXT PRIMARY KEY REFERENCES mcp_servers(id) ON DELETE CASCADE,
    host         TEXT NOT NULL DEFAULT '', -- the provider's host the sign-in page was on
    via          TEXT NOT NULL DEFAULT '', -- browser, paste or device: how the answer reached the program
    signed_in_at INTEGER NOT NULL DEFAULT 0,
    updated_at   INTEGER NOT NULL
);
