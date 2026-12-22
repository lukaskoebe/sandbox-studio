package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The tools `studio job` calls, in the computer that calls them.

func decode(params json.RawMessage, v any) error {
	if len(params) == 0 {
		return nil
	}
	if err := json.Unmarshal(params, v); err != nil {
		return integrations.ToolError("bad arguments: %v", err)
	}
	return nil
}

// Info is a job as `studio job` shows it.
func Info(j store.Job) agentproto.JobInfo {
	i := agentproto.JobInfo{ID: j.ID, Name: j.Name, Command: j.Command, Dir: j.Dir, Port: j.Port, Quiet: j.Quiet, Steer: j.Steer, State: j.State,
		StoppedBy: j.StoppedBy, EndReason: j.EndReason, Chat: j.ChatID, Started: j.StartedAt.Unix(), Log: agentproto.JobLogFile(j.Name)}
	if j.State == store.JobExited {
		code := j.ExitCode
		i.Code = &code
	}
	if !j.EndedAt.IsZero() {
		i.Ended = j.EndedAt.Unix()
	}
	if j.Restarts() {
		i.Restart, i.Retries, i.Attempt = j.Restart, j.MaxRetries, j.Attempt
	}
	if i.Waits = j.Waits; !j.RetryAt.IsZero() {
		i.RetryAt = j.RetryAt.Unix()
	}
	return i
}

func (s *Service) toolStart(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var p agentproto.JobStartParams
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.Port < 0 || p.Port > 65535 {
		return nil, integrations.ToolError("%d is no port", p.Port)
	}
	if p.Quiet && p.AfterTurn {
		return nil, integrations.ToolError("a quiet job tells the chat nothing: give --quiet or --after-turn")
	}
	restart, retries, err := restartOf(p)
	if err != nil {
		return nil, err
	}
	j := store.Job{ID: store.NewID(), EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Command: p.Command, Dir: p.Dir, Port: p.Port, Quiet: p.Quiet, Steer: !p.Quiet && !p.AfterTurn,
		Restart: restart, MaxRetries: retries, TeammateID: sb.TeammateID}
	if id := agentproto.CallerChat(ctx); id != "" {
		if c, err := s.Store.Chat(ctx, sb.EnvironmentID, id); err == nil && c.SandboxID == sb.ID {
			j.ChatID = c.ID
			if c.TeammateID != "" {
				j.TeammateID = c.TeammateID
			}
		}
	}
	j, err = s.launch(ctx, j, p.Name)
	if err != nil {
		return nil, err
	}
	return Info(j), nil
}

// restartOf is a start's restart policy and how often in a row it starts again.
func restartOf(p agentproto.JobStartParams) (string, int, error) {
	restart := p.Restart
	if restart == "" && p.Keep {
		restart = store.RestartOnFailure
	}
	if err := CheckRestart(restart, p.Retries); err != nil {
		return "", 0, integrations.ToolError("%s", err.Error())
	}
	if restart == "" || restart == store.RestartNever {
		return store.RestartNever, 0, nil
	}
	if p.Retries != nil {
		return restart, *p.Retries, nil
	}
	return restart, DefaultRetries, nil
}

// CheckRestart checks a restart policy and its retries, nil for the default.
func CheckRestart(restart string, retries *int) error {
	switch restart {
	case "", store.RestartNever, store.RestartOnFailure, store.RestartAlways:
	default:
		return fmt.Errorf("%q is no restart policy: never, on-failure or always", restart)
	}
	if retries != nil && (*retries < 0 || *retries > MaxRetries) {
		return fmt.Errorf("a job starts again 0 to %d times in a row, not %d", MaxRetries, *retries)
	}
	return nil
}

func (s *Service) toolList(ctx context.Context, sb store.Sandbox, _ json.RawMessage) (any, error) {
	list, err := s.Store.Jobs(ctx, sb.EnvironmentID, store.JobFilter{SandboxID: sb.ID, Since: time.Now().Add(-recent)}, 100)
	if err != nil {
		return nil, err
	}
	out := make([]agentproto.JobInfo, 0, len(list))
	caller := agentproto.CallerChat(ctx)
	for _, j := range list {
		i := Info(j)
		if title, ok := s.otherChat(ctx, j, caller); ok {
			i.Owner = fmt.Sprintf("chat %q", title)
		} else if j.ChatID != "" && j.ChatID == caller {
			i.Owner = "this chat"
		}
		out = append(out, i)
	}
	return map[string]any{"jobs": out}, nil
}

// named is the computer's job called name, or with that ID.
func (s *Service) named(ctx context.Context, sb store.Sandbox, name string) (store.Job, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return store.Job{}, integrations.ToolError("name a job: `studio job list` lists them")
	}
	j, err := s.Store.SandboxJob(ctx, sb.ID, name)
	if errors.Is(err, store.ErrNotFound) {
		return j, integrations.ToolError("this computer has no job %q: `studio job list` lists them", name)
	}
	return j, err
}

func (s *Service) toolLogs(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var p agentproto.JobLogsParams
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	j, err := s.named(ctx, sb, p.Name)
	if err != nil {
		return nil, err
	}
	l, err := s.Output(ctx, j, p.From, p.Max)
	if err != nil {
		return nil, err
	}
	return agentproto.JobLogs{JobLog: l, Job: Info(j)}, nil
}

// otherChat is the title of the chat that started j, when that is another one than caller.
func (s *Service) otherChat(ctx context.Context, j store.Job, caller string) (string, bool) {
	if j.ChatID == "" || j.ChatID == caller {
		return "", false
	}
	c, err := s.Store.Chat(ctx, j.EnvironmentID, j.ChatID)
	if err != nil {
		return "", false // the chat went
	}
	return cmp.Or(c.Title, "Untitled"), true
}

// guard refuses to stop or restart a job another chat started, unless the agent insists: the
// chats of a computer see each other's jobs, and that chat may depend on it.
func (s *Service) guard(ctx context.Context, j store.Job, verb string, force bool) error {
	caller := agentproto.CallerChat(ctx)
	if force || caller == "" {
		return nil
	}
	title, ok := s.otherChat(ctx, j, caller)
	if !ok {
		return nil
	}
	return integrations.ToolError("%s belongs to another chat of yours, %q, which may depend on it. Leave it, unless the user asked for this or it is in the way "+
		"and plainly forgotten: `studio job %s %s --force` does it anyway. `studio chats` shows what that chat is about.", j.Name, title, verb, j.Name)
}

func (s *Service) toolStop(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var p agentproto.JobNameParams
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	j, err := s.named(ctx, sb, p.Name)
	if err != nil {
		return nil, err
	}
	if !j.Running() && !j.Waiting() {
		return Info(j), nil
	}
	if err := s.guard(ctx, j, "stop", p.Force); err != nil {
		return nil, err
	}
	j, err = s.Stop(ctx, j, store.JobByAgent)
	if err != nil {
		return nil, err
	}
	return Info(j), nil
}

func (s *Service) toolRestart(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var p agentproto.JobNameParams
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	j, err := s.named(ctx, sb, p.Name)
	if err != nil {
		return nil, err
	}
	if j.Running() || j.Waiting() {
		if err := s.guard(ctx, j, "restart", p.Force); err != nil {
			return nil, err
		}
	}
	chatID := ""
	if id := agentproto.CallerChat(ctx); id != "" {
		if c, err := s.Store.Chat(ctx, sb.EnvironmentID, id); err == nil && c.SandboxID == sb.ID {
			chatID = c.ID
		}
	}
	if _, other := s.otherChat(ctx, j, chatID); other && (j.Running() || j.Waiting()) {
		chatID = "" // it stays the job of the chat that needs it, which hears of its end
	}
	next, err := s.Restart(ctx, j, store.JobByAgent, chatID)
	if err != nil {
		return nil, err
	}
	return Info(next), nil
}

// Output reads a job's output from its computer: from a byte offset, or its tail for a negative
// one, at most max bytes (MaxJobLog for 0).
func (s *Service) Output(ctx context.Context, j store.Job, from int64, max int) (agentproto.JobLog, error) {
	if max <= 0 || max > agentproto.MaxJobLog {
		max = agentproto.MaxJobLog
	}
	l, err := s.Guest.JobLog(ctx, j.SandboxID, agentproto.JobLogRequest{ID: j.ID, From: from, Max: max})
	if err != nil {
		if strings.Contains(err.Error(), "no job ") {
			return agentproto.JobLog{}, integrations.ToolError("the computer's agent no longer keeps the output of %s; its log file may: %s", j.Name, agentproto.JobLogFile(j.Name))
		}
		return agentproto.JobLog{}, guestError(err)
	}
	l.Running = l.Running && j.Running()
	return l, nil
}

// Work is a chat's background work: the jobs its agents started that run, and the background
// tasks its harness reports.
type Work struct {
	Jobs  []store.Job        `json:"jobs" doc:"The chat's running jobs, oldest first, then the ones that ended in the last hour"`
	Tasks []chat.HarnessTask `json:"tasks" doc:"The harness's own background tasks, while its agent runs"`
}

// Tasks lists a chat's harness's background tasks (chat.Service).
type Tasks interface {
	BackgroundTasks(chatID string) []chat.HarnessTask
}

// ChatWork is the background work of a chat.
func (s *Service) ChatWork(ctx context.Context, c store.Chat, tasks Tasks) (Work, error) {
	list, err := s.Store.Jobs(ctx, c.EnvironmentID, store.JobFilter{ChatID: c.ID, Since: time.Now().Add(-time.Hour)}, 50)
	if err != nil {
		return Work{}, err
	}
	w := Work{Jobs: list, Tasks: []chat.HarnessTask{}}
	if w.Jobs == nil {
		w.Jobs = []store.Job{}
	}
	// The store lists the running ones newest first; the chat shows them in the order they began.
	n := 0
	for n < len(w.Jobs) && w.Jobs[n].Running() {
		n++
	}
	slices.Reverse(w.Jobs[:n])
	if tasks != nil {
		w.Tasks = tasks.BackgroundTasks(c.ID)
	}
	return w, nil
}
