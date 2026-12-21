package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// TurnRetry is a chat's turn that failed for its model's limit or outage, which Studio tries again
// (internal/retry).
type TurnRetry struct {
	ChatID, EnvironmentID string
	TurnSeq               int       // the turn that failed last
	Tries                 int       // how often it was tried again, the next one included
	DueAt                 time.Time // zero while the try runs
}

// SetTurnRetry keeps a chat's retry, in place of the one it had.
func (s *Store) SetTurnRetry(ctx context.Context, r TurnRetry) error {
	var due int64
	if !r.DueAt.IsZero() {
		due = r.DueAt.Unix()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO turn_retries (chat_id, environment_id, turn_seq, tries, due_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (chat_id) DO UPDATE SET turn_seq = excluded.turn_seq, tries = excluded.tries, due_at = excluded.due_at`,
		r.ChatID, r.EnvironmentID, r.TurnSeq, r.Tries, due)
	return err
}

// ClearTurnRetry forgets a chat's retry.
func (s *Store) ClearTurnRetry(ctx context.Context, chatID string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM turn_retries WHERE chat_id = ?", chatID)
	return err
}

const retryCols = "SELECT chat_id, environment_id, turn_seq, tries, due_at FROM turn_retries "

func scanTurnRetry(row interface{ Scan(...any) error }) (TurnRetry, error) {
	var r TurnRetry
	var due int64
	err := row.Scan(&r.ChatID, &r.EnvironmentID, &r.TurnSeq, &r.Tries, &due)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if due > 0 {
		r.DueAt = time.Unix(due, 0)
	}
	return r, err
}

// TurnRetry returns a chat's retry; ErrNotFound for none.
func (s *Store) TurnRetry(ctx context.Context, chatID string) (TurnRetry, error) {
	return scanTurnRetry(s.db.QueryRowContext(ctx, retryCols+"WHERE chat_id = ?", chatID))
}

// DueTurnRetries lists the retries due at a time, the longest due first.
func (s *Store) DueTurnRetries(ctx context.Context, at time.Time) ([]TurnRetry, error) {
	rows, err := s.db.QueryContext(ctx, retryCols+"WHERE due_at > 0 AND due_at <= ? ORDER BY due_at, chat_id", at.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnRetry
	for rows.Next() {
		r, err := scanTurnRetry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
