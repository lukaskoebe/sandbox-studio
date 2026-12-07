-- Companion programs of local MCP servers (docs/mcp.md#companion-programs): up to four
-- long-running programs next to the server's processes in its broker VM. companions holds
-- their configuration as JSON; what the install made of them and the hashes it pinned are in
-- the install record (artifact).
ALTER TABLE mcp_servers ADD COLUMN companions TEXT NOT NULL DEFAULT '[]';

-- The secrets a companion's environment variables take their values from. As with
-- mcp_secret_refs, a secret in use can't be deleted.
CREATE TABLE mcp_companion_secrets (
    mcp_id    TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    companion TEXT NOT NULL,
    name      TEXT NOT NULL,              -- the environment variable
    secret_id TEXT NOT NULL REFERENCES secrets(id),
    PRIMARY KEY (mcp_id, companion, name)
);
CREATE INDEX mcp_companion_secrets_secret ON mcp_companion_secrets (secret_id);
