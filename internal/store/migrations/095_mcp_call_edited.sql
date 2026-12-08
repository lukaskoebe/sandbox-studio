-- A call the user edited on its card before allowing it (docs/mcp.md#editing-a-call): the log
-- keeps the hash of the arguments it ran with, and says it was edited.
ALTER TABLE mcp_calls ADD COLUMN edited INTEGER NOT NULL DEFAULT 0;
