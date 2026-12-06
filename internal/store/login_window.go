package store

import (
	"context"
	"strings"
)

// SandboxKindMCPLogin marks the browser VM of an MCP login window: Studio starts one for one
// sign-in of a local MCP server's program and removes it, disks and all, when the sign-in ends
// (internal/mcp, login_browser.go; docs/mcp.md#the-login-window). It belongs to no teammate and
// to no server: the window holds which sign-in it serves, and the VM reaches only the hosts of
// that sign-in, through the gateway's own branch for it.
const SandboxKindMCPLogin = "mcp-login"

// CreateLoginSandbox inserts the row of a login window's browser VM. Its name is made from its
// ID, so it never meets a sandbox's.
func (s *Store) CreateLoginSandbox(ctx context.Context, sb Sandbox) (Sandbox, error) {
	sb.Kind, sb.TemplateID, sb.TeammateID = SandboxKindMCPLogin, "", ""
	sb.Name = "mcp-login-" + strings.ToLower(NewID())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sb, err
	}
	defer tx.Rollback()
	if sb, err = insertSandbox(ctx, tx, sb); err != nil {
		return sb, err
	}
	return sb, tx.Commit()
}

// LoginSandboxes lists the rows of every login window's browser VM, of every environment.
func (s *Store) LoginSandboxes(ctx context.Context) ([]Sandbox, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes WHERE kind = 'mcp-login' ORDER BY created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Sandbox{}
	for rows.Next() {
		sb, err := scanSandbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sb)
	}
	return out, rows.Err()
}
