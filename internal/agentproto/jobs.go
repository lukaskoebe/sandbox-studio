package agentproto

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// Jobs (docs/agent-cli.md#jobs) are long-running programs an agent starts with `studio job
// start`, such as a dev server or a watcher: the guest agent runs each as the agent user in a
// process group of its own, apart from the chat's agent, and keeps its output. Studio records
// them and tells the chat that started one when it exits. They are no services: nothing starts
// one again after it exits or when the computer starts.
const (
	// KindJobStart (host → guest): the host writes a JobStart line; the guest starts the job
	// and replies with its JobState or an Error.
	KindJobStart = "job-start"
	// KindJobStop (host → guest): the host writes a JobRef line; the guest stops the job's
	// process group, SIGTERM and SIGKILL after a grace, and replies with its JobState once it
	// ended, or an Error.
	KindJobStop = "job-stop"
	// KindJobLog (host → guest): the host writes a JobLogRequest line; the guest replies with
	// one JobLog line.
	KindJobLog = "job-log"
	// KindJobWatch (host → guest): the host writes {}; the guest writes a JobStates line at
	// once and another on each change, until either side closes the stream.
	KindJobWatch = "job-watch"
)

// Call methods of `studio job`. They are no MCP tools: only the command makes them.
const (
	MethodJobStart   = "job_start"
	MethodJobList    = "job_list"
	MethodJobLogs    = "job_logs"
	MethodJobStop    = "job_stop"
	MethodJobRestart = "job_restart"
)

// Limits of jobs.
const (
	// MaxJobs is how many jobs a computer runs at once.
	MaxJobs = 16
	// MaxJobsKept is how many ended jobs the guest keeps, newest, for a Studio that missed
	// their end.
	MaxJobsKept = 32
	// MaxJobName bounds a job's name.
	MaxJobName = 40
	// MaxJobCommand bounds a job's command, its words together.
	MaxJobCommand = 8 << 10
	// JobRing is how much of a job's output the guest keeps in memory, its tail.
	JobRing = 256 << 10
	// MaxJobLog is how much output one JobLog carries.
	MaxJobLog = 64 << 10
	// JobLogMax caps a job's log file; past it the file starts over.
	JobLogMax = 8 << 20
)

// JobLogDir holds each job's log file in the guest, <name>.log, which the agent user can read.
const JobLogDir = "/var/log/studio/jobs"

// JobLogFile is the log file of the job name.
func JobLogFile(name string) string { return path.Join(JobLogDir, name+".log") }

// The states of a job in the guest.
const (
	JobRunning = "running"
	JobExited  = "exited"
)

// JobStart is the body of a KindJobStart stream.
type JobStart struct {
	// ID is Studio's ID of the job; Name is unique among the computer's running jobs.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Command is one shell command line, run with bash -lc, or a program and its arguments.
	Command []string `json:"command"`
	// Dir is the absolute directory the job starts in; empty is the agent user's home.
	Dir string `json:"dir,omitempty"`
}

// Check reports what makes j unfit to start.
func (j JobStart) Check() error {
	if j.ID == "" {
		return errors.New("a job needs an ID")
	}
	if !ValidJobName(j.Name) {
		return fmt.Errorf("%q is no job name: use letters, digits, dot, dash and underscore, up to %d", j.Name, MaxJobName)
	}
	return CheckJobCommand(j.Command, j.Dir)
}

// CheckJobCommand reports what makes a job's command or directory unfit.
func CheckJobCommand(command []string, dir string) error {
	if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
		return errors.New("a job needs a command")
	}
	n := 0
	for _, w := range command {
		if strings.ContainsRune(w, 0) {
			return errors.New("a job's command has a NUL byte")
		}
		n += len(w) + 1
	}
	if n > MaxJobCommand {
		return fmt.Errorf("a job's command is longer than %d bytes", MaxJobCommand)
	}
	if dir != "" && !path.IsAbs(dir) {
		return fmt.Errorf("a job's directory must be absolute, not %q", dir)
	}
	return nil
}

// ValidJobName reports whether s names a job: letters, digits, '.', '-' and '_', not starting
// with a dot.
func ValidJobName(s string) bool {
	if s == "" || len(s) > MaxJobName || s[0] == '.' {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

// JobName makes a job's name from its command, when the agent gave none: the program's base
// name, or a shell line's first word, cut to what a name may hold.
func JobName(command []string) string {
	first := ""
	if len(command) > 0 {
		first = command[0]
	}
	if len(command) == 1 {
		if f := strings.Fields(first); len(f) > 0 {
			first = f[0]
		}
	}
	first = path.Base(first)
	var b strings.Builder
	for _, r := range first {
		if b.Len() >= MaxJobName {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	name := strings.TrimLeft(b.String(), ".")
	if name == "" {
		return "job"
	}
	return name
}

// JobRef names a job by Studio's ID.
type JobRef struct {
	ID string `json:"id"`
}

// JobState is how a job stands in the guest.
type JobState struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"` // JobRunning or JobExited
	// Code is the exit code of an exited job; -1 when a signal ended it.
	Code   int    `json:"code"`
	Signal string `json:"signal,omitempty"`
	// Stopped says a KindJobStop ended it.
	Stopped bool `json:"stopped,omitempty"`
	// Error is why it didn't start, for a job that exited without running.
	Error   string `json:"error,omitempty"`
	Started int64  `json:"started"`
	Ended   int64  `json:"ended,omitempty"`
}

// JobStates is a line of a KindJobWatch stream: every job the guest knows, running ones and
// the MaxJobsKept that ended last.
type JobStates struct {
	Jobs []JobState `json:"jobs"`
	// Clock is the guest's time of the line, in Unix seconds.
	Clock int64 `json:"clock"`
}

// JobLogRequest asks for a job's output from byte From of all it wrote, at most Max bytes. A
// negative From asks for the last Max bytes.
type JobLogRequest struct {
	ID   string `json:"id"`
	From int64  `json:"from"`
	Max  int    `json:"max,omitempty"`
}

// JobLog is a piece of a job's output, as plain text: terminal escapes left out.
type JobLog struct {
	Output string `json:"output"`
	// From and To are the byte offsets of Output in all the job wrote, To the next to ask
	// for; From is past the asked one when the guest no longer keeps that.
	From int64 `json:"from"`
	To   int64 `json:"to"`
	// Running says the job still runs, so more may come.
	Running bool `json:"running"`
}

// JobStartParams are the arguments of MethodJobStart.
type JobStartParams struct {
	Name    string   `json:"name,omitempty"`
	Command []string `json:"command"`
	Dir     string   `json:"dir,omitempty"`
	// Port is the port the job serves on, which Studio shows with it.
	Port  int  `json:"port,omitempty"`
	Quiet bool `json:"quiet,omitempty"`
	// AfterTurn has the news of its end wait for the chat's running turn to end instead of going
	// into it.
	AfterTurn bool `json:"afterTurn,omitempty"`
	// Steer is what a guest agent from before AfterTurn sends for the default.
	Steer bool `json:"steer,omitempty"`
	// Restart is when the job starts again: never (the default), on-failure or always.
	Restart string `json:"restart,omitempty"`
	// Retries is how often in a row it starts again after it exits; nil for Studio's default.
	Retries *int `json:"retries,omitempty"`
	// Keep is what a guest agent from before Restart sends for on-failure.
	Keep bool `json:"keep,omitempty"`
}

// JobNameParams name a job of the computer, by name or ID, for MethodJobStop and
// MethodJobRestart.
type JobNameParams struct {
	Name string `json:"name"`
	// Force stops or restarts a job another chat started, which is refused without it.
	Force bool `json:"force,omitempty"`
}

// JobLogsParams are the arguments of MethodJobLogs.
type JobLogsParams struct {
	Name string `json:"name"`
	From int64  `json:"from"`
	Max  int    `json:"max,omitempty"`
}

// JobInfo is a job as `studio job` prints it.
type JobInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Command []string `json:"command"`
	Dir     string   `json:"dir,omitempty"`
	Port    int      `json:"port,omitempty"`
	Quiet   bool     `json:"quiet,omitempty"`
	Steer   bool     `json:"steer,omitempty"`
	// Restart is when it starts again, empty for never, Retries how often in a row at most, and
	// Attempt which of those this run is.
	Restart string `json:"restart,omitempty"`
	Retries int    `json:"retries,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	// State is running, exited, stopped or ended; Code is an exited job's exit code.
	State string `json:"state"`
	Code  *int   `json:"code,omitempty"`
	// StoppedBy is user or agent, for a stopped job; EndReason is computer or gone, for an
	// ended one.
	StoppedBy string `json:"stoppedBy,omitempty"`
	EndReason string `json:"endReason,omitempty"`
	Chat      string `json:"chat,omitempty"`
	// Owner is whose job it is, in a list: this chat, or the other chat's title; empty when no
	// chat of the computer started it.
	Owner   string `json:"owner,omitempty"`
	Started int64  `json:"started"`
	Ended   int64  `json:"ended,omitempty"`
	// Waits is computer or retry for an ended job that starts again; RetryAt is when.
	Waits   string `json:"waits,omitempty"`
	RetryAt int64  `json:"retryAt,omitempty"`
	Log     string `json:"log"`
}

// JobLogs is the reply of MethodJobLogs: the piece of output, and the job.
type JobLogs struct {
	JobLog
	Job JobInfo `json:"job"`
}

// JobCommandLine is a job's command as one line, for people: a shell command line as it is,
// a program's words quoted where the shell would need it.
func JobCommandLine(command []string) string {
	if len(command) == 1 {
		return command[0]
	}
	out := make([]string, len(command))
	for i, w := range command {
		if w == "" || strings.ContainsAny(w, " \t\n'\"\\$`;&|<>(){}*?#~") {
			w = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
		out[i] = w
	}
	return strings.Join(out, " ")
}

// Call methods of `studio app` (docs/agent-cli.md#apps).
const (
	MethodAppPropose = "app_propose"
	MethodAppList    = "app_list"
	MethodAppStart   = "app_start"
	MethodAppStop    = "app_stop"
	MethodAppRemove  = "app_remove"
)

// AppIcons are the icons an app may have.
var AppIcons = []string{"app", "book", "calendar", "cart", "chart", "chat", "clock", "code", "database", "file", "gauge", "home", "image",
	"list", "mail", "map", "money", "music", "note", "table", "tool"}
