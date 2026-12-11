-- The user's note on an MCP tool, such as "always create tickets in English", which Studio adds
-- to the tool's description wherever an agent lists the server's tools (docs/mcp.md#notes-on-tools).
-- Only a person writes it: on the server's page, by keeping a denied call's note, or by applying
-- an agent's suggestion. note_source says which (manual, denial or suggestion), note_at when.
-- A new definition keeps it: the note is about the tool, not one definition of it.
ALTER TABLE mcp_tools ADD COLUMN note TEXT NOT NULL DEFAULT '';
ALTER TABLE mcp_tools ADD COLUMN note_source TEXT NOT NULL DEFAULT '';
ALTER TABLE mcp_tools ADD COLUMN note_at INTEGER NOT NULL DEFAULT 0;
