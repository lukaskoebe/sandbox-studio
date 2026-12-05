-- Studio's OAuth sign-in to a remote MCP server (docs/mcp.md#signing-in): the authorization
-- server it found, the client it signs in as, and the studio-only secrets that hold the client
-- secret and the tokens. A server has one sign-in (one user today); it goes with the server.
CREATE TABLE mcp_oauth (
    mcp_id            TEXT PRIMARY KEY REFERENCES mcp_servers(id) ON DELETE CASCADE,
    resource          TEXT NOT NULL DEFAULT '',  -- the resource indicator tokens are asked for (RFC 8707)
    resource_metadata TEXT NOT NULL DEFAULT '',  -- where the protected resource metadata was (RFC 9728)
    issuer            TEXT NOT NULL DEFAULT '',  -- the authorization server
    metadata          TEXT NOT NULL DEFAULT '{}', -- its metadata, as much as Studio uses (RFC 8414)
    client_id         TEXT NOT NULL DEFAULT '',
    client_source     TEXT NOT NULL DEFAULT '',  -- registered (RFC 7591) or user; empty: none yet
    client_issuer     TEXT NOT NULL DEFAULT '',  -- the issuer a registered client belongs to
    client_redirect   TEXT NOT NULL DEFAULT '',  -- the redirect URI it was registered with
    client_secret_id  TEXT REFERENCES secrets(id) ON DELETE SET NULL,
    redirect_uri      TEXT NOT NULL DEFAULT '',  -- the user's own redirect URI: the sign-in ends with a paste
    scopes            TEXT NOT NULL DEFAULT '',  -- the user's scopes; empty asks for the metadata's
    granted           TEXT NOT NULL DEFAULT '',  -- the scopes of the current token
    step_up           TEXT NOT NULL DEFAULT '',  -- scopes the server asked for more of (403 insufficient_scope)
    token_secret_id   TEXT REFERENCES secrets(id) ON DELETE SET NULL,
    expires_at        INTEGER NOT NULL DEFAULT 0, -- the access token's; 0 is unknown
    signed_in_at      INTEGER NOT NULL DEFAULT 0,
    updated_at        INTEGER NOT NULL
);
