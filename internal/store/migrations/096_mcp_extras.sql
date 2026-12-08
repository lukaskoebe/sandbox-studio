-- Settings a server's server.json doesn't declare, which the user added (docs/mcp.md#extra-settings):
-- environment variables of a package server's processes and headers Studio sends a remote
-- server, as a JSON list of {kind, name, secret}. Their values are fields named env:<NAME> or
-- header:<Name>, in field_values or, when secret, in mcp_secret_refs, as declared fields' are.
ALTER TABLE mcp_servers ADD COLUMN extras TEXT NOT NULL DEFAULT '[]';
