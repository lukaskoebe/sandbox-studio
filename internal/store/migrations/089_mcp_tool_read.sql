-- A tool the user treats as a read though its server doesn't mark it read-only (readOnlyHint):
-- agents may watch it, and its calls count against the reads' limit
-- (docs/mcp.md#scripting-and-watches). Only the user sets it; a new definition clears it.
ALTER TABLE mcp_tools ADD COLUMN treat_as_read INTEGER NOT NULL DEFAULT 0;
