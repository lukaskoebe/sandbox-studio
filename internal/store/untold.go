package store

import (
	"context"
	"time"
)

// Untold is an answer the agent that asked hasn't heard of (internal/decisions).
type Untold struct {
	ApprovalID, ChatID string
	DecidedAt          time.Time
}

// AddUntold notes that a's answer is still to be told, to the chat that asked, or any of its
// sandbox's when chatID is empty.
func (s *Store) AddUntold(ctx context.Context, a Approval, chatID string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO untold_decisions (approval_id, environment_id, sandbox_id, chat_id, decided_at) VALUES (?, ?, ?, ?, ?)`,
		a.ID, a.EnvironmentID, a.SandboxID, chatID, at.Unix())
	return err
}

// ClearUntold notes that the agent heard of an approval's answer.
func (s *Store) ClearUntold(ctx context.Context, approvalID string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM untold_decisions WHERE approval_id = ?", approvalID)
	return err
}

// IsUntold reports whether an approval's answer is still to be told.
func (s *Store) IsUntold(ctx context.Context, approvalID string) (kept bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM untold_decisions WHERE approval_id = ?)", approvalID).Scan(&kept)
	return kept, err
}

// Untold lists the answers a sandbox's agents haven't heard of, the oldest first.
func (s *Store) Untold(ctx context.Context, envID, sandboxID string) ([]Untold, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT approval_id, chat_id, decided_at FROM untold_decisions
		WHERE environment_id = ? AND sandbox_id = ? ORDER BY decided_at, rowid`, envID, sandboxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Untold
	for rows.Next() {
		var u Untold
		var at int64
		if err := rows.Scan(&u.ApprovalID, &u.ChatID, &at); err != nil {
			return nil, err
		}
		u.DecidedAt = time.Unix(at, 0)
		out = append(out, u)
	}
	return out, rows.Err()
}
