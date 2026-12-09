package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// MCPToolView is the view of a tool's calls the utility model wrote for one definition of the
// tool (internal/mcp/views.go): View is its JSON, or empty when Studio refused the model's
// answer, which Refused says why of.
type MCPToolView struct {
	MCPID     string
	Tool      string
	DefHash   string
	View      json.RawMessage
	Refused   string
	Model     string
	WrittenAt time.Time
}

const mcpToolViewCols = "mcp_id, tool, def_hash, view, refused, model, written_at"

func scanMCPToolView(r interface{ Scan(...any) error }) (MCPToolView, error) {
	var v MCPToolView
	var view string
	var at int64
	err := r.Scan(&v.MCPID, &v.Tool, &v.DefHash, &view, &v.Refused, &v.Model, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrNotFound
	}
	if view != "" {
		v.View = json.RawMessage(view)
	}
	v.WrittenAt = time.Unix(at, 0)
	return v, err
}

// MCPToolViews returns the views written for a server's tools, by tool name.
func (s *Store) MCPToolViews(ctx context.Context, mcpID string) (map[string]MCPToolView, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+mcpToolViewCols+" FROM mcp_tool_views WHERE mcp_id = ?", mcpID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]MCPToolView{}
	for rows.Next() {
		v, err := scanMCPToolView(rows)
		if err != nil {
			return nil, err
		}
		out[v.Tool] = v
	}
	return out, rows.Err()
}

// MCPToolView returns the view written for a tool, ErrNotFound if none was.
func (s *Store) MCPToolView(ctx context.Context, mcpID, tool string) (MCPToolView, error) {
	return scanMCPToolView(s.db.QueryRowContext(ctx, "SELECT "+mcpToolViewCols+" FROM mcp_tool_views WHERE mcp_id = ? AND tool = ?", mcpID, tool))
}

// PutMCPToolView stores the view written for a tool, in place of the one before, while
// v.DefHash is still the tool's definition: a write that took long, for a definition the tool
// has since changed, doesn't replace the newer one's. ErrNotFound when the tool is gone or its
// definition changed.
func (s *Store) PutMCPToolView(ctx context.Context, v MCPToolView) error {
	at := v.WrittenAt.Unix()
	if v.WrittenAt.IsZero() {
		at = now()
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO mcp_tool_views (`+mcpToolViewCols+`) SELECT ?, ?, ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM mcp_tools WHERE mcp_id = ? AND name = ? AND def_hash = ?)
		ON CONFLICT (mcp_id, tool) DO UPDATE SET def_hash = excluded.def_hash, view = excluded.view, refused = excluded.refused,
			model = excluded.model, written_at = excluded.written_at`,
		v.MCPID, v.Tool, v.DefHash, string(v.View), v.Refused, v.Model, at, v.MCPID, v.Tool, v.DefHash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteMCPToolView drops the view written for a tool; ErrNotFound if there was none.
func (s *Store) DeleteMCPToolView(ctx context.Context, mcpID, tool string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM mcp_tool_views WHERE mcp_id = ? AND tool = ?", mcpID, tool)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
