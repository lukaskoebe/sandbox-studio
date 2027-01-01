-- What becomes of a tool's calls by their arguments (docs/mcp.md#rules-by-argument): beside the
-- tool's policy, which decides the calls no rule covers. tool_hash is the definition the user
-- made the rule for: an allow rests once the tool has another, until the user confirms it.
CREATE TABLE mcp_tool_rules (
    id          TEXT PRIMARY KEY,
    mcp_id      TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    tool        TEXT NOT NULL,
    tool_hash   TEXT NOT NULL,
    effect      TEXT NOT NULL CHECK (effect IN ('allow', 'ask', 'deny')),
    conditions  TEXT NOT NULL,
    origin      TEXT NOT NULL DEFAULT 'manual' CHECK (origin IN ('manual', 'approval')),
    created_at  INTEGER NOT NULL,
    hits        INTEGER NOT NULL DEFAULT 0,
    last_hit_at INTEGER
);

CREATE INDEX mcp_tool_rules_tool ON mcp_tool_rules (mcp_id, tool);
