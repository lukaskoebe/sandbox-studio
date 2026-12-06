package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// MCPBrokerLogin is the last sign-in of a local MCP server's own program (internal/mcp). The
// program keeps its tokens in its broker VM's home; Studio holds none of them.
type MCPBrokerLogin struct {
	MCPID      string
	Host       string // the provider's host the sign-in page was on
	Via        string // paste, window, or empty: how the answer reached the program, when Studio saw it
	SignedInAt time.Time
}

// MCPBrokerLogin returns a server's last sign-in, or ErrNotFound if it has none.
func (s *Store) MCPBrokerLogin(ctx context.Context, mcpID string) (MCPBrokerLogin, error) {
	var l MCPBrokerLogin
	var at int64
	err := s.db.QueryRowContext(ctx, "SELECT mcp_id, host, via, signed_in_at FROM mcp_broker_logins WHERE mcp_id = ?", mcpID).
		Scan(&l.MCPID, &l.Host, &l.Via, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	l.SignedInAt = unixOrZero(at)
	return l, err
}

// PutMCPBrokerLogin records a server's sign-in, in place of the one it had.
func (s *Store) PutMCPBrokerLogin(ctx context.Context, l MCPBrokerLogin) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO mcp_broker_logins (mcp_id, host, via, signed_in_at, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (mcp_id) DO UPDATE SET host = excluded.host, via = excluded.via, signed_in_at = excluded.signed_in_at,
		updated_at = excluded.updated_at`, l.MCPID, l.Host, l.Via, zeroOrUnix(l.SignedInAt), now())
	return err
}

// DeleteMCPBrokerLogin forgets a server's sign-in.
func (s *Store) DeleteMCPBrokerLogin(ctx context.Context, mcpID string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM mcp_broker_logins WHERE mcp_id = ?", mcpID)
	return err
}
