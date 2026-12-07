package store

import (
	"context"
	"database/sql"
	"errors"
)

// SetMCPScripting saves a server's Scripting switch and its own rate limits.
func (s *Store) SetMCPScripting(ctx context.Context, envID, id string, scripting bool, l MCPLimits) error {
	res, err := s.db.ExecContext(ctx, `UPDATE mcp_servers SET scripting = ?, limit_reads = ?, limit_writes = ?, limit_day = ?, updated_at = ?
		WHERE environment_id = ? AND id = ?`, scripting, l.Reads, l.Writes, l.Day, now(), envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MCPCallDay is a computer's calls to a server on one day, against the daily cap.
type MCPCallDay struct {
	Calls int
	// Extra is what the user allowed past the cap that day.
	Extra int
	// Refused is set once the user said Not today.
	Refused bool
	// ApprovalID is the card that asks the user for more, while one does.
	ApprovalID string
}

const mcpCallDayCols = "calls, extra, refused, approval_id"

func scanMCPCallDay(row interface{ Scan(...any) error }) (MCPCallDay, error) {
	var d MCPCallDay
	err := row.Scan(&d.Calls, &d.Extra, &d.Refused, &d.ApprovalID)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// CountMCPCall counts a call of a computer to a server on day, if the day's count is under
// limit plus what the user allowed past it and they didn't say Not today. ok reports whether
// it was counted; the day is as it stands after.
func (s *Store) CountMCPCall(ctx context.Context, sandboxID, mcpID, day string, limit int) (d MCPCallDay, ok bool, err error) {
	d, err = scanMCPCallDay(s.db.QueryRowContext(ctx, `INSERT INTO mcp_call_days (sandbox_id, mcp_id, day, calls) VALUES (?, ?, ?, 1)
		ON CONFLICT (sandbox_id, mcp_id, day) DO UPDATE SET calls = calls + 1 WHERE refused = 0 AND calls < ? + extra
		RETURNING `+mcpCallDayCols, sandboxID, mcpID, day, limit))
	if err == nil {
		return d, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return d, false, err
	}
	d, err = s.MCPCallDay(ctx, sandboxID, mcpID, day)
	return d, false, err
}

// MCPCallDay returns a computer's calls to a server on day; ErrNotFound before the first.
func (s *Store) MCPCallDay(ctx context.Context, sandboxID, mcpID, day string) (MCPCallDay, error) {
	return scanMCPCallDay(s.db.QueryRowContext(ctx, "SELECT "+mcpCallDayCols+" FROM mcp_call_days WHERE sandbox_id = ? AND mcp_id = ? AND day = ?",
		sandboxID, mcpID, day))
}

// SetMCPCallDayApproval records the card that asks the user for more calls on day.
func (s *Store) SetMCPCallDayApproval(ctx context.Context, sandboxID, mcpID, day, approvalID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE mcp_call_days SET approval_id = ? WHERE sandbox_id = ? AND mcp_id = ? AND day = ?",
		approvalID, sandboxID, mcpID, day)
	return err
}

// DecideMCPCallDay records the user's answer to the card asking for more calls on day: n more
// calls, or with refused none more that day.
func (s *Store) DecideMCPCallDay(ctx context.Context, sandboxID, mcpID, day string, n int, refused bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE mcp_call_days SET extra = extra + ?, refused = MAX(refused, ?), approval_id = ''
		WHERE sandbox_id = ? AND mcp_id = ? AND day = ?`, n, refused, sandboxID, mcpID, day)
	return err
}

// PruneMCPCallDays drops the counts of days before day.
func (s *Store) PruneMCPCallDays(ctx context.Context, day string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM mcp_call_days WHERE day < ?", day)
	return err
}

// LastApproval returns a sandbox's newest approval of a kind with a subject, in any status.
func (s *Store) LastApproval(ctx context.Context, envID, sandboxID, kind, subject string) (Approval, error) {
	a, err := scanApproval(s.db.QueryRowContext(ctx, "SELECT "+approvalCols+` FROM approvals
		WHERE environment_id = ? AND IFNULL(sandbox_id, '') = ? AND kind = ? AND subject = ?
		ORDER BY updated_at DESC, rowid DESC LIMIT 1`, envID, sandboxID, kind, subject))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}
