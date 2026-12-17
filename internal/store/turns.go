package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// A teammate's turn budget: how many turns its agent may start in a day without the user
// (internal/budget). The days are Studio's local dates.

// DefaultTurnBudget is the turns a day a teammate starts with.
const DefaultTurnBudget = 48

// TeammateTurnBudget returns a teammate's turns a day; 0 is no limit.
func (s *Store) TeammateTurnBudget(ctx context.Context, envID, teammateID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT turn_budget FROM teammates WHERE environment_id = ? AND id = ?", envID, teammateID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return n, err
}

// SetTeammateTurnBudget sets a teammate's turns a day; 0 is no limit.
func (s *Store) SetTeammateTurnBudget(ctx context.Context, envID, teammateID string, n int) error {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET turn_budget = ?, updated_at = ? WHERE environment_id = ? AND id = ?",
		n, now(), envID, teammateID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TurnDay is a teammate's turns of one day.
type TurnDay struct {
	TeammateID    string
	EnvironmentID string
	Day           string
	// Turns is how many turns it started; Kinds how many of each kind.
	Turns int
	Kinds map[string]int
	// Extra is the turns the user allowed past the budget that day.
	Extra int
	// ApprovalID is the card that asks the user for more, while one does.
	ApprovalID string
	// Refused is set once the user said not today.
	Refused bool
	// WeekUntil is how many turns that day may have once the teammate used its share of the
	// subscription's week: the ones it had when the user allowed more, and those.
	WeekUntil int
}

const turnDayCols = "teammate_id, environment_id, day, turns, kinds, extra, approval_id, refused, week_until"

func scanTurnDay(row interface{ Scan(...any) error }) (TurnDay, error) {
	var d TurnDay
	var kinds string
	err := row.Scan(&d.TeammateID, &d.EnvironmentID, &d.Day, &d.Turns, &kinds, &d.Extra, &d.ApprovalID, &d.Refused, &d.WeekUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	d.Kinds = map[string]int{}
	if err := json.Unmarshal([]byte(kinds), &d.Kinds); err != nil {
		return d, err
	}
	return d, nil
}

// CountTeammateTurn counts a turn of kind against a teammate's budget for day: limit turns and
// the extra the user allowed, or no limit at 0. overWeek is set once the teammate used its share
// of the week: then only the turns the user allowed since go. ok is false, and nothing counted,
// past either or once the user said not today; d is the day as it stands then.
func (s *Store) CountTeammateTurn(ctx context.Context, envID, teammateID, day, kind string, limit int, overWeek bool) (d TurnDay, ok bool, err error) {
	if overWeek {
		// The day's first turn is held to it too, and its card needs the day to be there.
		if _, err := s.db.ExecContext(ctx, `INSERT INTO teammate_turn_days (teammate_id, day, environment_id, turns, kinds) VALUES (?, ?, ?, 0, '{}')
			ON CONFLICT (teammate_id, day) DO NOTHING`, teammateID, day, envID); err != nil {
			return d, false, err
		}
	}
	d, err = scanTurnDay(s.db.QueryRowContext(ctx, `INSERT INTO teammate_turn_days (teammate_id, day, environment_id, turns, kinds)
		VALUES (?, ?, ?, 1, json_object(?, 1))
		ON CONFLICT (teammate_id, day) DO UPDATE SET turns = turns + 1,
			kinds = json_set(kinds, '$.' || json_quote(?), IFNULL(json_extract(kinds, '$.' || json_quote(?)), 0) + 1)
		WHERE (? = 0 OR refused = 0 AND turns < ? + extra) AND (? = 0 OR refused = 0 AND turns < week_until)
		RETURNING `+turnDayCols, teammateID, day, envID, kind, kind, kind, limit, limit, overWeek))
	if err == nil {
		return d, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return d, false, err
	}
	d, err = s.TeammateTurnDay(ctx, teammateID, day)
	return d, false, err
}

// TeammateTurnDay returns a teammate's turns of day; ErrNotFound before its first.
func (s *Store) TeammateTurnDay(ctx context.Context, teammateID, day string) (TurnDay, error) {
	return scanTurnDay(s.db.QueryRowContext(ctx, "SELECT "+turnDayCols+" FROM teammate_turn_days WHERE teammate_id = ? AND day = ?", teammateID, day))
}

// SetTurnDayApproval records the card that asks the user for more turns on day.
func (s *Store) SetTurnDayApproval(ctx context.Context, teammateID, day, approvalID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE teammate_turn_days SET approval_id = ? WHERE teammate_id = ? AND day = ?", approvalID, teammateID, day)
	return err
}

// TurnAnswer is what became of a turn budget's card: its status and payload, and for its day
// the turns it allows more, or with Refused none more that day.
type TurnAnswer struct {
	EnvironmentID, ApprovalID string
	Status                    string
	Payload                   []byte
	TeammateID, Day           string
	More                      int
	WeekUntil                 int // allows turns past the share of the week up to this many that day
	Refused                   bool
}

// DecideTurnCard settles a turn budget's card and its day together, so no turn finds the card
// answered and its day not yet, and asks again. ErrNotFound if the card was settled already:
// its day then only stops pointing at it.
func (s *Store) DecideTurnCard(ctx context.Context, a TurnAnswer) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	decided := decideApprovalPayloadTx(ctx, tx, a.EnvironmentID, a.ApprovalID, a.Status, a.Payload)
	if errors.Is(decided, ErrNotFound) {
		a.More, a.WeekUntil, a.Refused = 0, 0, false
	} else if decided != nil {
		return decided
	}
	if _, err := tx.ExecContext(ctx, `UPDATE teammate_turn_days SET extra = extra + ?, week_until = MAX(week_until, ?), refused = MAX(refused, ?),
		approval_id = CASE WHEN approval_id = ? AND ? = 'approved' THEN '' ELSE approval_id END
		WHERE teammate_id = ? AND day = ?`, a.More, a.WeekUntil, a.Refused, a.ApprovalID, a.Status, a.TeammateID, a.Day); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return decided
}

// AskingTurnDays lists the days, before a day, whose card still points at a card: the cards
// to close as their day is over.
func (s *Store) AskingTurnDays(ctx context.Context, before string) ([]TurnDay, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+turnDayCols+" FROM teammate_turn_days WHERE approval_id != '' AND day < ?", before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnDay
	for rows.Next() {
		d, err := scanTurnDay(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ForgetTurnDayApproval stops day pointing at its card, once the card is closed.
func (s *Store) ForgetTurnDayApproval(ctx context.Context, teammateID, day, approvalID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE teammate_turn_days SET approval_id = '' WHERE teammate_id = ? AND day = ? AND approval_id = ?",
		teammateID, day, approvalID)
	return err
}

// PruneTurnDays deletes the days before a day: the budget counts today's turns only.
func (s *Store) PruneTurnDays(ctx context.Context, before string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM teammate_turn_days WHERE day < ? AND approval_id = ''", before)
	return err
}

// ApproveTaskSchedule settles a task.schedule card with payload and gives its task the
// schedule it proposed, in one: sched (nil takes the schedule away) going to sandboxID, next
// its first run, counting runs anew; by is who set it. check sees the task as it is then, with
// how many other tasks of its teammate have a schedule and aren't done, inside the transaction
// (so it must not use the store): an error from it refuses the decision, and nothing changes.
// ErrNotFound if the card was settled already, or the task is gone.
func (s *Store) ApproveTaskSchedule(ctx context.Context, envID, approvalID string, payload []byte, t Task, check func(now Task, scheduled int) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := decideApprovalPayloadTx(ctx, tx, envID, approvalID, StatusApproved, payload); err != nil {
		return err
	}
	// The write above holds the database's write lock: the task can't change before the commit.
	cur, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskCols+" FROM teammate_tasks WHERE environment_id = ? AND teammate_id = ? AND id = ?",
		envID, t.TeammateID, t.ID))
	if err != nil {
		return err
	}
	var scheduled int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM teammate_tasks WHERE environment_id = ? AND teammate_id = ?
		AND schedule IS NOT NULL AND status != 'done' AND id != ?`, envID, t.TeammateID, t.ID).Scan(&scheduled); err != nil {
		return err
	}
	if err := check(cur, scheduled); err != nil {
		return err
	}
	schedule, sandbox, next, err := scheduleArgs(t)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE teammate_tasks SET schedule = ?, sandbox_id = ?, next_run_at = ?, schedule_runs = 0,
		schedule_by = ?, updated_at = ? WHERE environment_id = ? AND teammate_id = ? AND id = ?`,
		schedule, sandbox, next, scheduleBy(t), now(), envID, t.TeammateID, t.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}
