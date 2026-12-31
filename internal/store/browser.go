package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// --- browser broker ---------------------------------------------------------------------

// CreateBrowserSandbox inserts the browser VM row of a teammate. There is at most one; a
// second one is ErrExists.
func (s *Store) CreateBrowserSandbox(ctx context.Context, sb Sandbox) (Sandbox, error) {
	if sb.TeammateID == "" {
		return sb, errors.New("a browser belongs to a teammate")
	}
	sb.Kind, sb.TemplateID = SandboxKindBrowser, ""
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sb, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sandboxes WHERE teammate_id = ? AND kind = 'browser'", sb.TeammateID).Scan(&n); err != nil {
		return sb, err
	}
	if n > 0 {
		return sb, fmt.Errorf("the teammate's browser: %w", ErrExists)
	}
	if sb, err = insertSandbox(ctx, tx, sb); err != nil {
		return sb, err
	}
	return sb, tx.Commit()
}

// BrowserSandbox returns the browser VM row of a teammate.
func (s *Store) BrowserSandbox(ctx context.Context, envID, teammateID string) (Sandbox, error) {
	sb, err := scanSandbox(s.db.QueryRowContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes WHERE environment_id = ? AND teammate_id = ? AND kind = 'browser'", envID, teammateID))
	if errors.Is(err, sql.ErrNoRows) {
		return sb, ErrNotFound
	}
	return sb, err
}

// BrowserSandboxes lists every teammate's browser VM row.
func (s *Store) BrowserSandboxes(ctx context.Context) ([]Sandbox, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes WHERE kind = 'browser' ORDER BY created_at")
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

// Browser pattern verdicts.
const (
	BrowserAllow     = "allow"
	BrowserDeny      = "deny"
	BrowserSensitive = "sensitive"
)

// BrowserPattern is a teammate's rule for its browser; see migration 017.
type BrowserPattern struct {
	ID            string    `json:"id"`
	EnvironmentID string    `json:"environmentId"`
	TeammateID    string    `json:"teammateId"`
	Action        string    `json:"action" doc:"A browser action such as click or fill, or * for every action"`
	Origin        string    `json:"origin" doc:"scheme://host[:port]; the host may start with *."`
	Role          string    `json:"role" doc:"Accessibility role of the element; empty matches any"`
	Label         string    `json:"label" doc:"Glob on the element's accessible name, case-insensitive; empty matches any"`
	Verdict       string    `json:"verdict" enum:"allow,deny,sensitive"`
	CreatedAt     time.Time `json:"createdAt"`
	// Source is who made the pattern; empty for one older than Studio recorded it.
	Source string `json:"source,omitempty" enum:"manual,approval" doc:"Read-only: manual for a pattern added in the browser's settings, approval for one an answer to a browser action left"`
	// ExpiresAt is when the pattern stops matching; nil is never.
	ExpiresAt *time.Time `json:"expiresAt,omitempty" doc:"Read-only: when the pattern stops matching, for an answer that was for a time"`
}

// Browser pattern sources.
const (
	PatternManual   = "manual"
	PatternApproval = "approval"
)

const browserPatternCols = "id, environment_id, teammate_id, action, origin, role, label, verdict, created_at, source, expires_at"

// notExpired is the condition of a row that still holds, with now() as its argument.
const notExpired = "(expires_at IS NULL OR expires_at > ?)"

func scanBrowserPattern(row interface{ Scan(...any) error }) (BrowserPattern, error) {
	var p BrowserPattern
	var created int64
	var expires sql.NullInt64
	err := row.Scan(&p.ID, &p.EnvironmentID, &p.TeammateID, &p.Action, &p.Origin, &p.Role, &p.Label, &p.Verdict, &created, &p.Source, &expires)
	p.CreatedAt = time.Unix(created, 0)
	p.ExpiresAt = unixPtr(expires)
	return p, err
}

// unixPtr is a nullable time column as a time.
func unixPtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0)
	return &t
}

// unixOrNil is a time for a nullable column.
func unixOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Unix()
}

// AddBrowserPattern stores p. An identical pattern is kept instead of a duplicate, and holds
// for the longer of the two: an answer for an hour doesn't cut one for good short. Patterns whose time is up are dropped on the
// way.
func (s *Store) AddBrowserPattern(ctx context.Context, p BrowserPattern) (BrowserPattern, error) {
	switch p.Verdict {
	case BrowserAllow, BrowserDeny, BrowserSensitive:
	default:
		return p, fmt.Errorf("unknown verdict %q", p.Verdict)
	}
	if err := addBrowserPattern(ctx, s.db, &p); err != nil {
		return p, err
	}
	return scanBrowserPattern(s.db.QueryRowContext(ctx, "SELECT "+browserPatternCols+" FROM browser_patterns WHERE teammate_id = ? AND action = ? AND origin = ? AND role = ? AND label = ? AND verdict = ?",
		p.TeammateID, p.Action, p.Origin, p.Role, p.Label, p.Verdict))
}

// ChangeBrowserPatterns adds and removes patterns of a teammate together, or not at all.
func (s *Store) ChangeBrowserPatterns(ctx context.Context, envID, teammateID string, add []BrowserPattern, remove []string) error {
	if len(add) == 0 && len(remove) == 0 {
		return nil
	}
	return s.Commit(ctx, func(ctx context.Context, tx Tx) error {
		for _, id := range remove {
			if _, err := tx.ExecContext(ctx, "DELETE FROM browser_patterns WHERE environment_id = ? AND teammate_id = ? AND id = ?", envID, teammateID, id); err != nil {
				return err
			}
		}
		for _, p := range add {
			p.EnvironmentID, p.TeammateID = envID, teammateID
			if err := addBrowserPattern(ctx, tx, &p); err != nil {
				return err
			}
		}
		return nil
	})
}

// addBrowserPattern writes p with a new ID; see AddBrowserPattern.
func addBrowserPattern(ctx context.Context, q execer, p *BrowserPattern) error {
	p.ID, p.CreatedAt = NewID(), time.Unix(now(), 0)
	if _, err := q.ExecContext(ctx, "DELETE FROM browser_patterns WHERE expires_at IS NOT NULL AND expires_at <= ?", now()); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, "INSERT INTO browser_patterns ("+browserPatternCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (teammate_id, action, origin, role, label, verdict) DO UPDATE SET
			source = CASE WHEN browser_patterns.expires_at IS NULL AND excluded.expires_at IS NOT NULL THEN browser_patterns.source ELSE excluded.source END,
			expires_at = CASE WHEN browser_patterns.expires_at IS NULL OR excluded.expires_at IS NULL THEN NULL ELSE MAX(browser_patterns.expires_at, excluded.expires_at) END`,
		p.ID, p.EnvironmentID, p.TeammateID, p.Action, p.Origin, p.Role, p.Label, p.Verdict, p.CreatedAt.Unix(), p.Source, unixOrNil(p.ExpiresAt))
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return fmt.Errorf("teammate %s: %w", p.TeammateID, ErrNotFound)
		}
		return err
	}
	return nil
}

// BrowserPatterns lists a teammate's patterns that still hold, oldest first.
func (s *Store) BrowserPatterns(ctx context.Context, envID, teammateID string) ([]BrowserPattern, error) {
	return s.browserPatterns(ctx, "SELECT "+browserPatternCols+" FROM browser_patterns WHERE environment_id = ? AND teammate_id = ? AND "+notExpired+" ORDER BY created_at, id",
		envID, teammateID, now())
}

// EnvironmentBrowserPatterns lists the patterns of every teammate of an environment that still
// hold, oldest first.
func (s *Store) EnvironmentBrowserPatterns(ctx context.Context, envID string) ([]BrowserPattern, error) {
	return s.browserPatterns(ctx, "SELECT "+browserPatternCols+" FROM browser_patterns WHERE environment_id = ? AND "+notExpired+" ORDER BY created_at, id", envID, now())
}

func (s *Store) browserPatterns(ctx context.Context, query string, args ...any) ([]BrowserPattern, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrowserPattern{}
	for rows.Next() {
		p, err := scanBrowserPattern(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteBrowserPattern removes one pattern of a teammate.
func (s *Store) DeleteBrowserPattern(ctx context.Context, envID, teammateID, id string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM browser_patterns WHERE environment_id = ? AND teammate_id = ? AND id = ?", envID, teammateID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// BrowserAction is one entry of a browser's action log.
type BrowserAction struct {
	ID            int64     `json:"id"`
	EnvironmentID string    `json:"environmentId"`
	TeammateID    string    `json:"teammateId"`
	SessionID     string    `json:"sessionId"`
	SandboxID     string    `json:"sandboxId,omitempty" doc:"The agent sandbox that drove the action; empty for the user"`
	Actor         string    `json:"actor" enum:"agent,user"`
	Action        string    `json:"action"`
	Target        string    `json:"target,omitempty" doc:"The element, as role and accessible name"`
	URL           string    `json:"url,omitempty"`
	Outcome       string    `json:"outcome" enum:"ok,denied,pending,failed"`
	Detail        string    `json:"detail,omitempty"`
	Screenshot    string    `json:"screenshot,omitempty" doc:"File name of the screenshot taken after the action"`
	At            time.Time `json:"at"`
	// Ephemeral is not stored: the broker sets it from the session ID.
	Ephemeral bool `json:"ephemeral,omitempty" doc:"The action ran in an ephemeral browser session, whose ID is the session ID"`
}

const browserActionCols = "id, environment_id, teammate_id, session_id, sandbox_id, actor, action, target, url, outcome, detail, screenshot, at"

func scanBrowserAction(row interface{ Scan(...any) error }) (BrowserAction, error) {
	var a BrowserAction
	var at int64
	err := row.Scan(&a.ID, &a.EnvironmentID, &a.TeammateID, &a.SessionID, &a.SandboxID, &a.Actor, &a.Action, &a.Target, &a.URL, &a.Outcome, &a.Detail, &a.Screenshot, &at)
	a.At = time.Unix(at, 0)
	return a, err
}

// AddBrowserAction appends to the action log and returns the entry with its ID.
func (s *Store) AddBrowserAction(ctx context.Context, a BrowserAction) (BrowserAction, error) {
	if a.At.IsZero() {
		a.At = time.Unix(now(), 0)
	}
	res, err := s.db.ExecContext(ctx, "INSERT INTO browser_actions (environment_id, teammate_id, session_id, sandbox_id, actor, action, target, url, outcome, detail, screenshot, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		a.EnvironmentID, a.TeammateID, a.SessionID, a.SandboxID, a.Actor, a.Action, a.Target, a.URL, a.Outcome, a.Detail, a.Screenshot, a.At.Unix())
	if err != nil {
		return a, err
	}
	a.ID, err = res.LastInsertId()
	return a, err
}

// BrowserActions lists a teammate's action log, newest first; a non-empty sessionID limits
// it to one session.
func (s *Store) BrowserActions(ctx context.Context, envID, teammateID, sessionID string, limit int) ([]BrowserAction, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+browserActionCols+` FROM browser_actions
		WHERE environment_id = ? AND teammate_id = ? AND (? = '' OR session_id = ?) ORDER BY id DESC LIMIT ?`,
		envID, teammateID, sessionID, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrowserAction{}
	for rows.Next() {
		a, err := scanBrowserAction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// BrowserAction returns one entry of a teammate's action log.
func (s *Store) BrowserAction(ctx context.Context, envID, teammateID string, id int64) (BrowserAction, error) {
	a, err := scanBrowserAction(s.db.QueryRowContext(ctx, "SELECT "+browserActionCols+" FROM browser_actions WHERE environment_id = ? AND teammate_id = ? AND id = ?", envID, teammateID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// BrowserScreenshots lists the screenshot files the action log refers to, oldest first.
func (s *Store) BrowserScreenshots(ctx context.Context) ([]BrowserAction, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+browserActionCols+" FROM browser_actions WHERE screenshot <> '' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrowserAction{}
	for rows.Next() {
		a, err := scanBrowserAction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ClearBrowserScreenshot forgets the screenshot of an action, once its file is pruned.
func (s *Store) ClearBrowserScreenshot(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE browser_actions SET screenshot = '' WHERE id = ?", id)
	return err
}

// PruneBrowserActions keeps the newest keep entries of a teammate's log and returns the
// screenshots of the dropped ones, for the caller to delete.
func (s *Store) PruneBrowserActions(ctx context.Context, envID, teammateID string, keep int) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	const old = "environment_id = ? AND teammate_id = ? AND id NOT IN (SELECT id FROM browser_actions WHERE environment_id = ? AND teammate_id = ? ORDER BY id DESC LIMIT ?)"
	shots, err := names(ctx, tx, "SELECT screenshot FROM browser_actions WHERE screenshot <> '' AND "+old, envID, teammateID, envID, teammateID, keep)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM browser_actions WHERE "+old, envID, teammateID, envID, teammateID, keep); err != nil {
		return nil, err
	}
	return shots, tx.Commit()
}

// DeleteBrowserActions drops a teammate's whole action log and returns its screenshots.
func (s *Store) DeleteBrowserActions(ctx context.Context, envID, teammateID string) ([]string, error) {
	return s.PruneBrowserActions(ctx, envID, teammateID, 0)
}
