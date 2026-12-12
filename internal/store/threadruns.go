package store

import (
	"context"
	"database/sql"
	"errors"
)

// The runs that go into a thread (docs/teammates.md#scheduled-tasks): a task's scheduled runs,
// logged in task_runs, and a teammate's check-ins, logged in teammate_heartbeats. A thread is a
// task's or the check-ins', so its runs are in one of the two; a run's ID names it in either.

// ThreadRun is a run logged in a thread: a task's run, or a check-in.
type ThreadRun struct {
	ID            string
	EnvironmentID string
	ChatID        string
	// TurnSeq is the turn of the chat the run went into; 0 while it waits in the chat's queue.
	TurnSeq int
}

// threadRuns selects the runs of both logs: id, environment_id, chat_id, turn_seq, outcome, at,
// and rowid as n, with outcome 'started' for a task's run that is done.
const threadRuns = `SELECT id, environment_id, IFNULL(chat_id, '') AS chat_id, IFNULL(turn_seq, 0) AS turn_seq,
		CASE WHEN outcome = 'done' THEN 'started' ELSE outcome END AS outcome, at, rowid AS n FROM task_runs
	UNION ALL SELECT id, environment_id, IFNULL(chat_id, ''), IFNULL(turn_seq, 0), outcome, at, rowid FROM teammate_heartbeats`

func (s *Store) threadRunsWhere(ctx context.Context, where string, limit int, args ...any) ([]ThreadRun, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, environment_id, chat_id, turn_seq FROM ("+threadRuns+") WHERE "+where+" ORDER BY at DESC, n DESC LIMIT ?",
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ThreadRun
	for rows.Next() {
		var r ThreadRun
		if err := rows.Scan(&r.ID, &r.EnvironmentID, &r.ChatID, &r.TurnSeq); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LastRunOfChat returns the latest logged run that went into a chat: a task's run or a check-in.
func (s *Store) LastRunOfChat(ctx context.Context, envID, chatID string) (ThreadRun, error) {
	runs, err := s.threadRunsWhere(ctx, "environment_id = ? AND chat_id = ? AND outcome = ?", 1, envID, chatID, RunStarted)
	if err == nil && len(runs) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return ThreadRun{}, err
	}
	return runs[0], nil
}

// SetRunTurn records the turn of its chat a run went into; a queued run left the chat's queue,
// and started.
func (s *Store) SetRunTurn(ctx context.Context, envID, runID string, seq int) error {
	for _, table := range []string{"task_runs", "teammate_heartbeats"} {
		if _, err := s.db.ExecContext(ctx, "UPDATE "+table+" SET turn_seq = ?, outcome = CASE WHEN outcome = ? THEN ? ELSE outcome END WHERE environment_id = ? AND id = ?",
			turnSeq(seq), RunQueued, RunStarted, envID, runID); err != nil {
			return err
		}
	}
	return nil
}

// QueuedRuns lists the runs that wait in their thread's queue, in every environment.
func (s *Store) QueuedRuns(ctx context.Context) ([]ThreadRun, error) {
	return s.threadRunsWhere(ctx, "outcome = ?", 1000, RunQueued)
}

// SkipQueuedRun logs a run that waited in its thread's queue skipped, with why, unless it left
// the queue meanwhile. It reports whether it did.
func (s *Store) SkipQueuedRun(ctx context.Context, envID, runID, reason string) (bool, error) {
	skipped := false
	for _, table := range []string{"task_runs", "teammate_heartbeats"} {
		res, err := s.db.ExecContext(ctx, "UPDATE "+table+" SET outcome = ?, reason = ? WHERE environment_id = ? AND id = ? AND outcome = ?",
			RunSkipped, reason, envID, runID, RunQueued)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		skipped = skipped || n > 0
	}
	return skipped, nil
}

// RunMessageTurn returns the seq of the turn of a chat that the message of run runID went into;
// ErrNotFound while there is none.
func (s *Store) RunMessageTurn(ctx context.Context, chatID, runID string) (int, error) {
	var seq int
	err := s.db.QueryRowContext(ctx, `SELECT t.seq FROM chat_items i JOIN chat_turns t ON t.id = i.turn_id WHERE i.chat_id = ? AND i.kind = 'user'
		AND json_valid(CAST(i.body AS TEXT)) AND json_extract(CAST(i.body AS TEXT), '$.run.runId') = ? ORDER BY i.seq LIMIT 1`, chatID, runID).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return seq, err
}

// SetRunsQuiet marks runs that went into a chat quiet, or not, with the messages that started
// them in the chat (their body's run.quiet) and the chat itself: a chat is as quiet as the
// latest run that went into it. The chat's rev moves, so its followers see the change.
func (s *Store) SetRunsQuiet(ctx context.Context, envID, chatID string, runIDs []string, quiet bool) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, rev int64) error {
		for _, id := range runIDs {
			for _, table := range []string{"task_runs", "teammate_heartbeats"} {
				if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET quiet = ? WHERE environment_id = ? AND chat_id = ? AND id = ?", quiet, envID, chatID, id); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE chat_items SET body = CAST(json_set(CAST(body AS TEXT), '$.run.quiet', json(?)) AS BLOB), rev = ?, updated_at = ?
				WHERE chat_id = ? AND kind = 'user' AND json_extract(CAST(body AS TEXT), '$.run.runId') = ?`,
				map[bool]string{true: "true", false: "false"}[quiet], rev, now(), chatID, id); err != nil {
				return err
			}
		}
		// A chat that turns quiet keeps the rev of the news before its quiet runs: the latest
		// change of the turns before the first of them, the turn of its message (the run may
		// not be logged yet).
		_, err := tx.ExecContext(ctx, `UPDATE chats SET news_rev = CASE WHEN NOT ? THEN 0 WHEN quiet THEN news_rev ELSE IFNULL((
				SELECT MAX(t.rev, IFNULL((SELECT MAX(i.rev) FROM chat_items i WHERE i.turn_id = t.id), 0)) FROM chat_turns t
				WHERE t.chat_id = chats.id AND t.seq < (SELECT MIN(rt.seq) FROM chat_items ri JOIN chat_turns rt ON rt.id = ri.turn_id
					WHERE ri.chat_id = chats.id AND ri.kind = 'user' AND json_valid(CAST(ri.body AS TEXT))
					AND json_extract(CAST(ri.body AS TEXT), '$.run.runId') IN (SELECT value FROM json_each(?)))
				ORDER BY 1 DESC LIMIT 1), 0) END,
			quiet = ? WHERE environment_id = ? AND id = ?`, quiet, ids(runIDs), quiet, envID, chatID)
		return err
	})
}

// RoutineThread reports whether c is a routine's thread (docs/teammates.md#scheduled-tasks): a
// task's thread or a teammate's check-in thread, a run's chat whose title is set (Studio sets
// it when it makes the thread: chat.Service.CreateRun with thread, CreateHeartbeat with a
// title; migration 112 for task threads made before), a long-lived conversation the user works
// in too. A run's or a check-in's chat of its own is no thread.
// The user's turns in a thread count as a chat's for notifications, memory, the Lead and
// activity; its runs' turns stay runs'.
func (c Chat) RoutineThread() bool { return (c.Heartbeat || c.TaskID != "") && c.TitleSet }

// runTurn is true for turn t (chat_turns t) of a run's chat that a run started: the chat's first
// turn, or one whose own message carries run (a task's run, Run now included, a check-in, or
// Studio's /compact).
const runTurn = `(t.seq = 1 OR IFNULL((SELECT json_extract(CAST(i.body AS TEXT), '$.run') IS NOT NULL FROM chat_items i
	WHERE i.turn_id = t.id AND i.kind = 'user' AND json_valid(CAST(i.body AS TEXT)) ORDER BY i.seq LIMIT 1), 0))`

// runsTurn is true for turn t of chat c, a run's chat, that is a run's, not the user's: any turn
// of a task's or a check-in's chat of its own, a run's turn in a routine's thread.
const runsTurn = `(c.title_set = 0 OR ` + runTurn + `)`

// scheduledTurn is true for turn t of chat c that no one started: a run's turn of a task's or a
// check-in's chat (runsTurn).
const scheduledTurn = `((c.task_id != '' OR c.heartbeat = 1) AND ` + runsTurn + `)`

// RunTurn reports whether turn turnID of a run's chat is a run's (runTurn), not the user's.
func (s *Store) RunTurn(ctx context.Context, chatID, turnID string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, "SELECT "+runTurn+" FROM chat_turns t WHERE t.chat_id = ? AND t.id = ?", chatID, turnID).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return ok, err
}

// RunTurns lists the IDs of the turns of a run's chat that runs started.
func (s *Store) RunTurns(ctx context.Context, chatID string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT t.id FROM chat_turns t WHERE t.chat_id = ? AND "+runTurn, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
