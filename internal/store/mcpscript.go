package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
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

// SetMCPStopIdle saves how long a server's broker VM may sit idle (MCPServer.StopIdleMinutes).
func (s *Store) SetMCPStopIdle(ctx context.Context, envID, id string, minutes int) error {
	res, err := s.db.ExecContext(ctx, `UPDATE mcp_servers SET stop_idle_min = ?, updated_at = ? WHERE environment_id = ? AND id = ?`,
		minutes, now(), envID, id)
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

// LimitAnswer is what became of a daily cap's card: its status and payload, and for its day
// the calls it allows more, or with Refused none more that day.
type LimitAnswer struct {
	EnvironmentID, ApprovalID string
	Status                    string
	Payload                   []byte
	SandboxID, MCPID, Day     string
	More                      int
	Refused                   bool
}

// DecideMCPLimitCard settles a daily cap's card and its day together, so no call finds the
// card answered and its day not yet, and asks again. ErrNotFound if the card was settled
// already: its day then only stops pointing at it.
func (s *Store) DecideMCPLimitCard(ctx context.Context, a LimitAnswer) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	decided := decideApprovalPayloadTx(ctx, tx, a.EnvironmentID, a.ApprovalID, a.Status, a.Payload)
	if errors.Is(decided, ErrNotFound) {
		a.More, a.Refused = 0, false
	} else if decided != nil {
		return decided
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mcp_call_days SET extra = extra + ?, refused = MAX(refused, ?),
		approval_id = CASE WHEN approval_id = ? THEN '' ELSE approval_id END
		WHERE sandbox_id = ? AND mcp_id = ? AND day = ?`, a.More, a.Refused, a.ApprovalID, a.SandboxID, a.MCPID, a.Day); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return decided
}

// AskingMCPCallDay is a day whose card asks the user for more calls.
type AskingMCPCallDay struct {
	SandboxID, MCPID, Day string
	MCPCallDay
}

// AskingMCPCallDays lists the days whose cards ask the user for more calls: of a server, or of
// all with mcpID empty, before a day or on any with before empty.
func (s *Store) AskingMCPCallDays(ctx context.Context, mcpID, before string) ([]AskingMCPCallDay, error) {
	q := "SELECT sandbox_id, mcp_id, day, " + mcpCallDayCols + " FROM mcp_call_days WHERE approval_id != ''"
	var args []any
	if mcpID != "" {
		q += " AND mcp_id = ?"
		args = append(args, mcpID)
	}
	if before != "" {
		q += " AND day < ?"
		args = append(args, before)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AskingMCPCallDay
	for rows.Next() {
		var d AskingMCPCallDay
		if err := rows.Scan(&d.SandboxID, &d.MCPID, &d.Day, &d.Calls, &d.Extra, &d.Refused, &d.ApprovalID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// PruneMCPCallDays drops the counts of days before day.
func (s *Store) PruneMCPCallDays(ctx context.Context, day string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM mcp_call_days WHERE day < ?", day)
	return err
}

// LastApprovalLike returns a sandbox's newest approval of a kind whose subject starts with
// prefix, in any status.
func (s *Store) LastApprovalLike(ctx context.Context, envID, sandboxID, kind, prefix string) (Approval, error) {
	esc := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(prefix)
	a, err := scanApproval(s.db.QueryRowContext(ctx, "SELECT "+approvalCols+` FROM approvals
		WHERE environment_id = ? AND IFNULL(sandbox_id, '') = ? AND kind = ? AND subject LIKE ? ESCAPE '\'
		ORDER BY updated_at DESC, rowid DESC LIMIT 1`, envID, sandboxID, kind, esc+"%"))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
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
