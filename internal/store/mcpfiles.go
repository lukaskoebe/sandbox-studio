package store

import (
	"context"
	"time"
)

// MCPFile is a copy of a computer's file on a local MCP server's VM (docs/mcp.md#files).
type MCPFile struct {
	MCPID     string
	SandboxID string // the computer it is from
	Path      string // on the server's VM
	Name      string
	Size      int64
	Source    string // on the computer
	CreatedAt time.Time
}

// PutMCPFile records a copy, or that it was made again.
func (s *Store) PutMCPFile(ctx context.Context, f MCPFile) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO mcp_files (mcp_id, sandbox_id, path, name, size, source, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (mcp_id, sandbox_id, path) DO UPDATE SET source = excluded.source, created_at = excluded.created_at`,
		f.MCPID, f.SandboxID, f.Path, f.Name, f.Size, f.Source, f.CreatedAt.Unix())
	return err
}

// MCPFiles lists the copies a computer's agent made for a server, newest first.
func (s *Store) MCPFiles(ctx context.Context, mcpID, sandboxID string) ([]MCPFile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mcp_id, sandbox_id, path, name, size, source, created_at FROM mcp_files
		WHERE mcp_id = ? AND sandbox_id = ? ORDER BY created_at DESC, rowid DESC`, mcpID, sandboxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPFile
	for rows.Next() {
		var f MCPFile
		var at int64
		if err := rows.Scan(&f.MCPID, &f.SandboxID, &f.Path, &f.Name, &f.Size, &f.Source, &at); err != nil {
			return nil, err
		}
		f.CreatedAt = time.Unix(at, 0)
		out = append(out, f)
	}
	return out, rows.Err()
}

// PruneMCPFiles forgets the copies made before before.
func (s *Store) PruneMCPFiles(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM mcp_files WHERE created_at < ?", before.Unix())
	return err
}
