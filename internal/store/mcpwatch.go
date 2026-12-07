package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The states of an MCP watch. A pending one waits for its card; an active one runs; the
// others ended.
const (
	WatchPending = "pending"
	WatchActive  = "active"
	WatchFired   = "fired"
	WatchExpired = "expired"
	WatchStopped = "stopped"
	WatchFailed  = "failed"
)

// Where a fired or failed watch's news went.
const (
	WatchToWait = "wait" // the --wait command that started it printed it
	WatchToChat = "chat" // a message into the chat that started it
	WatchToHome = "home" // a card on Home, as no chat started it
)

// Why a watch ended without firing, for the user's words; its Reason is the agent's.
const (
	CauseStoppedUser  = "stopped-user"  // the user stopped it
	CauseStoppedAgent = "stopped-agent" // its agent stopped it
	CauseScriptingOff = "scripting-off" // the user turned Scripting off for its server
	CauseServerOff    = "server-off"    // the user turned its server off
	CauseUnassigned   = "unassigned"    // its server was taken from its computer
	CauseDeleted      = "deleted"       // its server was deleted
	CauseToolOff      = "tool-off"      // its tool went Off
	CauseToolReview   = "tool-review"   // its tool went to Review
	CauseToolChanged  = "tool-changed"  // its tool's definition changed
	CauseToolGone     = "tool-gone"     // its server no longer lists its tool
	CauseNotRead      = "not-read"      // its tool no longer says it only reads
	CauseRefused      = "refused"       // the user said Not now to its card
	CauseDismissed    = "dismissed"     // the user closed its card without an answer
	CauseUnanswered   = "unanswered"    // its card waited too long
	CauseTime         = "time"          // its --for ran out
	CauseErrors       = "errors"        // three errors in a row
)

// MCPWatch is a read tool of an MCP server that Studio calls every so often for an agent, until
// its answer changes or a condition holds (docs/design/mcp-scripting.md#watches).
type MCPWatch struct {
	ID            string          `json:"id"`
	EnvironmentID string          `json:"environmentId"`
	SandboxID     string          `json:"sandboxId"`
	MCPID         string          `json:"mcpId"`
	Tool          string          `json:"tool"`
	Arguments     json.RawMessage `json:"arguments"`
	EverySeconds  int             `json:"everySeconds" doc:"How often Studio calls the tool"`
	ForSeconds    int             `json:"forSeconds" doc:"How long it watches from its start; a watch whose card waits starts when the user allows it"`
	EndsAt        time.Time       `json:"endsAt" doc:"When the watch ends if it hasn't fired; while its card waits, when the card expires"`
	Select        string          `json:"select,omitempty" doc:"A jq expression whose output is compared, instead of the whole result"`
	Until         string          `json:"until,omitempty" doc:"A jq expression: the watch fires once it yields a value other than false or null, instead of on a change"`
	Note          string          `json:"note,omitempty" doc:"The agent's note, which comes back with the news"`
	ChatID        string          `json:"chatId,omitempty" doc:"The chat that started it, which its news wakes; empty for one started from a terminal"`
	State         string          `json:"state" enum:"pending,active,fired,expired,stopped,failed"`
	ApprovalID    string          `json:"approvalId,omitempty" doc:"The card that asked for it, for a tool at Review"`
	// Baseline is the first answer's comparable form, which a change is measured against.
	Baseline  string    `json:"-"`
	Calls     int       `json:"calls" doc:"The calls it made"`
	Errors    int       `json:"errors" doc:"Errors in a row; three end it"`
	LastError string    `json:"lastError,omitempty"`
	LastAt    time.Time `json:"lastAt,omitzero" doc:"Its latest call"`
	NextAt    time.Time `json:"nextAt,omitzero" doc:"Its next call, while it runs"`
	Result    string    `json:"result,omitempty" doc:"What it fired with, cut to about 8 KB"`
	Reason    string    `json:"reason,omitempty" doc:"Why it ended, when it didn't fire, as its agent reads it"`
	Cause     string    `json:"cause,omitempty" enum:"stopped-user,stopped-agent,scripting-off,server-off,unassigned,deleted,tool-off,tool-review,tool-changed,tool-gone,not-read,refused,dismissed,unanswered,time,errors" doc:"Why it ended, for the user's words"`
	Delivered string    `json:"delivered,omitempty" enum:"wait,chat,home" doc:"Where its news went"`
	CreatedAt time.Time `json:"createdAt"`
	EndedAt   time.Time `json:"endedAt,omitzero"`
}

// Live reports whether the watch still runs or waits for its card.
func (w MCPWatch) Live() bool { return w.State == WatchPending || w.State == WatchActive }

const mcpWatchCols = "id, environment_id, sandbox_id, mcp_id, tool, arguments, every_s, for_s, ends_at, select_expr, until_expr, note, chat_id, state, " +
	"approval_id, baseline, calls, errors, last_error, last_at, next_at, result, reason, cause, delivered, created_at, ended_at"

// unixOf is zeroOrUnix, as the watches' columns read.
func unixOf(t time.Time) int64 { return zeroOrUnix(t) }

func scanMCPWatch(row interface{ Scan(...any) error }) (MCPWatch, error) {
	var w MCPWatch
	var args string
	var ends, last, next, created, ended int64
	err := row.Scan(&w.ID, &w.EnvironmentID, &w.SandboxID, &w.MCPID, &w.Tool, &args, &w.EverySeconds, &w.ForSeconds, &ends, &w.Select, &w.Until,
		&w.Note, &w.ChatID, &w.State, &w.ApprovalID, &w.Baseline, &w.Calls, &w.Errors, &w.LastError, &last, &next, &w.Result, &w.Reason, &w.Cause,
		&w.Delivered, &created, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	if err != nil {
		return w, err
	}
	w.Arguments = json.RawMessage(args)
	w.EndsAt, w.LastAt, w.NextAt, w.CreatedAt, w.EndedAt = time.Unix(ends, 0), unixOrZero(last), unixOrZero(next), time.Unix(created, 0), unixOrZero(ended)
	return w, nil
}

// WatchCaps are how many watches a computer and an environment may have live, and how many a
// computer may start an hour.
type WatchCaps struct {
	PerSandbox, PerEnv, PerHour int
}

// WatchCapError is a watch refused because its computer or environment has as many live ones
// as it may, or its computer started as many as it may in the last hour.
type WatchCapError struct {
	// Computer is set when the computer's cap refused it, Hour when its starts an hour did,
	// else the environment's cap did.
	Computer, Hour bool
	Max            int
	// Next is when an hour's cap lets the computer start one again.
	Next time.Time
}

func (e *WatchCapError) Error() string {
	switch {
	case e.Hour:
		return fmt.Sprintf("this computer started %d watches in the last hour, as many as it may", e.Max)
	case e.Computer:
		return fmt.Sprintf("this computer has %d watches running, as many as it may", e.Max)
	}
	return fmt.Sprintf("this environment has %d watches running, as many as it may", e.Max)
}

// CreateMCPWatch adds a watch, unless its computer has caps.PerSandbox live watches already or
// started caps.PerHour in the hour before w.CreatedAt, or its environment has caps.PerEnv
// live ones (a *WatchCapError).
func (s *Store) CreateMCPWatch(ctx context.Context, w MCPWatch, caps WatchCaps) error {
	args := string(w.Arguments)
	if args == "" {
		args = "{}"
	}
	hourAgo := unixOf(w.CreatedAt) - 3600
	res, err := s.db.ExecContext(ctx, "INSERT INTO mcp_watches ("+mcpWatchCols+`)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0, 0, '', 0, ?, '', '', '', '', ?, 0
		WHERE (SELECT COUNT(*) FROM mcp_watches WHERE sandbox_id = ? AND state IN ('pending', 'active')) < ?
		AND (SELECT COUNT(*) FROM mcp_watches WHERE sandbox_id = ? AND created_at > ?) < ?
		AND (SELECT COUNT(*) FROM mcp_watches WHERE environment_id = ? AND state IN ('pending', 'active')) < ?`,
		w.ID, w.EnvironmentID, w.SandboxID, w.MCPID, w.Tool, args, w.EverySeconds, w.ForSeconds, unixOf(w.EndsAt), w.Select, w.Until, w.Note,
		w.ChatID, w.State, w.ApprovalID, unixOf(w.NextAt), unixOf(w.CreatedAt), w.SandboxID, caps.PerSandbox, w.SandboxID, hourAgo, caps.PerHour,
		w.EnvironmentID, caps.PerEnv)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var mine int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mcp_watches WHERE sandbox_id = ? AND state IN ('pending', 'active')", w.SandboxID).Scan(&mine); err != nil {
		return err
	}
	if mine >= caps.PerSandbox {
		return &WatchCapError{Computer: true, Max: caps.PerSandbox}
	}
	var started int
	var first sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), MIN(created_at) FROM (SELECT created_at FROM mcp_watches
		WHERE sandbox_id = ? AND created_at > ? ORDER BY created_at DESC LIMIT ?)`, w.SandboxID, hourAgo, caps.PerHour).Scan(&started, &first); err != nil {
		return err
	}
	if started >= caps.PerHour {
		return &WatchCapError{Hour: true, Max: caps.PerHour, Next: time.Unix(first.Int64+3600, 0)}
	}
	return &WatchCapError{Max: caps.PerEnv}
}

// SetMCPWatchApproval records the card that asks the user for a pending watch.
func (s *Store) SetMCPWatchApproval(ctx context.Context, id, approvalID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE mcp_watches SET approval_id = ? WHERE id = ?", approvalID, id)
	return err
}

// MCPWatch returns a watch of an environment.
func (s *Store) MCPWatch(ctx context.Context, envID, id string) (MCPWatch, error) {
	return scanMCPWatch(s.db.QueryRowContext(ctx, "SELECT "+mcpWatchCols+" FROM mcp_watches WHERE environment_id = ? AND id = ?", envID, id))
}

// WatchFilter picks watches: of a computer, of a server, live ones only. Empty fields pick all.
type WatchFilter struct {
	SandboxID string
	MCPID     string
	Live      bool
}

// MCPWatches lists an environment's watches, live ones first, newest first, at most limit.
func (s *Store) MCPWatches(ctx context.Context, envID string, f WatchFilter, limit int) ([]MCPWatch, error) {
	q := "SELECT " + mcpWatchCols + " FROM mcp_watches WHERE environment_id = ?"
	args := []any{envID}
	if f.SandboxID != "" {
		q += " AND sandbox_id = ?"
		args = append(args, f.SandboxID)
	}
	if f.MCPID != "" {
		q += " AND mcp_id = ?"
		args = append(args, f.MCPID)
	}
	if f.Live {
		q += " AND state IN ('pending', 'active')"
	}
	q += " ORDER BY state IN ('pending', 'active') DESC, created_at DESC, rowid DESC LIMIT ?"
	return s.queryMCPWatches(ctx, q, append(args, limit)...)
}

// LastEndedMCPWatch returns a computer's newest watch of a server's tool that ended for cause.
func (s *Store) LastEndedMCPWatch(ctx context.Context, sandboxID, mcpID, tool, cause string) (MCPWatch, error) {
	w, err := scanMCPWatch(s.db.QueryRowContext(ctx, "SELECT "+mcpWatchCols+` FROM mcp_watches
		WHERE sandbox_id = ? AND mcp_id = ? AND tool = ? AND cause = ? ORDER BY ended_at DESC, rowid DESC LIMIT 1`, sandboxID, mcpID, tool, cause))
	return w, err
}

// LiveMCPWatches lists the watches that run or wait for a card, in every environment.
func (s *Store) LiveMCPWatches(ctx context.Context) ([]MCPWatch, error) {
	return s.queryMCPWatches(ctx, "SELECT "+mcpWatchCols+" FROM mcp_watches WHERE state IN ('pending', 'active') ORDER BY next_at")
}

func (s *Store) queryMCPWatches(ctx context.Context, q string, args ...any) ([]MCPWatch, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPWatch{}
	for rows.Next() {
		w, err := scanMCPWatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// ActivateMCPWatch starts a pending watch at now: its first call is due then, and its time
// runs from then.
func (s *Store) ActivateMCPWatch(ctx context.Context, id string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE mcp_watches SET state = 'active', next_at = ?, ends_at = ? + for_s WHERE id = ? AND state = 'pending'",
		now.Unix(), now.Unix(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// WatchRun is what one call of an active watch left: its count, its errors in a row, the
// baseline once there is one, and when it calls next.
type WatchRun struct {
	Calls     int
	Errors    int
	LastError string
	Baseline  string
	LastAt    time.Time
	NextAt    time.Time
}

// RecordMCPWatchRun saves a call of a watch that still runs.
func (s *Store) RecordMCPWatchRun(ctx context.Context, id string, r WatchRun) error {
	_, err := s.db.ExecContext(ctx, `UPDATE mcp_watches SET calls = ?, errors = ?, last_error = ?, baseline = ?, last_at = ?, next_at = ?
		WHERE id = ? AND state = 'active'`, r.Calls, r.Errors, r.LastError, r.Baseline, unixOf(r.LastAt), unixOf(r.NextAt), id)
	return err
}

// WatchEnd is how a watch ended: as state, for cause and reason, or fired with result.
type WatchEnd struct {
	State, Cause, Reason, Result string
}

// EndMCPWatch ends a live watch as e says. It reports whether this call ended it, so its end
// is recorded once.
func (s *Store) EndMCPWatch(ctx context.Context, id string, e WatchEnd, run WatchRun, at time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE mcp_watches SET state = ?, cause = ?, reason = ?, result = ?, calls = MAX(calls, ?), errors = ?,
		last_error = ?, last_at = MAX(last_at, ?), next_at = 0, ended_at = ? WHERE id = ? AND state IN ('pending', 'active')`,
		e.State, e.Cause, e.Reason, e.Result, run.Calls, run.Errors, run.LastError, unixOf(run.LastAt), at.Unix(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ClaimMCPWatchNews records where a fired or failed watch's news went, unless it went
// somewhere already: the --wait command and Studio's message must not both take it.
func (s *Store) ClaimMCPWatchNews(ctx context.Context, id, to string) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE mcp_watches SET delivered = ? WHERE id = ? AND delivered = '' AND state IN ('fired', 'failed')", to, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UndeliveredMCPWatches lists the fired and failed watches whose news went nowhere yet, in
// every environment, oldest first.
func (s *Store) UndeliveredMCPWatches(ctx context.Context) ([]MCPWatch, error) {
	return s.queryMCPWatches(ctx, "SELECT "+mcpWatchCols+" FROM mcp_watches WHERE state IN ('fired', 'failed') AND delivered = '' ORDER BY ended_at")
}

// PruneMCPWatches deletes the watches that ended before before.
func (s *Store) PruneMCPWatches(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM mcp_watches WHERE state NOT IN ('pending', 'active') AND ended_at < ?", before.Unix())
	return err
}
