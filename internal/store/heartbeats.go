package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Heartbeat is a teammate's check-in schedule: every EveryHours hours, while the local hour
// is in [FromHour, ToHour). Teammates have one, or none while it is off.
type Heartbeat struct {
	EveryHours int `json:"everyHours" minimum:"1" maximum:"24" doc:"Hours between check-ins"`
	FromHour   int `json:"fromHour" minimum:"0" maximum:"23" doc:"The first local hour a check-in may start in"`
	ToHour     int `json:"toHour" minimum:"1" maximum:"24" doc:"The local hour the check-ins stop before"`
	// Model is the model the check-ins' chats start on, one the teammate offers; empty for its
	// default. A model it no longer offers runs on the default.
	Model string `json:"model,omitempty" maxLength:"200" doc:"The model the check-ins start on, one the teammate offers; empty for its default"`
	// Thread is where the check-ins go: ThreadSame (also "") continues the teammate's check-in
	// thread, and the agent's conversation in it; ThreadNew opens a chat for each.
	Thread string `json:"thread,omitempty" enum:"same,new" doc:"same (the default, also when absent): every check-in continues the teammate's check-in thread and the agent's conversation, compacted when it gets long; new: every check-in opens a chat of its own"`
	// Quiet check-ins tell the user only when they changed something, as a quiet schedule's
	// runs do.
	Quiet bool `json:"quiet,omitempty" doc:"A check-in that raised no card, made no write call, pushed nothing and changed no files is quiet: not news"`
}

// NewThreads reports whether every check-in opens a chat of its own.
func (h *Heartbeat) NewThreads() bool { return h != nil && h.Thread == ThreadNew }

// Beat outcomes.
const (
	BeatStarted = "started"
	BeatQueued  = "queued" // in its thread's queue, behind the turn that runs there
	BeatSkipped = "skipped"
)

// Beat is a check-in of a teammate's heartbeat schedule that the log keeps.
type Beat struct {
	ID            string    `json:"id"`
	EnvironmentID string    `json:"-"`
	TeammateID    string    `json:"teammateId"`
	At            time.Time `json:"at"`
	Outcome       string    `json:"outcome" enum:"started,queued,skipped" doc:"queued: the check-in waits in its thread's queue for the turn that runs there"`
	Reason        string    `json:"reason,omitempty" doc:"Why the check-in was skipped"`
	ChatID        string    `json:"chatId,omitempty" doc:"The chat the check-in went into: the check-in thread, or a chat of its own"`
	Quiet         bool      `json:"quiet,omitempty" doc:"The check-in changed nothing: no card, write call, push or file change"`
	// TurnSeq is the turn of the chat the check-in went into: its own, or the running one it
	// was sent into; 0 while it waits in the chat's queue.
	TurnSeq int `json:"turnSeq,omitempty" doc:"The turn of its chat the check-in went into"`
}

// SetHeartbeat turns a teammate's check-in schedule on, or off with nil. Turning it off keeps
// the window, so turning it on again restores it only when h gives it.
func (s *Store) SetHeartbeat(ctx context.Context, envID, id string, h *Heartbeat) (Teammate, error) {
	every, from, to, model, thread, quiet := 0, 0, 0, "", "", false
	if h != nil {
		every, from, to, model, quiet = h.EveryHours, h.FromHour, h.ToHour, h.Model, h.Quiet
		if h.NewThreads() {
			thread = ThreadNew
		}
	}
	var res sql.Result
	var err error
	if h == nil {
		res, err = s.db.ExecContext(ctx, "UPDATE teammates SET heartbeat_every = 0, updated_at = ? WHERE environment_id = ? AND id = ?", now(), envID, id)
	} else {
		res, err = s.db.ExecContext(ctx, `UPDATE teammates SET heartbeat_every = ?, heartbeat_from = ?, heartbeat_to = ?, heartbeat_model = ?,
			heartbeat_thread = ?, heartbeat_quiet = ?, updated_at = ? WHERE environment_id = ? AND id = ?`,
			every, from, to, model, thread, quiet, now(), envID, id)
	}
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// RecordBeat notes a check-in of b's teammate at b.At, which the schedule counts from. A
// check-in with an outcome is logged as well, with b.ID or a new ID; one with none (nothing to
// do) only moves the schedule. A check-in is logged once its message went into its chat, and its
// turn may have ended by then: it is as quiet as its message says (SetRunsQuiet).
func (s *Store) RecordBeat(ctx context.Context, b Beat) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE teammates SET heartbeat_at = ? WHERE environment_id = ? AND id = ?", b.At.Unix(), b.EnvironmentID, b.TeammateID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if b.Outcome != "" {
		if b.ID == "" {
			b.ID = NewID()
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO teammate_heartbeats (id, environment_id, teammate_id, at, outcome, reason, chat_id, turn_seq, quiet)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, IFNULL(`+runMessageQuiet+`, 0))`, b.ID, b.EnvironmentID, b.TeammateID, b.At.Unix(), b.Outcome, b.Reason, nullable(b.ChatID),
			turnSeq(b.TurnSeq), b.ChatID, b.ID)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Beats lists a teammate's logged check-ins, newest first. limit defaults to 20.
func (s *Store) Beats(ctx context.Context, envID, teammateID string, limit int) ([]Beat, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, environment_id, teammate_id, at, outcome, reason, IFNULL(chat_id, ''), quiet, IFNULL(turn_seq, 0)
		FROM teammate_heartbeats WHERE environment_id = ? AND teammate_id = ? ORDER BY at DESC, rowid DESC LIMIT ?`, envID, teammateID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Beat{}
	for rows.Next() {
		var b Beat
		var at int64
		if err := rows.Scan(&b.ID, &b.EnvironmentID, &b.TeammateID, &at, &b.Outcome, &b.Reason, &b.ChatID, &b.Quiet, &b.TurnSeq); err != nil {
			return nil, err
		}
		b.At = time.Unix(at, 0)
		out = append(out, b)
	}
	return out, rows.Err()
}

// PruneBeats deletes the check-ins logged before before, except each teammate's newest keep.
func (s *Store) PruneBeats(ctx context.Context, before time.Time, keep int) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM teammate_heartbeats WHERE at < ? AND rowid NOT IN (SELECT rowid FROM
		(SELECT rowid, ROW_NUMBER() OVER (PARTITION BY teammate_id ORDER BY at DESC, rowid DESC) AS n FROM teammate_heartbeats) WHERE n <= ?)`,
		before.Unix(), keep)
	return err
}

// SetHeartbeatChat records the thread a teammate's check-ins continue; "" forgets it.
func (s *Store) SetHeartbeatChat(ctx context.Context, envID, teammateID, chatID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE teammates SET heartbeat_chat_id = ? WHERE environment_id = ? AND id = ?", nullable(chatID), envID, teammateID)
	return err
}

// RunningHeartbeats counts a teammate's heartbeat chats that are running a turn.
func (s *Store) RunningHeartbeats(ctx context.Context, envID, teammateID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM chats WHERE environment_id = ? AND teammate_id = ? AND heartbeat = 1 AND state = ?",
		envID, teammateID, ChatRunning).Scan(&n)
	return n, err
}

// PendingApprovals counts the approvals of a sandbox that wait for a decision, leaving out
// those of the kinds in except and those refused while its teammate worked on its own, which no
// agent waits on.
func (s *Store) PendingApprovals(ctx context.Context, envID, sandboxID string, except ...string) (int, error) {
	q := "SELECT COUNT(*) FROM approvals WHERE environment_id = ? AND sandbox_id = ? AND status = 'pending' AND alone = 0"
	args := []any{envID, sandboxID}
	if len(except) > 0 {
		q += " AND kind NOT IN (?" + strings.Repeat(", ?", len(except)-1) + ")"
		for _, k := range except {
			args = append(args, k)
		}
	}
	var n int
	err := s.db.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

// TeammateSandbox returns a teammate's most recently created sandbox that users see: not a
// build VM or a browser VM. ErrNotFound if it has none.
func (s *Store) TeammateSandbox(ctx context.Context, envID, teammateID string) (Sandbox, error) {
	sb, err := scanSandbox(s.db.QueryRowContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes WHERE environment_id = ? AND teammate_id = ? AND IFNULL(build_job_id, '') = '' AND kind = '' ORDER BY created_at DESC, name LIMIT 1",
		envID, teammateID))
	if errors.Is(err, sql.ErrNoRows) {
		return sb, ErrNotFound
	}
	return sb, err
}
