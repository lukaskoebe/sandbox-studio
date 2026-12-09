-- Kept answers of every kind can be for a time and say where they came from, as network rules
-- do (docs/design/gates-and-grants.md, stage 3).

-- A browser pattern: source is manual (the teammate's browser settings) or approval (an answer
-- to a browser.action card), empty for patterns older than this. expires_at NULL: until removed.
ALTER TABLE browser_patterns ADD COLUMN source TEXT NOT NULL DEFAULT '';
ALTER TABLE browser_patterns ADD COLUMN expires_at INTEGER;

-- An MCP tool's policy: who set it (manual: the server's page or a suggestion; approval: "allow
-- this tool" on a call's card; empty: the policy it was pinned with) and when. policy_until,
-- for allow: the tool is at review again from then on.
ALTER TABLE mcp_tools ADD COLUMN policy_source TEXT NOT NULL DEFAULT '';
ALTER TABLE mcp_tools ADD COLUMN policy_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mcp_tools ADD COLUMN policy_until INTEGER;

-- A credential grant for a time. NULL: until removed.
ALTER TABLE credential_grants ADD COLUMN expires_at INTEGER;
