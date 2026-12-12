package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/cron"
)

// Task states.
const (
	TaskOpen       = "open"
	TaskInProgress = "in_progress"
	TaskDone       = "done"
)

// Task creators: the user, or the teammate through its task_create tool.
const (
	TaskByUser     = "user"
	TaskByTeammate = "teammate"
)

// ErrTooLarge refuses a write that would make a task's details larger than its limit.
var ErrTooLarge = errors.New("too large")

// Task is an item of a teammate's task list (docs/teammates.md). Details are markdown.
type Task struct {
	ID            string    `json:"id"`
	EnvironmentID string    `json:"-"`
	TeammateID    string    `json:"teammateId"`
	Title         string    `json:"title"`
	Details       string    `json:"details,omitempty"`
	Status        string    `json:"status" enum:"open,in_progress,done"`
	Due           string    `json:"due,omitempty" doc:"A day, YYYY-MM-DD"`
	CreatedBy     string    `json:"createdBy" enum:"user,teammate" doc:"teammate: the teammate created it for itself"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
	// Schedule runs the task at its times, in its thread (RunChatID); nil for none.
	Schedule  *TaskSchedule `json:"schedule,omitempty"`
	SandboxID string        `json:"sandboxId,omitempty" doc:"The sandbox the runs go to; empty for the teammate's latest"`
	NextRunAt *time.Time    `json:"nextRunAt,omitempty" doc:"When the schedule runs the task next; absent while it is paused or has no time left"`
	LastRun   *TaskRun      `json:"lastRun,omitempty" doc:"The latest logged run"`
	// ScheduleRuns counts the runs the schedule started, for one that ends after a number of
	// runs. Run now doesn't count.
	ScheduleRuns int `json:"scheduleRuns,omitempty" doc:"The runs the schedule started so far; Run now doesn't count"`
	// ScheduleBy says who set the schedule: the user, or the teammate through a task.schedule
	// card the user allowed, which pins it to the proposing computer (SandboxID).
	ScheduleBy string `json:"scheduleBy,omitempty" enum:"user,teammate" doc:"Who set the schedule: teammate for one the user allowed on its card, pinned to the computer that proposed it"`
	// RepoName is the task's folder in its teammate's Studio repository, tasks/<name>/, once
	// the teammate's settings live there.
	RepoName string `json:"repoName,omitempty" doc:"The task's folder in the teammate's Studio repository, tasks/<name>/, while its settings live there"`
	// RunChatID is the thread the task's runs continue, for a schedule whose thread is "same";
	// empty until its first run, and once the chat is deleted.
	RunChatID string `json:"runChatId,omitempty" doc:"The chat the task's runs continue, for a schedule whose thread is same; absent until the first run opens it"`
}

// Schedule repeats.
const (
	RepeatOnce  = "once"
	RepeatDays  = "days"
	RepeatHours = "hours"
	// RepeatCron runs at the times of a cron line (Cron): a schedule file that the schedule
	// dialog's shapes don't fit.
	RepeatCron = "cron"
)

// TaskSchedule is when a task runs, in the Studio host's local time: once at Date and Time, on
// Days at Time, or every EveryHours hours from FromHour while the hour is before ToHour.
type TaskSchedule struct {
	Repeat     string   `json:"repeat" enum:"once,days,hours,cron"`
	Date       string   `json:"date,omitempty" doc:"once: the day, YYYY-MM-DD"`
	Time       string   `json:"time,omitempty" doc:"once and days: the local time, HH:MM"`
	Days       []string `json:"days,omitempty" enum:"mon,tue,wed,thu,fri,sat,sun" doc:"days: the weekdays it runs on"`
	EveryHours int      `json:"everyHours,omitempty" minimum:"1" maximum:"24" doc:"hours: the hours between runs"`
	FromHour   int      `json:"fromHour,omitempty" minimum:"0" maximum:"23" doc:"hours: the local hour of the first run"`
	ToHour     int      `json:"toHour,omitempty" minimum:"1" maximum:"24" doc:"hours: the local hour the runs stop before"`
	Paused     bool     `json:"paused,omitempty" doc:"Keeps the schedule and stops the runs"`
	// Until and Runs end the schedule: after its last run on that day, or after that many
	// runs. Quiet runs tell the user only when they changed something.
	Until string `json:"until,omitempty" doc:"The last day it runs, YYYY-MM-DD; empty for no last day"`
	Runs  int    `json:"runs,omitempty" minimum:"0" maximum:"1000" doc:"How many runs it starts before it ends; 0 for no limit"`
	Quiet bool   `json:"quiet,omitempty" doc:"Only tell the user when something changed: a run that raised no card, made no write call, pushed nothing and changed no files is marked quiet and isn't news"`
	// Model is the model the runs' chats start on, one the teammate offers; empty for its
	// default. A model it no longer offers runs on the default.
	Model string `json:"model,omitempty" maxLength:"200" doc:"The model the runs start on, one the teammate offers; empty for its default"`
	// Cron is the line of a cron schedule; JitterMinutes the most a run moves from its set
	// time, nil for Studio's usual (both from a schedule file of a Studio repository).
	Cron          string `json:"cron,omitempty" maxLength:"200" doc:"cron: the five fields (minute hour day month weekday), in Studio's time, as a schedule file in the teammate's Studio repository says"`
	JitterMinutes *int   `json:"jitterMinutes,omitempty" minimum:"0" maximum:"60" doc:"The most a run moves from its set time, in minutes; absent for Studio's usual: up to 20 later for runs every few hours, up to 10 earlier for set times"`
	// Text is a cron schedule in words, as Studio reads it: "at 07:30 on Monday to Friday".
	Text string `json:"text,omitempty" readOnly:"true" doc:"cron: the schedule in words, as Studio reads the line; read-only"`
	// Thread is where the runs go: ThreadSame (also "") continues the task's one thread, and
	// the agent's conversation with it; ThreadNew opens a chat for each run.
	Thread string `json:"thread,omitempty" enum:"same,new" doc:"same (the default, also when absent): every run continues the task's one thread and the agent's conversation, compacted when it gets long; new: every run opens a chat of its own"`
}

// Where a schedule's runs go (TaskSchedule.Thread).
const (
	ThreadSame = "same"
	ThreadNew  = "new"
)

// NewThreads reports whether every run of the schedule opens a chat of its own.
func (s *TaskSchedule) NewThreads() bool { return s != nil && s.Thread == ThreadNew }

// Repeats reports whether the schedule runs more than once.
func (s *TaskSchedule) Repeats() bool { return s != nil && s.Repeat != RepeatOnce }

// Task run outcomes.
const (
	RunStarted = "started"
	RunQueued  = "queued" // in its thread's queue, behind the turn that runs there
	RunDone    = "done"
	RunSkipped = "skipped"
	RunMissed  = "missed"
)

// TaskRun is a logged run of a scheduled task.
type TaskRun struct {
	ID            string     `json:"id"`
	EnvironmentID string     `json:"-"`
	TeammateID    string     `json:"teammateId"`
	TaskID        string     `json:"taskId"`
	DueAt         *time.Time `json:"dueAt,omitempty" doc:"The scheduled time; absent for a run started with Run now"`
	At            time.Time  `json:"at"`
	Outcome       string     `json:"outcome" enum:"started,queued,done,skipped,missed" doc:"done: the teammate marked the run's work done; queued: the run waits in its thread's queue for the turn that runs there"`
	Reason        string     `json:"reason,omitempty" doc:"Why the run was skipped or missed"`
	ChatID        string     `json:"chatId,omitempty" doc:"The chat the run started"`
	Quiet         bool       `json:"quiet,omitempty" doc:"The run of a quiet schedule changed nothing: no card, write call, push or file change"`
	// TurnSeq is the turn of the chat the run went into: its own, or the running one it was
	// sent into; 0 while it waits in the chat's queue, and for runs from before.
	TurnSeq int `json:"turnSeq,omitempty" doc:"The turn of its chat the run went into"`
}

const taskCols = "id, environment_id, teammate_id, title, details, status, due, created_by, created_at, updated_at, IFNULL(schedule, ''), IFNULL(sandbox_id, ''), next_run_at, schedule_runs, schedule_by, repo_name, IFNULL(run_chat_id, '')"

func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var created, updated int64
	var schedule string
	var next sql.NullInt64
	err := row.Scan(&t.ID, &t.EnvironmentID, &t.TeammateID, &t.Title, &t.Details, &t.Status, &t.Due, &t.CreatedBy, &created, &updated,
		&schedule, &t.SandboxID, &next, &t.ScheduleRuns, &t.ScheduleBy, &t.RepoName, &t.RunChatID)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.CreatedAt, t.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	if schedule != "" {
		t.Schedule = &TaskSchedule{}
		if err := json.Unmarshal([]byte(schedule), t.Schedule); err != nil {
			return t, err
		}
		if t.Schedule.Repeat == RepeatCron {
			if e, err := cron.Parse(t.Schedule.Cron); err == nil {
				t.Schedule.Text = e.Describe()
			}
		}
	}
	if next.Valid {
		at := time.Unix(next.Int64, 0)
		t.NextRunAt = &at
	}
	if t.Schedule == nil {
		t.ScheduleBy = ""
	}
	return t, nil
}

// scheduleArgs are a task's schedule, sandbox and next run as the columns keep them.
func scheduleArgs(t Task) (schedule, sandbox, next any, err error) {
	if t.Schedule != nil {
		stored := *t.Schedule
		stored.Text = "" // said anew from the line as it is read
		b, err := json.Marshal(stored)
		if err != nil {
			return nil, nil, nil, err
		}
		schedule = string(b)
	}
	if t.NextRunAt != nil {
		next = t.NextRunAt.Unix()
	}
	return schedule, nullable(t.SandboxID), next, nil
}

// scheduleBy is who set t's schedule as the column keeps it: the user unless the teammate did.
func scheduleBy(t Task) string {
	if t.Schedule != nil && t.ScheduleBy == TaskByTeammate {
		return TaskByTeammate
	}
	return TaskByUser
}

// CreateTask inserts t, a task of its teammate, with a new ID unless it has one.
func (s *Store) CreateTask(ctx context.Context, t Task) (Task, error) {
	if t.ID == "" {
		t.ID = NewID()
	}
	at := now()
	schedule, sandbox, next, err := scheduleArgs(t)
	if err != nil {
		return t, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO teammate_tasks (id, environment_id, teammate_id, title, details, status, due, created_by,
		created_at, updated_at, schedule, sandbox_id, next_run_at, schedule_by, repo_name) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.EnvironmentID, t.TeammateID, t.Title, t.Details, t.Status, t.Due, t.CreatedBy, at, at, schedule, sandbox, next, scheduleBy(t), t.RepoName)
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY") {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	return s.Task(ctx, t.EnvironmentID, t.ID)
}

// Task returns one task of an environment, with its last run.
func (s *Store) Task(ctx context.Context, envID, id string) (Task, error) {
	t, err := scanTask(s.db.QueryRowContext(ctx, "SELECT "+taskCols+" FROM teammate_tasks WHERE environment_id = ? AND id = ?", envID, id))
	if err != nil {
		return t, err
	}
	last, err := s.lastRuns(ctx, "r.environment_id = ? AND r.task_id = ?", envID, id)
	if run, ok := last[t.ID]; ok {
		t.LastRun = &run
	}
	return t, err
}

// TeammateTasks lists a teammate's tasks: the ones not done first, then oldest first.
func (s *Store) TeammateTasks(ctx context.Context, envID, teammateID string) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskCols+` FROM teammate_tasks
		WHERE environment_id = ? AND teammate_id = ? ORDER BY status = 'done', created_at, rowid`, envID, teammateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, err := collectTasks(rows)
	if err != nil {
		return nil, err
	}
	last, err := s.lastRuns(ctx, "r.environment_id = ? AND r.teammate_id = ?", envID, teammateID)
	for i := range out {
		if run, ok := last[out[i].ID]; ok {
			out[i].LastRun = &run
		}
	}
	return out, err
}

func collectTasks(rows *sql.Rows) ([]Task, error) {
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DueTasks lists the tasks of every environment whose next run is due at now: the ones with a
// schedule that are not done, earliest first.
func (s *Store) DueTasks(ctx context.Context, at time.Time) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskCols+` FROM teammate_tasks
		WHERE next_run_at IS NOT NULL AND next_run_at <= ? AND schedule IS NOT NULL AND status != 'done' ORDER BY next_run_at, rowid`, at.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectTasks(rows)
}

// ScheduledTasks counts a teammate's tasks that are not done and have a schedule, leaving out
// the task except.
func (s *Store) ScheduledTasks(ctx context.Context, envID, teammateID, except string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM teammate_tasks WHERE environment_id = ? AND teammate_id = ?
		AND schedule IS NOT NULL AND status != 'done' AND id != ?`, envID, teammateID, except).Scan(&n)
	return n, err
}

// UpdateTask replaces the title, details, due, status, schedule, sandbox, next run and run
// count of a task of its teammate.
func (s *Store) UpdateTask(ctx context.Context, t Task) (Task, error) {
	schedule, sandbox, next, err := scheduleArgs(t)
	if err != nil {
		return t, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE teammate_tasks SET title = ?, details = ?, due = ?, status = ?, schedule = ?, sandbox_id = ?,
		next_run_at = ?, schedule_runs = ?, schedule_by = ?, updated_at = ? WHERE environment_id = ? AND teammate_id = ? AND id = ?`,
		t.Title, t.Details, t.Due, t.Status, schedule, sandbox, next, t.ScheduleRuns, scheduleBy(t), now(), t.EnvironmentID, t.TeammateID, t.ID)
	if err != nil {
		return t, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return t, ErrNotFound
	}
	return s.Task(ctx, t.EnvironmentID, t.ID)
}

// SetTaskRepoName gives a task its folder in its teammate's Studio repository; a name is
// given once. ErrExists: another task of the teammate has it.
func (s *Store) SetTaskRepoName(ctx context.Context, envID, id, name string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE teammate_tasks SET repo_name = ? WHERE environment_id = ? AND id = ? AND repo_name = ''", name, envID, id)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("a task named %q: %w", name, ErrExists)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AppendTaskNote adds note to the details of a task of its teammate, after a blank line. The
// details may not grow past limit bytes: ErrTooLarge.
func (s *Store) AppendTaskNote(ctx context.Context, envID, teammateID, id, note string, limit int) (Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	var details string
	err = tx.QueryRowContext(ctx, "SELECT details FROM teammate_tasks WHERE environment_id = ? AND teammate_id = ? AND id = ?",
		envID, teammateID, id).Scan(&details)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, err
	}
	next := note
	if details != "" {
		next = details + "\n\n" + note
	}
	if len(next) > limit {
		return Task{}, ErrTooLarge
	}
	if _, err := tx.ExecContext(ctx, "UPDATE teammate_tasks SET details = ?, updated_at = ? WHERE environment_id = ? AND id = ?",
		next, now(), envID, id); err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	return s.Task(ctx, envID, id)
}

// SetTaskNextRun moves a task's schedule to its next run, or to none with nil.
func (s *Store) SetTaskNextRun(ctx context.Context, envID, id string, next *time.Time) error {
	var at any
	if next != nil {
		at = next.Unix()
	}
	_, err := s.db.ExecContext(ctx, "UPDATE teammate_tasks SET next_run_at = ? WHERE environment_id = ? AND id = ?", at, envID, id)
	return err
}

// MoveTaskNextRun moves a task's schedule from its run at from to next, or to none with nil.
// False means it wasn't at from any more: it was paused, edited or done meanwhile.
func (s *Store) MoveTaskNextRun(ctx context.Context, envID, id string, from time.Time, next *time.Time) (bool, error) {
	var at any
	if next != nil {
		at = next.Unix()
	}
	res, err := s.db.ExecContext(ctx, "UPDATE teammate_tasks SET next_run_at = ? WHERE environment_id = ? AND id = ? AND next_run_at = ?",
		at, envID, id, from.Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ClaimTaskRun moves a task's schedule from its run at from to next, or to none with nil, and
// counts the run, as the run starts. False means it wasn't at from any more.
func (s *Store) ClaimTaskRun(ctx context.Context, envID, id string, from time.Time, next *time.Time) (bool, error) {
	var at any
	if next != nil {
		at = next.Unix()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE teammate_tasks SET next_run_at = ?, schedule_runs = schedule_runs + 1
		WHERE environment_id = ? AND id = ? AND next_run_at = ?`, at, envID, id, from.Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// StartTask marks an open task in progress, as its run starts. Other states stay.
func (s *Store) StartTask(ctx context.Context, envID, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE teammate_tasks SET status = ?, updated_at = ? WHERE environment_id = ? AND id = ? AND status = ?",
		TaskInProgress, now(), envID, id, TaskOpen)
	return err
}

// AddTaskRun logs a run of a task. A run is logged once its message went into its chat, and
// its turn may have ended by then: the run is as quiet as its message says (SetTaskRunsQuiet).
func (s *Store) AddTaskRun(ctx context.Context, r TaskRun) (TaskRun, error) {
	if r.ID == "" {
		r.ID = NewID()
	}
	var due int64
	if r.DueAt != nil {
		due = r.DueAt.Unix()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO task_runs (id, environment_id, teammate_id, task_id, due_at, at, outcome, reason, chat_id, turn_seq, quiet)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, IFNULL(`+runMessageQuiet+`, 0))`, r.ID, r.EnvironmentID, r.TeammateID, r.TaskID, due, r.At.Unix(), r.Outcome, r.Reason, nullable(r.ChatID),
		turnSeq(r.TurnSeq), r.ChatID, r.ID)
	return r, err
}

// runMessageQuiet is the quiet mark of a run's message in its chat, from the parameters chat ID
// and run ID; NULL while there is none.
const runMessageQuiet = `(SELECT json_extract(CAST(i.body AS TEXT), '$.run.quiet') FROM chat_items i WHERE i.chat_id = ? AND i.kind = 'user'
	AND json_valid(CAST(i.body AS TEXT)) AND json_extract(CAST(i.body AS TEXT), '$.run.runId') = ? ORDER BY i.seq LIMIT 1)`

// turnSeq is a run's turn as the column keeps it: NULL for none.
func turnSeq(seq int) any {
	if seq <= 0 {
		return nil
	}
	return seq
}

// UpdateTaskRun rewrites a logged run's outcome, reason, time and chat: a run skipped for a
// reason the user can fix, which started once it was fixed or was missed when its hour passed.
func (s *Store) UpdateTaskRun(ctx context.Context, r TaskRun) error {
	res, err := s.db.ExecContext(ctx, "UPDATE task_runs SET outcome = ?, reason = ?, at = ?, chat_id = ?, turn_seq = ?, quiet = IFNULL("+runMessageQuiet+", quiet) WHERE environment_id = ? AND id = ?",
		r.Outcome, r.Reason, r.At.Unix(), nullable(r.ChatID), turnSeq(r.TurnSeq), r.ChatID, r.ID, r.EnvironmentID, r.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FinishTaskRun logs a task's latest started run done, when the teammate marked its work done.
// It reports whether there was one.
func (s *Store) FinishTaskRun(ctx context.Context, envID, taskID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE task_runs SET outcome = ? WHERE id = (SELECT id FROM task_runs
		WHERE environment_id = ? AND task_id = ? ORDER BY at DESC, rowid DESC LIMIT 1) AND outcome = ?`, RunDone, envID, taskID, RunStarted)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// TaskRuns lists a task's logged runs, newest first, at most limit (default 100).
func (s *Store) TaskRuns(ctx context.Context, envID, taskID string, limit int) ([]TaskRun, error) {
	return s.taskRuns(ctx, "environment_id = ? AND task_id = ?", limit, envID, taskID)
}

// TeammateTaskRuns lists the logged runs of all of a teammate's tasks, newest first, at most
// limit (default 100).
func (s *Store) TeammateTaskRuns(ctx context.Context, envID, teammateID string, limit int) ([]TaskRun, error) {
	return s.taskRuns(ctx, "environment_id = ? AND teammate_id = ?", limit, envID, teammateID)
}

// PruneTaskRuns deletes the runs logged before before, except each task's newest keep, so a
// task keeps its latest run (LastRun).
func (s *Store) PruneTaskRuns(ctx context.Context, before time.Time, keep int) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM task_runs WHERE at < ? AND rowid NOT IN (SELECT rowid FROM
		(SELECT rowid, ROW_NUMBER() OVER (PARTITION BY task_id ORDER BY at DESC, rowid DESC) AS n FROM task_runs) WHERE n <= ?)`,
		before.Unix(), max(keep, 1))
	return err
}

// LastTaskRunOfChat returns the latest logged run that went into a chat.
func (s *Store) LastTaskRunOfChat(ctx context.Context, envID, chatID string) (TaskRun, error) {
	runs, err := s.taskRuns(ctx, "r.environment_id = ? AND r.chat_id = ? AND r.outcome IN (?, ?)", 1, envID, chatID, RunStarted, RunDone)
	if err == nil && len(runs) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return TaskRun{}, err
	}
	return runs[0], nil
}

// SetTaskRunTurn records the turn of its chat a run went into; a queued run left the chat's
// queue, and started.
func (s *Store) SetTaskRunTurn(ctx context.Context, envID, runID string, seq int) error {
	_, err := s.db.ExecContext(ctx, "UPDATE task_runs SET turn_seq = ?, outcome = CASE WHEN outcome = ? THEN ? ELSE outcome END WHERE environment_id = ? AND id = ?",
		turnSeq(seq), RunQueued, RunStarted, envID, runID)
	return err
}

// QueuedTaskRuns lists the runs that wait in their thread's queue, in every environment.
func (s *Store) QueuedTaskRuns(ctx context.Context) ([]TaskRun, error) {
	return s.taskRuns(ctx, "r.outcome = ?", 1000, RunQueued)
}

// SkipQueuedTaskRun logs a run that waited in its thread's queue skipped, with why, unless it
// left the queue meanwhile. It reports whether it did.
func (s *Store) SkipQueuedTaskRun(ctx context.Context, envID, runID, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE task_runs SET outcome = ?, reason = ? WHERE environment_id = ? AND id = ? AND outcome = ?",
		RunSkipped, reason, envID, runID, RunQueued)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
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

// SetTaskRunsQuiet marks runs that went into a chat quiet, or not, with the messages that
// started them in the chat (their body's run.quiet) and the chat itself: a chat is as quiet as
// the latest run that went into it. The chat's rev moves, so its followers see the change.
func (s *Store) SetTaskRunsQuiet(ctx context.Context, envID, chatID string, runIDs []string, quiet bool) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, rev int64) error {
		for _, id := range runIDs {
			if _, err := tx.ExecContext(ctx, "UPDATE task_runs SET quiet = ? WHERE environment_id = ? AND chat_id = ? AND id = ?", quiet, envID, chatID, id); err != nil {
				return err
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

// ids is a list of IDs as a JSON array, for json_each.
func ids(list []string) string {
	b, _ := json.Marshal(list)
	return string(b)
}

// SetTaskRunChat records the thread a task's runs continue; "" forgets it.
func (s *Store) SetTaskRunChat(ctx context.Context, envID, taskID, chatID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE teammate_tasks SET run_chat_id = ? WHERE environment_id = ? AND id = ?", nullable(chatID), envID, taskID)
	return err
}

// RunFacts are what a turn did that the user must see, from Studio's own records: the cards
// it raised, its MCP calls to tools that don't only read, and its pushes.
type RunFacts struct {
	Cards, Writes, Pushes int
}

// Any reports whether there is anything to see.
func (f RunFacts) Any() bool { return f.Cards+f.Writes+f.Pushes > 0 }

// RunFacts counts what happened in a sandbox from from through to: the approvals raised there
// that waited for the user (not the ones decided without asking), the calls of its agents to
// MCP tools that don't say they only read, and the pushes it asked for. They count for any
// chat of the sandbox, so a run is told apart from the user's work only by its time.
func (s *Store) RunFacts(ctx context.Context, envID, sandboxID string, from, to time.Time) (RunFacts, error) {
	var f RunFacts
	a, b := from.Unix(), to.Unix()
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM approvals WHERE environment_id = ? AND sandbox_id = ? AND (
		(created_at BETWEEN ? AND ? AND (decided_at IS NULL OR decided_at != created_at)) OR (status = 'pending' AND updated_at BETWEEN ? AND ?))`,
		envID, sandboxID, a, b, a, b).Scan(&f.Cards)
	if err != nil {
		return f, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mcp_calls c LEFT JOIN mcp_tools t ON t.mcp_id = c.mcp_id AND t.name = c.tool
		WHERE c.sandbox_id = ? AND c.at BETWEEN ? AND ? AND c.status NOT IN ('denied', 'off', 'limited')
		AND IFNULL(json_extract(t.def, '$.annotations.readOnlyHint'), 0) != 1`, sandboxID, a, b).Scan(&f.Writes)
	if err != nil {
		return f, err
	}
	err = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM git_pushes WHERE environment_id = ? AND sandbox_id = ? AND created_at BETWEEN ? AND ?",
		envID, sandboxID, a, b).Scan(&f.Pushes)
	return f, err
}

// RunningTaskChats counts the chats of a task's runs that are running a turn.
func (s *Store) RunningTaskChats(ctx context.Context, envID, taskID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM chats WHERE environment_id = ? AND task_id = ? AND state = ?",
		envID, taskID, ChatRunning).Scan(&n)
	return n, err
}

const taskRunCols = "r.id, r.environment_id, r.teammate_id, r.task_id, r.due_at, r.at, r.outcome, r.reason, IFNULL(r.chat_id, ''), r.quiet, IFNULL(r.turn_seq, 0)"

func scanTaskRun(row interface{ Scan(...any) error }) (TaskRun, error) {
	var r TaskRun
	var due, at int64
	if err := row.Scan(&r.ID, &r.EnvironmentID, &r.TeammateID, &r.TaskID, &due, &at, &r.Outcome, &r.Reason, &r.ChatID, &r.Quiet, &r.TurnSeq); err != nil {
		return r, err
	}
	if due != 0 {
		d := time.Unix(due, 0)
		r.DueAt = &d
	}
	r.At = time.Unix(at, 0)
	return r, nil
}

func (s *Store) taskRuns(ctx context.Context, where string, limit int, args ...any) ([]TaskRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskRunCols+" FROM task_runs r WHERE "+where+" ORDER BY r.at DESC, r.rowid DESC LIMIT ?",
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskRun{}
	for rows.Next() {
		r, err := scanTaskRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// lastRuns returns the latest run of each task that where selects, by task ID.
func (s *Store) lastRuns(ctx context.Context, where string, args ...any) (map[string]TaskRun, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskRunCols+" FROM task_runs r WHERE "+where+` AND r.rowid = (SELECT l.rowid FROM task_runs l
		WHERE l.task_id = r.task_id ORDER BY l.at DESC, l.rowid DESC LIMIT 1)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TaskRun{}
	for rows.Next() {
		r, err := scanTaskRun(rows)
		if err != nil {
			return nil, err
		}
		out[r.TaskID] = r
	}
	return out, rows.Err()
}
