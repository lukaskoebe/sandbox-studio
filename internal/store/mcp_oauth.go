package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// MCPLogin is Studio's OAuth sign-in to a remote MCP server (internal/mcp): the authorization
// server it found, the client it signs in as, and the studio-only secrets holding the client
// secret and the tokens. The tokens themselves are never in it.
type MCPLogin struct {
	MCPID            string
	Resource         string          // the resource indicator tokens are asked for (RFC 8707)
	ResourceMetadata string          // where the protected resource metadata was found
	Issuer           string          // the authorization server
	Metadata         json.RawMessage // its metadata, as much as Studio uses
	ClientID         string
	ClientSource     string // registered (RFC 7591) or user; empty: none yet
	ClientIssuer     string // the issuer a registered client belongs to
	ClientRedirect   string // the redirect URI a registered client was registered with
	ClientSecretID   string
	RedirectURI      string // the user's own redirect URI: the sign-in ends with a paste
	Scopes           string // the user's scopes, space separated; empty asks for the metadata's
	Granted          string // the scopes of the current token
	StepUp           string // scopes the server asked for more of
	TokenSecretID    string
	ExpiresAt        time.Time // the access token's; zero is unknown
	SignedInAt       time.Time
	UpdatedAt        time.Time
}

const mcpLoginCols = `mcp_id, resource, resource_metadata, issuer, metadata, client_id, client_source, client_issuer,
	client_redirect, IFNULL(client_secret_id, ''), redirect_uri, scopes, granted, step_up, IFNULL(token_secret_id, ''),
	expires_at, signed_in_at, updated_at`

// MCPLogin returns a server's sign-in, or ErrNotFound if it has none.
func (s *Store) MCPLogin(ctx context.Context, mcpID string) (MCPLogin, error) {
	var l MCPLogin
	var meta string
	var expires, signedIn, updated int64
	err := s.db.QueryRowContext(ctx, "SELECT "+mcpLoginCols+" FROM mcp_oauth WHERE mcp_id = ?", mcpID).Scan(&l.MCPID, &l.Resource,
		&l.ResourceMetadata, &l.Issuer, &meta, &l.ClientID, &l.ClientSource, &l.ClientIssuer, &l.ClientRedirect, &l.ClientSecretID,
		&l.RedirectURI, &l.Scopes, &l.Granted, &l.StepUp, &l.TokenSecretID, &expires, &signedIn, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	l.Metadata = json.RawMessage(meta)
	l.ExpiresAt, l.SignedInAt, l.UpdatedAt = unixOrZero(expires), unixOrZero(signedIn), time.Unix(updated, 0)
	return l, nil
}

// PutMCPLogin stores a server's sign-in, in place of the one it had.
func (s *Store) PutMCPLogin(ctx context.Context, l MCPLogin) error {
	meta := string(l.Metadata)
	if meta == "" {
		meta = "{}"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO mcp_oauth (mcp_id, resource, resource_metadata, issuer, metadata, client_id, client_source,
		client_issuer, client_redirect, client_secret_id, redirect_uri, scopes, granted, step_up, token_secret_id, expires_at, signed_in_at,
		updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (mcp_id) DO UPDATE SET resource = excluded.resource, resource_metadata = excluded.resource_metadata,
		issuer = excluded.issuer, metadata = excluded.metadata, client_id = excluded.client_id, client_source = excluded.client_source,
		client_issuer = excluded.client_issuer, client_redirect = excluded.client_redirect, client_secret_id = excluded.client_secret_id,
		redirect_uri = excluded.redirect_uri, scopes = excluded.scopes, granted = excluded.granted, step_up = excluded.step_up,
		token_secret_id = excluded.token_secret_id, expires_at = excluded.expires_at, signed_in_at = excluded.signed_in_at,
		updated_at = excluded.updated_at`,
		l.MCPID, l.Resource, l.ResourceMetadata, l.Issuer, meta, l.ClientID, l.ClientSource, l.ClientIssuer, l.ClientRedirect,
		nullable(l.ClientSecretID), l.RedirectURI, l.Scopes, l.Granted, l.StepUp, nullable(l.TokenSecretID), zeroOrUnix(l.ExpiresAt),
		zeroOrUnix(l.SignedInAt), now())
	return err
}

func unixOrZero(t int64) time.Time {
	if t == 0 {
		return time.Time{}
	}
	return time.Unix(t, 0)
}

func zeroOrUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}
