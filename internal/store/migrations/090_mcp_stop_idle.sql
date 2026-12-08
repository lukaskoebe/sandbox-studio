-- How long a package server's broker VM may sit idle before Studio stops it, in minutes
-- (docs/mcp.md#local-servers): 0 is the default, 10; -1 never stops it.
ALTER TABLE mcp_servers ADD COLUMN stop_idle_min INTEGER NOT NULL DEFAULT 0;
