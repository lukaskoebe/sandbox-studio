package store

import (
	"context"
	"time"
)

// TurnRetry is a chat's turn that failed for its model's limit or outage, which Studio tries again
// (internal/retry).
type TurnRetry struct {
	ChatID, EnvironmentID string
	TurnSeq               int       // the turn that failed first
	Tries                 int       // how often it was tried again, the next one included
	DueAt                 time.Time // zero while the try runs
	TrySeq                int       // the running try's turn
}

// SetTurnRetry keeps the retry of a chat's turn, in place of the one it had.
func (s *Store) SetTurnRetry(ctx context.Context, r TurnRetry) error {
	var due int64
	if !r.DueAt.IsZero() {
		due = r.DueAt.Unix()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO turn_retries (chat_id, environment_id, turn_seq, tries, due_at, try_seq) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (chat_id, turn_seq) DO UPDATE SET tries = excluded.tries, due_at = excluded.due_at, try_seq = excluded.try_seq`,
		r.ChatID, r.EnvironmentID, r.TurnSeq, r.Tries, due, r.TrySeq)
	return err
}

// ClearTurnRetry forgets the retry of a chat's turn.
func (s *Store) ClearTurnRetry(ctx context.Context, chatID string, turnSeq int) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM turn_retries WHERE chat_id = ? AND turn_seq = ?", chatID, turnSeq)
	return err
}

// ClearTurnRetries forgets a chat's retries.
func (s *Store) ClearTurnRetries(ctx context.Context, chatID string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM turn_retries WHERE chat_id = ?", chatID)
	return err
}

// TurnRetries lists a chat's retries, in the order of their turns.
func (s *Store) TurnRetries(ctx context.Context, chatID string) ([]TurnRetry, error) {
	return s.turnRetries(ctx, "WHERE chat_id = ? ORDER BY turn_seq", chatID)
}

// DueTurnRetries lists the retries due at a time, the longest due first.
func (s *Store) DueTurnRetries(ctx context.Context, at time.Time) ([]TurnRetry, error) {
	return s.turnRetries(ctx, "WHERE due_at > 0 AND due_at <= ? ORDER BY due_at, chat_id, turn_seq", at.Unix())
}

// RunningTurnRetries lists the retries whose try runs.
func (s *Store) RunningTurnRetries(ctx context.Context) ([]TurnRetry, error) {
	return s.turnRetries(ctx, "WHERE due_at = 0 ORDER BY chat_id, turn_seq")
}

func (s *Store) turnRetries(ctx context.Context, where string, args ...any) ([]TurnRetry, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT chat_id, environment_id, turn_seq, tries, due_at, try_seq FROM turn_retries "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnRetry
	for rows.Next() {
		var r TurnRetry
		var due int64
		if err := rows.Scan(&r.ChatID, &r.EnvironmentID, &r.TurnSeq, &r.Tries, &due, &r.TrySeq); err != nil {
			return nil, err
		}
		if due > 0 {
			r.DueAt = time.Unix(due, 0)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
