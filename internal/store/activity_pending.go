package store

import (
	"context"
	"time"
)

// ActivityRow is a decision on a request of a teammate's computer, waiting to be committed to
// activity/<yyyy-mm>.csv in its Studio repository (docs/design/studio-repository.md, phase 4).
// The triggers of approvals take one the moment a request is decided (migration 108).
type ActivityRow struct {
	Seq           int64
	EnvironmentID string
	TeammateID    string
	ApprovalID    string
	DecidedAt     time.Time
	Kind          string
	Subject       string
	Computer      string
	// Decision is the request's status (approved, denied, dismissed), with " once" when it
	// answered one connection only.
	Decision string
	// Lifetime, Scope and Note are the user's decision's; By who decided: user or device for an
	// answer, open, curated, reviewer or chromium for a network request no rule covered, empty
	// for Studio's own (a card replaced, a suggestion withdrawn).
	Lifetime, Scope, By, Note string
	// Commit is the commit by the user that a lasting answer made in the repository.
	Commit string
	// Noted is whether the answer's handler added its part (NoteActivityDecision).
	Noted bool
}

// ActivityDecision is what the user's answer adds to the row its request took.
type ActivityDecision struct {
	Lifetime, Scope, By, Note, Commit string
}

// NoteActivityDecision adds d to the last row the approval's decision took, if it took one: its
// teammate has a Studio repository.
func (s *Store) NoteActivityDecision(ctx context.Context, approvalID string, d ActivityDecision) error {
	_, err := s.db.ExecContext(ctx, `UPDATE activity_pending SET lifetime = ?, scope = ?, decided_by = ?, note = ?, commit_hash = ?, noted = 1
		WHERE seq = (SELECT MAX(seq) FROM activity_pending WHERE approval_id = ?)`,
		d.Lifetime, d.Scope, d.By, d.Note, d.Commit, approvalID)
	return err
}

// ActivityOwner is a teammate with rows waiting, and when the oldest was decided.
type ActivityOwner struct {
	EnvironmentID, TeammateID string
	Oldest                    time.Time
}

// ActivityOwners lists the teammates with rows waiting to be committed.
func (s *Store) ActivityOwners(ctx context.Context) ([]ActivityOwner, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT environment_id, teammate_id, MIN(decided_at) FROM activity_pending
		GROUP BY environment_id, teammate_id ORDER BY environment_id, teammate_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActivityOwner
	for rows.Next() {
		var o ActivityOwner
		var oldest int64
		if err := rows.Scan(&o.EnvironmentID, &o.TeammateID, &oldest); err != nil {
			return nil, err
		}
		o.Oldest = time.Unix(oldest, 0)
		out = append(out, o)
	}
	return out, rows.Err()
}

// PendingActivity returns the teammate's rows waiting to be committed, oldest first, at most
// limit of them.
func (s *Store) PendingActivity(ctx context.Context, envID, teammateID string, limit int) ([]ActivityRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, environment_id, teammate_id, approval_id, decided_at, kind, subject, computer, decision,
		lifetime, scope, decided_by, note, commit_hash, noted FROM activity_pending WHERE environment_id = ? AND teammate_id = ? ORDER BY seq LIMIT ?`,
		envID, teammateID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActivityRow
	for rows.Next() {
		var r ActivityRow
		var at int64
		if err := rows.Scan(&r.Seq, &r.EnvironmentID, &r.TeammateID, &r.ApprovalID, &at, &r.Kind, &r.Subject, &r.Computer, &r.Decision,
			&r.Lifetime, &r.Scope, &r.By, &r.Note, &r.Commit, &r.Noted); err != nil {
			return nil, err
		}
		r.DecidedAt = time.Unix(at, 0)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ClearActivity removes the teammate's rows up to seq: they are committed, or will never be.
func (s *Store) ClearActivity(ctx context.Context, envID, teammateID string, upTo int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM activity_pending WHERE environment_id = ? AND teammate_id = ? AND seq <= ?", envID, teammateID, upTo)
	return err
}
