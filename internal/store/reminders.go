package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// The states of a chat's reminder: pending until its time, then sent; or cancelled, dropped
// when its chat went to the terminal, or failed when Studio couldn't write into its chat.
const (
	ReminderPending   = "pending"
	ReminderSent      = "sent"
	ReminderCancelled = "cancelled"
	ReminderDropped   = "dropped"
	ReminderFailed    = "failed"
)

// Reminder is a note an agent left for itself with `studio remind`, which Studio writes into
// the same chat once, at its time (docs/design/scheduled-tasks.md#reminders).
type Reminder struct {
	ID            string    `json:"id"`
	EnvironmentID string    `json:"environmentId"`
	SandboxID     string    `json:"sandboxId"`
	ChatID        string    `json:"chatId"`
	Note          string    `json:"note" doc:"The agent's note, which comes back to it"`
	CreatedAt     time.Time `json:"createdAt" doc:"When the agent set it"`
	DueAt         time.Time `json:"dueAt" doc:"When Studio writes it into the chat"`
	State         string    `json:"state" enum:"pending,sent,cancelled,dropped,failed"`
	Reason        string    `json:"reason,omitempty" doc:"Why it ended, or why a pending one waits past its time"`
	EndedAt       time.Time `json:"endedAt,omitzero"`
	// Chat and Computer name where it goes, for the lists.
	Chat     string `json:"chat" doc:"The chat's title"`
	Computer string `json:"computer" doc:"The chat's computer"`
}

// Live reports whether the reminder is still to come.
func (r Reminder) Live() bool { return r.State == ReminderPending }

const reminderCols = "r.id, r.environment_id, r.sandbox_id, r.chat_id, r.note, r.created_at, r.due_at, r.state, r.reason, r.ended_at, " +
	"IFNULL(c.title, ''), IFNULL(sb.name, '')"

const reminderFrom = " FROM chat_reminders r LEFT JOIN chats c ON c.id = r.chat_id LEFT JOIN sandboxes sb ON sb.id = r.sandbox_id"

func scanReminder(row interface{ Scan(...any) error }) (Reminder, error) {
	var r Reminder
	var created, due, ended int64
	err := row.Scan(&r.ID, &r.EnvironmentID, &r.SandboxID, &r.ChatID, &r.Note, &created, &due, &r.State, &r.Reason, &ended, &r.Chat, &r.Computer)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.CreatedAt, r.DueAt, r.EndedAt = time.Unix(created, 0), time.Unix(due, 0), unixOrZero(ended)
	return r, nil
}

// ErrReminderLimit is AddReminder's answer for a chat that holds its limit of pending
// reminders already.
var ErrReminderLimit = errors.New("the chat holds its limit of pending reminders")

// AddReminder adds r, pending, beside its chat's pending reminders, at most limit of them (0 is
// no limit). With replace, the chat's pending reminder of that ID ends cancelled in its place,
// and comes back (ErrNotFound if the chat has no such pending one).
func (s *Store) AddReminder(ctx context.Context, r Reminder, replace string, limit int) (Reminder, *Reminder, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return r, nil, err
	}
	defer tx.Rollback()
	var replaced *Reminder
	if replace != "" {
		old, err := scanReminder(tx.QueryRowContext(ctx, "SELECT "+reminderCols+reminderFrom+" WHERE r.chat_id = ? AND r.id = ? AND r.state = 'pending'",
			r.ChatID, replace))
		if err != nil {
			return r, nil, err
		}
		old.State, old.Reason, old.EndedAt = ReminderCancelled, "replaced by a newer one", r.CreatedAt
		if _, err := tx.ExecContext(ctx, "UPDATE chat_reminders SET state = ?, reason = ?, ended_at = ? WHERE id = ?",
			old.State, old.Reason, old.EndedAt.Unix(), old.ID); err != nil {
			return r, nil, err
		}
		replaced = &old
	}
	if limit > 0 {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM chat_reminders WHERE chat_id = ? AND state = 'pending'", r.ChatID).Scan(&n); err != nil {
			return r, nil, err
		}
		if n >= limit {
			return r, nil, ErrReminderLimit
		}
	}
	r.State, r.Reason = ReminderPending, ""
	if _, err := tx.ExecContext(ctx, `INSERT INTO chat_reminders (id, environment_id, sandbox_id, chat_id, note, created_at, due_at, state)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'pending')`, r.ID, r.EnvironmentID, r.SandboxID, r.ChatID, r.Note, r.CreatedAt.Unix(), r.DueAt.Unix()); err != nil {
		return r, nil, err
	}
	if err := tx.Commit(); err != nil {
		return r, nil, err
	}
	out, err := s.Reminder(ctx, r.EnvironmentID, r.ID)
	return out, replaced, err
}

// Reminder returns a reminder of an environment.
func (s *Store) Reminder(ctx context.Context, envID, id string) (Reminder, error) {
	return scanReminder(s.db.QueryRowContext(ctx, "SELECT "+reminderCols+reminderFrom+" WHERE r.environment_id = ? AND r.id = ?", envID, id))
}

// ReminderFilter picks reminders: of a computer, of a chat, pending ones only, and ended ones
// since a time. Empty fields pick all.
type ReminderFilter struct {
	SandboxID string
	ChatID    string
	Live      bool
	// EndedSince leaves out the ones that ended before it.
	EndedSince time.Time
}

// Reminders lists an environment's reminders, pending ones first, soonest first, then the
// ones that ended, newest first, at most limit.
func (s *Store) Reminders(ctx context.Context, envID string, f ReminderFilter, limit int) ([]Reminder, error) {
	q := "SELECT " + reminderCols + reminderFrom + " WHERE r.environment_id = ?"
	args := []any{envID}
	if f.SandboxID != "" {
		q += " AND r.sandbox_id = ?"
		args = append(args, f.SandboxID)
	}
	if f.ChatID != "" {
		q += " AND r.chat_id = ?"
		args = append(args, f.ChatID)
	}
	if f.Live {
		q += " AND r.state = 'pending'"
	} else if !f.EndedSince.IsZero() {
		q += " AND (r.state = 'pending' OR r.ended_at >= ?)"
		args = append(args, f.EndedSince.Unix())
	}
	q += " ORDER BY r.state = 'pending' DESC, CASE WHEN r.state = 'pending' THEN r.due_at ELSE -r.ended_at END, r.rowid DESC LIMIT ?"
	return s.queryReminders(ctx, q, append(args, limit)...)
}

// DueReminders lists the pending reminders whose time came by at, in every environment,
// oldest first; a chat's come one after another, soonest first.
func (s *Store) DueReminders(ctx context.Context, at time.Time) ([]Reminder, error) {
	return s.queryReminders(ctx, "SELECT "+reminderCols+reminderFrom+" WHERE r.state = 'pending' AND r.due_at <= ? ORDER BY r.due_at, r.rowid", at.Unix())
}

func (s *Store) queryReminders(ctx context.Context, q string, args ...any) ([]Reminder, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Reminder{}
	for rows.Next() {
		r, err := scanReminder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// EndReminder ends a pending reminder as state, for reason. It reports whether this call ended
// it, so its end is recorded once; ErrNotFound means no reminder has that ID.
func (s *Store) EndReminder(ctx context.Context, envID, id, state, reason string, at time.Time) (Reminder, bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE chat_reminders SET state = ?, reason = ?, ended_at = ? WHERE environment_id = ? AND id = ? AND state = 'pending'",
		state, reason, at.Unix(), envID, id)
	if err != nil {
		return Reminder{}, false, err
	}
	n, _ := res.RowsAffected()
	r, err := s.Reminder(ctx, envID, id)
	return r, n > 0, err
}

// RetractReminder ends a reminder claimed as sent (EndReminder, right before its message is
// queued) as state instead, for reason: Studio couldn't write it into its chat after all.
// ErrNotFound if no sent reminder has that ID.
func (s *Store) RetractReminder(ctx context.Context, envID, id, state, reason string, at time.Time) (Reminder, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE chat_reminders SET state = ?, reason = ?, ended_at = ? WHERE environment_id = ? AND id = ? AND state = 'sent'",
		state, reason, at.Unix(), envID, id)
	if err != nil {
		return Reminder{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Reminder{}, ErrNotFound
	}
	return s.Reminder(ctx, envID, id)
}

// SetReminderReason says why a pending reminder waits past its time.
func (s *Store) SetReminderReason(ctx context.Context, id, reason string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE chat_reminders SET reason = ? WHERE id = ? AND state = 'pending'", reason, id)
	return err
}

// SetRemindersDue moves pending reminders' time to at, in one statement, for the e2e suite.
// ErrNotFound if none of them is pending.
func (s *Store) SetRemindersDue(ctx context.Context, envID string, ids []string, at time.Time) error {
	if len(ids) == 0 {
		return ErrNotFound
	}
	args := []any{at.Unix(), envID}
	for _, id := range ids {
		args = append(args, id)
	}
	res, err := s.db.ExecContext(ctx, "UPDATE chat_reminders SET due_at = ? WHERE environment_id = ? AND id IN (?"+
		strings.Repeat(", ?", len(ids)-1)+") AND state = 'pending'", args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PruneReminders deletes the reminders that ended before before.
func (s *Store) PruneReminders(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM chat_reminders WHERE state <> 'pending' AND ended_at < ?", before.Unix())
	return err
}
