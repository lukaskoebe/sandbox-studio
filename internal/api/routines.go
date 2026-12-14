package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/heartbeat"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
)

// The kinds of routine: what starts a teammate's turn without the user.
const (
	RoutineCheckin  = "checkin"
	RoutineSchedule = "schedule"
	RoutineReminder = "reminder"
	RoutineWatch    = "watch"
)

// Routine is one thing that starts a teammate's turn without the user, whichever of the four
// it is: its check-ins, a scheduled task, a reminder its agent set, or an MCP watch its agent
// started. Each kind keeps its own storage and endpoints; this is the one list of them
// (docs/teammates.md#routines).
type Routine struct {
	Kind       string `json:"kind" enum:"checkin,schedule,reminder,watch"`
	ID         string `json:"id" doc:"The check-in's teammate, the task, the reminder or the watch: what the kind's own endpoints take"`
	TeammateID string `json:"teammateId"`
	Teammate   string `json:"teammate" doc:"The teammate's name"`
	Name       string `json:"name" doc:"Check-ins, the task's title, the reminder's note, or the watch's tool"`
	State      string `json:"state" enum:"active,paused,ended,waiting,skipped,missed" doc:"waiting: a watch whose card waits; skipped: a run that couldn't start, which Studio tries again while retryUntil lasts; missed: one that didn't run"`
	SetBy      string `json:"setBy" enum:"user,teammate" doc:"Who set it: the user, or the teammate (a schedule the user allowed on its card, a reminder, a watch)"`
	// What and when, by kind.
	Heartbeat    *store.Heartbeat    `json:"heartbeat,omitempty" doc:"checkin: its window"`
	Schedule     *store.TaskSchedule `json:"schedule,omitempty" doc:"schedule: when the task runs"`
	ScheduleRuns int                 `json:"scheduleRuns,omitempty" doc:"schedule: the runs it started so far"`
	EverySeconds int                 `json:"everySeconds,omitempty" doc:"watch: how often Studio calls the tool"`
	EndsAt       *time.Time          `json:"endsAt,omitempty" doc:"watch: when it ends if it hasn't fired"`
	MCPID        string              `json:"mcpId,omitempty" doc:"watch: its MCP server"`
	Server       string              `json:"server,omitempty" doc:"watch: its MCP server's title"`
	ChatID       string              `json:"chatId,omitempty" doc:"reminder and watch: the chat it writes into"`
	Chat         string              `json:"chat,omitempty" doc:"That chat's title"`
	SandboxID    string              `json:"sandboxId,omitempty" doc:"The computer it runs on: a schedule's pinned one, a reminder's or a watch's"`
	Computer     string              `json:"computer,omitempty" doc:"That computer's name"`
	NextAt       *time.Time          `json:"nextAt,omitempty" doc:"When it next starts a turn (a watch: its next call); in the past for a run Studio still tries"`
	Last         *RoutineRun         `json:"last,omitempty" doc:"What it last did"`
	Problem      *RoutineProblem     `json:"problem,omitempty" doc:"schedule: its latest run, skipped or missed, until a run starts"`
}

// RoutineRun is what a routine last did.
type RoutineRun struct {
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome" enum:"started,queued,done,skipped,missed,called" doc:"queued: waiting in its thread's queue; called: a watch's latest call"`
	Reason  string    `json:"reason,omitempty"`
	ChatID  string    `json:"chatId,omitempty"`
	Quiet   bool      `json:"quiet,omitempty"`
}

// RoutineProblem is a scheduled run that couldn't start: what holds it now, and the fix.
type RoutineProblem struct {
	RunID   string    `json:"runId" doc:"The logged run"`
	Outcome string    `json:"outcome" enum:"skipped,missed"`
	DueAt   time.Time `json:"dueAt" doc:"Its scheduled time"`
	Reason  string    `json:"reason" doc:"Why, as it was logged"`
	// RetryUntil is set while Studio still tries the run: it starts once the reason clears.
	RetryUntil *time.Time `json:"retryUntil,omitempty" doc:"While Studio tries it again, once its reason clears"`
	Fix        string     `json:"fix,omitempty" enum:"provider,sign-in,api-key,computer,budget,terminal-only" doc:"What clears what holds the teammate now; empty when nothing Studio knows of does"`
	ProviderID string     `json:"providerId,omitempty" doc:"sign-in and api-key: the provider"`
	SandboxID  string     `json:"sandboxId,omitempty" doc:"computer: the computer, empty for none"`
	Card       string     `json:"card,omitempty" doc:"budget: the card that asks for more turns, while it waits"`
}

// registerRoutines adds the one list of what starts a teammate's turn without the user.
func (s *Server) registerRoutines(api huma.API) {
	type listIn struct {
		Env        string `path:"env" doc:"Environment ID"`
		TeammateID string `query:"teammateId" doc:"Only this teammate's"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listRoutines", Method: http.MethodGet, Path: "/api/environments/{env}/routines", Tags: []string{"teammates"},
		Description: "What starts the teammates' turns without the user, in one list: check-ins, scheduled tasks that aren't done, the " +
			"pending reminders and the live MCP watches of their computers. Soonest next first, the ones with none last. Read-only: each " +
			"kind is changed through its own endpoints.",
	}, func(ctx context.Context, in *listIn) (*struct{ Body []Routine }, error) {
		list, err := s.routines(ctx, in.Env, in.TeammateID)
		return &struct{ Body []Routine }{list}, apiError(err)
	})
}

// routines lists the routines of an environment's teammates, or of one.
func (s *Server) routines(ctx context.Context, env, teammateID string) ([]Routine, error) {
	tms, err := s.Store.Teammates(ctx, env)
	if err != nil {
		return nil, err
	}
	if teammateID != "" {
		tms = slices.DeleteFunc(tms, func(t store.Teammate) bool { return t.ID != teammateID })
		if len(tms) == 0 {
			return nil, store.ErrNotFound
		}
	}
	byID := map[string]store.Teammate{}
	for _, t := range tms {
		byID[t.ID] = t
	}
	sbs, err := s.Store.Sandboxes(ctx, env)
	if err != nil {
		return nil, err
	}
	owner := map[string]store.Sandbox{}
	for _, sb := range sbs {
		if _, ok := byID[sb.TeammateID]; ok {
			owner[sb.ID] = sb
		}
	}
	now := time.Now()
	out := []Routine{}
	for _, t := range tms {
		if t.Heartbeat != nil {
			r := Routine{Kind: RoutineCheckin, ID: t.ID, TeammateID: t.ID, Teammate: t.Name, Name: "Check-ins", State: "active",
				SetBy: store.TaskByUser, Heartbeat: t.Heartbeat}
			next := tasks.NextCheckIn(*t.Heartbeat, t.ID, t.HeartbeatAt, now)
			r.NextAt = &next
			if beats, err := s.Store.Beats(ctx, env, t.ID, 1); err != nil {
				return nil, err
			} else if len(beats) > 0 {
				b := beats[0]
				r.Last = &RoutineRun{At: b.At, Outcome: b.Outcome, Reason: b.Reason, ChatID: b.ChatID, Quiet: b.Quiet}
			}
			out = append(out, r)
		}
		list, err := s.tasks().List(ctx, env, t.ID)
		if err != nil {
			return nil, err
		}
		for _, task := range list {
			if task.Schedule == nil || task.Status == store.TaskDone {
				continue
			}
			r, err := s.scheduleRoutine(ctx, t, task, owner, now)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
	}
	if s.Reminders != nil {
		list, err := s.Store.Reminders(ctx, env, store.ReminderFilter{Live: true}, 500)
		if err != nil {
			return nil, err
		}
		for _, rem := range list {
			sb, ok := owner[rem.SandboxID]
			if !ok {
				continue
			}
			t := byID[sb.TeammateID]
			due := rem.DueAt
			out = append(out, Routine{Kind: RoutineReminder, ID: rem.ID, TeammateID: t.ID, Teammate: t.Name, Name: rem.Note, State: "active",
				SetBy: store.TaskByTeammate, ChatID: rem.ChatID, Chat: rem.Chat, SandboxID: rem.SandboxID, Computer: rem.Computer, NextAt: &due})
		}
	}
	if s.MCP != nil {
		list, err := s.MCP.Watches(ctx, env, store.WatchFilter{Live: true}, 500)
		if err != nil {
			return nil, err
		}
		for _, w := range list {
			sb, ok := owner[w.SandboxID]
			if !ok {
				continue
			}
			t := byID[sb.TeammateID]
			r := Routine{Kind: RoutineWatch, ID: w.ID, TeammateID: t.ID, Teammate: t.Name, Name: w.Tool, State: "active", SetBy: store.TaskByTeammate,
				EverySeconds: w.EverySeconds, MCPID: w.MCPID, Server: cmp.Or(w.Title, w.Server), ChatID: w.ChatID, SandboxID: w.SandboxID, Computer: w.Computer}
			if w.State == store.WatchPending {
				r.State = "waiting"
			} else {
				ends := w.EndsAt
				r.EndsAt = &ends
				if !w.NextAt.IsZero() {
					next := w.NextAt
					r.NextAt = &next
				}
			}
			if w.ChatID != "" {
				if c, err := s.Store.Chat(ctx, env, w.ChatID); err == nil {
					r.Chat = c.Title
				}
			}
			if !w.LastAt.IsZero() {
				r.Last = &RoutineRun{At: w.LastAt, Outcome: "called", Reason: w.LastError}
			}
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b Routine) int {
		switch {
		case a.NextAt == nil && b.NextAt == nil:
			return 0
		case a.NextAt == nil:
			return 1
		case b.NextAt == nil:
			return -1
		}
		return a.NextAt.Compare(*b.NextAt)
	})
	return out, nil
}

// scheduleRoutine is a scheduled task's row: its schedule, next and last run, and the latest
// run that couldn't start, with what would fix it now.
func (s *Server) scheduleRoutine(ctx context.Context, t store.Teammate, task store.Task, owner map[string]store.Sandbox, now time.Time) (Routine, error) {
	r := Routine{Kind: RoutineSchedule, ID: task.ID, TeammateID: t.ID, Teammate: t.Name, Name: task.Title, State: "active",
		SetBy: cmp.Or(task.ScheduleBy, store.TaskByUser), Schedule: task.Schedule, ScheduleRuns: task.ScheduleRuns, SandboxID: task.SandboxID,
		NextAt: task.NextRunAt}
	if sb, ok := owner[task.SandboxID]; ok {
		r.Computer = sb.Name
	}
	switch {
	case task.Schedule.Paused:
		r.State = "paused"
	case task.NextRunAt == nil:
		r.State = "ended"
	}
	last := task.LastRun
	if last == nil {
		return r, nil
	}
	r.Last = &RoutineRun{At: last.At, Outcome: last.Outcome, Reason: last.Reason, ChatID: last.ChatID, Quiet: last.Quiet}
	if last.Outcome != store.RunSkipped && last.Outcome != store.RunMissed {
		return r, nil
	}
	p := &RoutineProblem{RunID: last.ID, Outcome: last.Outcome, DueAt: last.At, Reason: last.Reason}
	if last.DueAt != nil {
		p.DueAt = *last.DueAt
	}
	// A skip at the time the schedule still waits at is tried again until its hour is out.
	if last.Outcome == store.RunSkipped && last.DueAt != nil && task.NextRunAt != nil && last.DueAt.Equal(*task.NextRunAt) &&
		!task.Schedule.Paused {
		until := last.DueAt.Add(heartbeat.CatchUp)
		if now.Before(until) {
			p.RetryUntil = &until
		}
	}
	r.State = last.Outcome
	if err := s.fixNow(ctx, t, task, p); err != nil {
		return r, err
	}
	r.Problem = p
	return r, nil
}

// fixNow finds what keeps t's scheduled runs from starting now, cheapest first: its provider,
// its turns of the day, its computer. It looks and changes nothing.
func (s *Server) fixNow(ctx context.Context, t store.Teammate, task store.Task, p *RoutineProblem) error {
	fix, _, err := heartbeat.ProviderProblem(ctx, s.Store, t)
	if err != nil {
		return err
	}
	if fix != "" {
		p.Fix, p.ProviderID = fix, t.ProviderID
		return nil
	}
	if s.Budget != nil {
		u, err := s.Budget.Usage(ctx, t.EnvironmentID, t.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil && (u.Refused || u.Card != "" || u.PerDay > 0 && u.Used >= u.PerDay+u.Extra) {
			p.Fix, p.Card = heartbeat.FixBudget, u.Card
			return nil
		}
	}
	var sb store.Sandbox
	if task.SandboxID != "" {
		sb, err = s.Store.Sandbox(ctx, t.EnvironmentID, task.SandboxID)
	} else {
		sb, err = s.Store.TeammateSandbox(ctx, t.EnvironmentID, t.ID)
	}
	if errors.Is(err, store.ErrNotFound) {
		p.Fix = heartbeat.FixComputer
		return nil
	}
	if err != nil {
		return err
	}
	if s.Sandboxes != nil {
		if v, err := s.Sandboxes.Get(ctx, t.EnvironmentID, sb.ID); err == nil && (v.Status == runtime.StatusAbsent || v.Status == runtime.StatusCrashed) {
			p.Fix, p.SandboxID = heartbeat.FixComputer, sb.ID
		}
	}
	return nil
}
