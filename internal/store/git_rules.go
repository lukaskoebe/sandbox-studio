package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// GitRule is what agents may do with one action on a forge (docs/git-review.md#what-agents-may-do):
// the environment's default without a ForgeID and Repository, or a repository's own with both.
// Rule is ActionAllow, GitAsk or ActionDeny.
type GitRule struct {
	EnvironmentID string
	ForgeID       string
	Repository    string // owner/repo, whose case doesn't count
	Action        string
	Rule          string
	Origin        string // "manual", or "approval" for one a card's answer made
	CreatedAt     time.Time
	// ExpiresAt is set for an allow for a time, which stands beside the repository's lasting rule.
	ExpiresAt *time.Time
}

// GitAsk is the rule that raises an approval, as an action without a rule does.
const GitAsk = "ask"

// GitRules lists an environment's rules that still hold: its defaults, then its repositories'.
func (s *Store) GitRules(ctx context.Context, envID string) ([]GitRule, error) {
	return s.gitRules(ctx, "environment_id = ? AND "+notExpired+" ORDER BY forge_id, repository, action, timed", envID, now())
}

// GitRuleFor returns what holds for an action on a repository: its allow for a time, else its own
// rule, else the environment's default, else GitAsk.
func (s *Store) GitRuleFor(ctx context.Context, envID, forgeID, repository, action string) (string, error) {
	var rule string
	err := s.db.QueryRowContext(ctx, `SELECT rule FROM git_rules WHERE environment_id = ? AND action = ?
		AND (forge_id = '' OR (forge_id = ? AND repository = ?)) AND `+notExpired+`
		ORDER BY forge_id = '', timed DESC LIMIT 1`, envID, action, forgeID, repository, now()).Scan(&rule)
	if errors.Is(err, sql.ErrNoRows) {
		return GitAsk, nil
	}
	return rule, err
}

func (s *Store) gitRules(ctx context.Context, where string, args ...any) ([]GitRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT environment_id, forge_id, repository, action, rule, origin, created_at, expires_at
		FROM git_rules WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitRule{}
	for rows.Next() {
		var r GitRule
		var created int64
		var expires sql.NullInt64
		if err := rows.Scan(&r.EnvironmentID, &r.ForgeID, &r.Repository, &r.Action, &r.Rule, &r.Origin, &created, &expires); err != nil {
			return nil, err
		}
		r.CreatedAt, r.ExpiresAt = time.Unix(created, 0), unixPtr(expires)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetGitRule records r. A lasting rule replaces the one there and ends an allow for a time, so
// that what was set last holds; an allow for a time replaces the one there.
func (s *Store) SetGitRule(ctx context.Context, r GitRule) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if r.ExpiresAt == nil {
		if _, err := tx.ExecContext(ctx, "DELETE FROM git_rules WHERE environment_id = ? AND forge_id = ? AND repository = ? AND action = ?",
			r.EnvironmentID, r.ForgeID, r.Repository, r.Action); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO git_rules (environment_id, forge_id, repository, action, timed, rule, origin, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.EnvironmentID, r.ForgeID, r.Repository, r.Action, r.ExpiresAt != nil, r.Rule, r.Origin, now(), unixOrNil(r.ExpiresAt)); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearGitRule removes an action's rules, so the environment's default holds for a repository
// again, and the default asks. With timed only the allow for a time goes. ErrNotFound if there was
// none.
func (s *Store) ClearGitRule(ctx context.Context, envID, forgeID, repository, action string, timed bool) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM git_rules WHERE environment_id = ? AND forge_id = ? AND repository = ? AND action = ?
		AND timed >= ?`, envID, forgeID, repository, action, timed)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearGitRepository removes every rule of a repository's own. ErrNotFound if it had none.
func (s *Store) ClearGitRepository(ctx context.Context, envID, forgeID, repository string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM git_rules WHERE environment_id = ? AND forge_id = ? AND repository = ? AND forge_id <> ''", envID, forgeID, repository)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkApprovalByRule notes on a pending approval that a rule answers it, or that it didn't after
// all.
func (s *Store) MarkApprovalByRule(ctx context.Context, envID, id string, by bool) error {
	_, err := s.db.ExecContext(ctx, "UPDATE approvals SET by_rule = ? WHERE environment_id = ? AND id = ?", by, envID, id)
	return err
}
