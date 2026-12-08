package store

import (
	"context"
	"database/sql"
)

// Tx is what a settings write needs of the catalog: the database itself, or a transaction on
// it. A write made inside one commits with the transaction's other writes or not at all.
type Tx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Write is one write of a setting: what a settings page's save does, which applying a
// suggested change does too (docs/design/agent-work-and-review.md#7-suggested-changes).
type Write func(ctx context.Context, tx Tx) error

// Commit makes write on its own, in a transaction: a settings page's save.
func (s *Store) Commit(ctx context.Context, write Write) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := write(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ApplySuggestion moves a pending suggestion to approved with payload, what became of it, and
// makes write, the setting it suggests, in one transaction: the setting changes only while the
// suggestion waits, and a suggestion isn't marked applied for a change that wasn't made. A
// write that finds the setting moved since the suggestion returns its error, and nothing is
// decided. ErrNotFound if the approval isn't pending.
func (s *Store) ApplySuggestion(ctx context.Context, envID, approvalID string, payload []byte, write Write) error {
	return s.Commit(ctx, func(ctx context.Context, tx Tx) error {
		if err := decideApprovalPayloadTx(ctx, tx, envID, approvalID, StatusApproved, payload); err != nil {
			return err
		}
		return write(ctx, tx)
	})
}
