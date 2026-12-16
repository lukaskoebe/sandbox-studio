package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// The states of a job (docs/agent-cli.md#jobs). A running one runs in its computer; the others
// ended.
const (
	JobRunning = "running"
	JobExited  = "exited"  // its program exited by itself, with ExitCode
	JobStopped = "stopped" // the user or its agent stopped it (StoppedBy)
	JobEnded   = "ended"   // it ended without exiting by itself or being stopped (EndReason)
)

// Who stopped a job.
const (
	JobByUser  = "user"
	JobByAgent = "agent"
)

// Why a job ended.
const (
	JobEndComputer = "computer" // its computer stopped: the user or Studio stopped it
	// JobEndUnexpected: its computer stopped without a stop from Studio, as when the host's
	// out-of-memory killer ends the VM (sandboxes.StopUnexpected).
	JobEndUnexpected = "unexpected"
	JobEndGone       = "gone" // its guest agent no longer knew it: it or the computer restarted
)

// Where the news of a job's end went.
const (
	JobNewsChat = "chat" // a message into the chat that started it
	JobNewsHome = "home" // a card on Home, as no chat could take it
	JobNewsNone = "none" // nobody is told: --quiet, stopped, or its computer stopped
)

// Job is a long-running program an agent started with `studio job start`, which the guest
// agent runs apart from the chat's agent.
type Job struct {
	ID            string    `json:"id"`
	EnvironmentID string    `json:"environmentId"`
	SandboxID     string    `json:"sandboxId"`
	Name          string    `json:"name"`
	Command       []string  `json:"command" doc:"One shell command line, or a program and its arguments"`
	Dir           string    `json:"dir,omitempty" doc:"The directory it started in"`
	Port          int       `json:"port,omitempty" doc:"The port it serves on, as its agent said"`
	Quiet         bool      `json:"quiet,omitempty" doc:"Its end tells no chat"`
	Steer         bool      `json:"steer,omitempty" doc:"The news of its end goes into the running turn, where the agent takes messages mid-turn"`
	Keep          bool      `json:"keep,omitempty" doc:"It starts again with its computer. An ended job with it waits for that"`
	ChatID        string    `json:"chatId,omitempty" doc:"The chat whose agent started it; empty for one started from a terminal"`
	TeammateID    string    `json:"teammateId,omitempty"`
	State         string    `json:"state" enum:"running,exited,stopped,ended"`
	ExitCode      int       `json:"exitCode" doc:"An exited job's exit code; -1 when a signal ended it"`
	Signal        string    `json:"signal,omitempty" doc:"The signal that ended it, such as SIGKILL"`
	StoppedBy     string    `json:"stoppedBy,omitempty" enum:"user,agent"`
	EndReason     string    `json:"endReason,omitempty" enum:"computer,unexpected,gone" doc:"Why an ended job ended: its computer stopped, its computer stopped unexpectedly (no stop from Studio), or its guest agent no longer knew it"`
	News          string    `json:"news,omitempty" enum:"chat,home,none" doc:"Where the news of its end went"`
	StartedAt     time.Time `json:"startedAt"`
	EndedAt       time.Time `json:"endedAt,omitzero"`
}

// Running reports whether the job still runs.
func (j Job) Running() bool { return j.State == JobRunning }

// Waiting reports whether the job ended with its computer and starts again with it.
func (j Job) Waiting() bool { return j.State == JobEnded && j.Keep }

const jobCols = "id, environment_id, sandbox_id, name, command, dir, port, quiet, chat_id, teammate_id, state, exit_code, signal, stopped_by, " +
	"end_reason, news, started_at, ended_at, steer, keep"

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var command string
	var quiet bool
	var started, ended int64
	err := row.Scan(&j.ID, &j.EnvironmentID, &j.SandboxID, &j.Name, &command, &j.Dir, &j.Port, &quiet, &j.ChatID, &j.TeammateID, &j.State,
		&j.ExitCode, &j.Signal, &j.StoppedBy, &j.EndReason, &j.News, &started, &ended, &j.Steer, &j.Keep)
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	if err != nil {
		return j, err
	}
	_ = json.Unmarshal([]byte(command), &j.Command)
	j.Quiet, j.StartedAt, j.EndedAt = quiet, time.Unix(started, 0), unixOrZero(ended)
	return j, nil
}

// CreateJob records a job that starts now, as running.
func (s *Store) CreateJob(ctx context.Context, j Job) error {
	command, err := json.Marshal(j.Command)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO jobs ("+jobCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'running', 0, '', '', '', '', ?, 0, ?, ?)`,
		j.ID, j.EnvironmentID, j.SandboxID, j.Name, string(command), j.Dir, j.Port, j.Quiet, j.ChatID, j.TeammateID, j.StartedAt.Unix(), j.Steer, j.Keep)
	return err
}

// DeleteJob forgets a job, one that never started.
func (s *Store) DeleteJob(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM jobs WHERE id = ?", id)
	return err
}

// Job returns a job of an environment.
func (s *Store) Job(ctx context.Context, envID, id string) (Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, "SELECT "+jobCols+" FROM jobs WHERE environment_id = ? AND id = ?", envID, id))
}

// SandboxJob returns the job of a computer that name names: its ID, or the name of its newest
// job, a running one first.
func (s *Store) SandboxJob(ctx context.Context, sandboxID, name string) (Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, "SELECT "+jobCols+` FROM jobs WHERE sandbox_id = ? AND (id = ? OR name = ?)
		ORDER BY id = ? DESC, state = 'running' DESC, started_at DESC, rowid DESC LIMIT 1`, sandboxID, name, name, name))
}

// JobFilter picks jobs: of a computer, of a chat, running ones only. Empty fields pick all.
type JobFilter struct {
	SandboxID string
	ChatID    string
	Running   bool
	// Since leaves out the jobs that ended before it, but not those that wait for their computer.
	Since time.Time
}

// Jobs lists an environment's jobs, running ones first, newest first, at most limit.
func (s *Store) Jobs(ctx context.Context, envID string, f JobFilter, limit int) ([]Job, error) {
	q := "SELECT " + jobCols + " FROM jobs WHERE environment_id = ?"
	args := []any{envID}
	if f.SandboxID != "" {
		q += " AND sandbox_id = ?"
		args = append(args, f.SandboxID)
	}
	if f.ChatID != "" {
		q += " AND chat_id = ?"
		args = append(args, f.ChatID)
	}
	if f.Running {
		q += " AND state = 'running'"
	}
	if !f.Since.IsZero() {
		q += " AND (state = 'running' OR state = 'ended' AND keep = 1 OR ended_at >= ?)"
		args = append(args, f.Since.Unix())
	}
	q += " ORDER BY state = 'running' DESC, started_at DESC, rowid DESC LIMIT ?"
	return s.queryJobs(ctx, q, append(args, limit)...)
}

// RunningJobs lists the running jobs of a computer, or of every computer for "".
func (s *Store) RunningJobs(ctx context.Context, sandboxID string) ([]Job, error) {
	if sandboxID == "" {
		return s.queryJobs(ctx, "SELECT "+jobCols+" FROM jobs WHERE state = 'running' ORDER BY started_at")
	}
	return s.queryJobs(ctx, "SELECT "+jobCols+" FROM jobs WHERE sandbox_id = ? AND state = 'running' ORDER BY started_at", sandboxID)
}

// WaitingJobs lists the jobs of a computer that ended with it and start again with it, oldest
// first.
func (s *Store) WaitingJobs(ctx context.Context, sandboxID string) ([]Job, error) {
	return s.queryJobs(ctx, "SELECT "+jobCols+" FROM jobs WHERE sandbox_id = ? AND state = 'ended' AND keep = 1 ORDER BY started_at, rowid", sandboxID)
}

// DropJobKeep has an ended job no longer start again with its computer. It reports whether it
// would have.
func (s *Store) DropJobKeep(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE jobs SET keep = 0 WHERE id = ? AND keep = 1 AND state != 'running'", id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RenewJobNews has the end of a job that told nobody told after all.
func (s *Store) RenewJobNews(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE jobs SET news = '' WHERE id = ? AND state != 'running'", id)
	return err
}

func (s *Store) queryJobs(ctx context.Context, q string, args ...any) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// JobEnd is how a job ended.
type JobEnd struct {
	State     string // JobExited, JobStopped or JobEnded
	ExitCode  int
	Signal    string
	StoppedBy string
	EndReason string
	// News is JobNewsNone for an end that tells nobody, else empty until it went somewhere.
	News string
	At   time.Time
}

// EndJob ends a running job as e says. It reports whether this call ended it, so its end is
// recorded once.
func (s *Store) EndJob(ctx context.Context, id string, e JobEnd) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, exit_code = ?, signal = ?, stopped_by = ?, end_reason = ?, news = ?, ended_at = ?
		WHERE id = ? AND state = 'running'`, e.State, e.ExitCode, e.Signal, e.StoppedBy, e.EndReason, e.News, e.At.Unix(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ClaimJobNews records where the news of a job's end went, unless it went somewhere already.
func (s *Store) ClaimJobNews(ctx context.Context, id, to string) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE jobs SET news = ? WHERE id = ? AND news = '' AND state != 'running'", to, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UnsentJobNews lists the jobs that ended with news for someone that went nowhere yet, in
// every environment, oldest first.
func (s *Store) UnsentJobNews(ctx context.Context) ([]Job, error) {
	return s.queryJobs(ctx, "SELECT "+jobCols+" FROM jobs WHERE state != 'running' AND news = '' ORDER BY ended_at")
}

// PruneJobs deletes the jobs that ended before before, but not those that wait for their computer.
func (s *Store) PruneJobs(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM jobs WHERE state != 'running' AND NOT (state = 'ended' AND keep = 1) AND ended_at < ?", before.Unix())
	return err
}
