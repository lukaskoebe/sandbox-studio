package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// How far a teammate's agents go without the user (docs/teammates.md#on-its-own).
const (
	OwnOff      = ""         // nothing on their own
	OwnSuggests = "suggests" // they propose their next step
	OwnActs     = "acts"     // they start it
)

// DefaultOwnTurns is how many steps of its own a teammate starts in a day at OwnActs.
const DefaultOwnTurns = 6

// The states of a next step: queued until its chat's running turn ends, proposed on a card; then
// started, declined by the user, or dropped.
const (
	StepQueued   = "queued"
	StepProposed = "proposed"
	StepStarted  = "started"
	StepDeclined = "declined"
	StepDropped  = "dropped"
)

// NextStep is a step an agent set for itself with `studio next`: a turn of the same chat, which
// Studio starts or the user does.
type NextStep struct {
	ID            string
	EnvironmentID string
	TeammateID    string
	SandboxID     string
	ChatID        string
	Title         string
	Brief         string
	State         string
	// Own is set on a step started without the user.
	Own bool
	// Reason says why it is a card, or why it ended.
	Reason     string
	ApprovalID string
	CreatedAt  time.Time
	EndedAt    time.Time
}

// Live reports whether the step is still to come.
func (n NextStep) Live() bool { return n.State == StepQueued || n.State == StepProposed }

const stepCols = "id, environment_id, teammate_id, sandbox_id, chat_id, title, brief, state, own, reason, approval_id, created_at, ended_at"

func scanStep(row interface{ Scan(...any) error }) (NextStep, error) {
	var n NextStep
	var created, ended int64
	err := row.Scan(&n.ID, &n.EnvironmentID, &n.TeammateID, &n.SandboxID, &n.ChatID, &n.Title, &n.Brief, &n.State, &n.Own, &n.Reason,
		&n.ApprovalID, &created, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return n, ErrNotFound
	}
	n.CreatedAt, n.EndedAt = time.Unix(created, 0), unixOrZero(ended)
	return n, err
}

// AddNextStep adds n, live, in place of its chat's live one, which comes back dropped.
func (s *Store) AddNextStep(ctx context.Context, n NextStep) (replaced *NextStep, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	old, err := scanStep(tx.QueryRowContext(ctx, "UPDATE chat_next_steps SET state = 'dropped', reason = 'replaced by a newer one', ended_at = ? "+
		"WHERE chat_id = ? AND state IN ('queued', 'proposed') RETURNING "+stepCols, n.CreatedAt.Unix(), n.ChatID))
	switch {
	case err == nil:
		replaced = &old
	case !errors.Is(err, ErrNotFound):
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO chat_next_steps ("+stepCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, 0)",
		n.ID, n.EnvironmentID, n.TeammateID, n.SandboxID, n.ChatID, n.Title, n.Brief, n.State, n.Reason, n.ApprovalID, n.CreatedAt.Unix()); err != nil {
		return nil, err
	}
	return replaced, tx.Commit()
}

// MoveNextStep moves a step from one state to another, for reason. ErrNotFound if it isn't in
// that state, so each move is made once.
func (s *Store) MoveNextStep(ctx context.Context, id, from, to, reason string, own bool, at time.Time) (NextStep, error) {
	ended := at.Unix()
	if to == StepQueued || to == StepProposed {
		ended = 0
	}
	return scanStep(s.db.QueryRowContext(ctx, "UPDATE chat_next_steps SET state = ?, reason = ?, own = ?, ended_at = ? WHERE id = ? AND state = ? RETURNING "+stepCols,
		to, reason, own, ended, id, from))
}

// SetNextStepApproval records the card a step is proposed on.
func (s *Store) SetNextStepApproval(ctx context.Context, id, approvalID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE chat_next_steps SET approval_id = ? WHERE id = ?", approvalID, id)
	return err
}

// NextStep returns a step.
func (s *Store) NextStep(ctx context.Context, id string) (NextStep, error) {
	return scanStep(s.db.QueryRowContext(ctx, "SELECT "+stepCols+" FROM chat_next_steps WHERE id = ?", id))
}

// LiveNextSteps lists the steps still to come, oldest first: of a chat, a teammate, or all.
func (s *Store) LiveNextSteps(ctx context.Context, teammateID, chatID string) ([]NextStep, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+stepCols+` FROM chat_next_steps WHERE state IN ('queued', 'proposed')
		AND (? = '' OR teammate_id = ?) AND (? = '' OR chat_id = ?) ORDER BY created_at, rowid`, teammateID, teammateID, chatID, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NextStep
	for rows.Next() {
		n, err := scanStep(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// LastOwnStep returns the last step a chat's agent started without the user.
func (s *Store) LastOwnStep(ctx context.Context, chatID string) (NextStep, error) {
	return scanStep(s.db.QueryRowContext(ctx, "SELECT "+stepCols+" FROM chat_next_steps WHERE chat_id = ? AND own = 1 ORDER BY ended_at DESC, rowid DESC LIMIT 1", chatID))
}

// CountNextSteps counts the steps a chat's agent set since a time.
func (s *Store) CountNextSteps(ctx context.Context, chatID string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM chat_next_steps WHERE chat_id = ? AND created_at > ?", chatID, since.Unix()).Scan(&n)
	return n, err
}

// PruneNextSteps deletes the steps that ended before before.
func (s *Store) PruneNextSteps(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM chat_next_steps WHERE state NOT IN ('queued', 'proposed') AND ended_at < ?", before.Unix())
	return err
}
