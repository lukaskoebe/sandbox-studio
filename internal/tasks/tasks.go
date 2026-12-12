// Package tasks keeps the task lists of teammates. The Tasks tab edits them, and a teammate
// reads and changes its own through the task tools of its sandboxes (docs/teammates.md).
package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// TaskInput is the editable part of a task. Due is a day as YYYY-MM-DD, or empty.
type TaskInput struct {
	Title    string              `json:"title" minLength:"1" maxLength:"200"`
	Details  string              `json:"details,omitempty" maxLength:"8192" doc:"Markdown, at most 8 KiB"`
	Due      string              `json:"due,omitempty" maxLength:"10" doc:"A day, YYYY-MM-DD"`
	Status   string              `json:"status,omitempty" enum:"open,in_progress,done"`
	Schedule *store.TaskSchedule `json:"schedule,omitempty" doc:"When the task runs, in its thread; absent for none. A PUT without it keeps the schedule"`
	// SandboxID is where the runs go; empty for the teammate's latest sandbox.
	SandboxID string `json:"sandboxId,omitempty" doc:"The sandbox the runs go to; empty for the teammate's latest"`
	// RemoveSchedule, on a PUT, takes the schedule away, which leaving it out no longer does.
	RemoveSchedule bool `json:"removeSchedule,omitempty" doc:"PUT: removes the schedule"`
}

// Merge is a PUT's input with the fields the request left out taken from the task as it is,
// so a client that doesn't know a field, such as the TUI or a page loaded before it existed,
// doesn't drop it. sent holds the request's fields by name. Of a schedule, the fields older
// clients send are its own; the end, quiet and model, which they don't know, are kept when left out.
func Merge(old store.Task, in TaskInput, sent map[string]json.RawMessage) TaskInput {
	has := func(m map[string]json.RawMessage, k string) bool {
		_, ok := m[k]
		return ok
	}
	if !has(sent, "title") {
		in.Title = old.Title
	}
	if !has(sent, "details") {
		in.Details = old.Details
	}
	if !has(sent, "due") {
		in.Due = old.Due
	}
	if !has(sent, "status") {
		in.Status = old.Status
	}
	if !has(sent, "sandboxId") {
		in.SandboxID = old.SandboxID
	}
	switch {
	case in.RemoveSchedule:
		in.Schedule, in.SandboxID = nil, ""
	case !has(sent, "schedule"):
		if old.Schedule != nil {
			kept := *old.Schedule
			in.Schedule = &kept
		}
	case old.Schedule != nil && in.Schedule != nil:
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(sent["schedule"], &fields)
		if !has(fields, "until") {
			in.Schedule.Until = old.Schedule.Until
		}
		if !has(fields, "runs") {
			in.Schedule.Runs = old.Schedule.Runs
		}
		if !has(fields, "quiet") {
			in.Schedule.Quiet = old.Schedule.Quiet
		}
		if !has(fields, "model") {
			in.Schedule.Model = old.Schedule.Model
		}
		if !has(fields, "thread") {
			in.Schedule.Thread = old.Schedule.Thread
		}
	}
	return in
}

// Service keeps the task lists of an environment's teammates.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	// Now is the clock that schedules count from; nil means time.Now.
	Now func() time.Time
	// Repo runs a write of a teammate's tasks and commits them into its Studio repository, under
	// its lock, when its settings live there (configrepo.Service); nil: none do.
	Repo interface {
		Edit(ctx context.Context, envID, teammateID string, write func(context.Context) error) error
	}
	// Proposer makes a teammate's schedule a proposal on its Studio repository when its
	// settings live there (gitreview.Service); nil: none do.
	Proposer studiorepo.Proposer
}

// edit runs write, which changes the teammate's tasks, and commits them into its repository,
// where they live there.
func (s *Service) edit(ctx context.Context, envID, teammateID string, write func(context.Context) error) error {
	if s.Repo == nil {
		return write(ctx)
	}
	return s.Repo.Edit(ctx, envID, teammateID, write)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// List returns a teammate's tasks.
func (s *Service) List(ctx context.Context, envID, teammateID string) ([]store.Task, error) {
	return s.Store.TeammateTasks(ctx, envID, teammateID)
}

// Create adds a task to a teammate's list, created by the user or by the teammate (by is
// store.TaskByUser or store.TaskByTeammate). A new task is open. The teammate makes none with
// a schedule: task_create proposes it once the task is made (createScheduled).
func (s *Service) Create(ctx context.Context, envID, teammateID, by string, in TaskInput) (store.Task, error) {
	in = normalize(in)
	if err := validate(in); err != nil {
		return store.Task{}, err
	}
	t := store.Task{
		ID: store.NewID(), EnvironmentID: envID, TeammateID: teammateID, Title: in.Title, Details: in.Details,
		Due: in.Due, Status: store.TaskOpen, CreatedBy: by,
	}
	if err := s.schedule(ctx, &t, in, nil); err != nil {
		return store.Task{}, err
	}
	created := false
	err := s.edit(ctx, envID, teammateID, func(ctx context.Context) error {
		var err error
		t, err = s.Store.CreateTask(ctx, t)
		created = err == nil
		return err
	})
	if !created {
		return t, err
	}
	s.changed(envID)
	if err != nil {
		return t, err
	}
	return s.Store.Task(ctx, envID, t.ID)
}

// Update replaces the title, details, due, status, schedule and sandbox of a task of a
// teammate, as the user does. A repeating task the user marks done loses its schedule.
func (s *Service) Update(ctx context.Context, envID, teammateID, id string, in TaskInput) (store.Task, error) {
	in = normalize(in)
	if err := validate(in); err != nil {
		return store.Task{}, err
	}
	if err := checkStatus(in.Status); err != nil {
		return store.Task{}, err
	}
	t, err := s.task(ctx, envID, teammateID, id)
	if err != nil {
		return t, err
	}
	old := t
	t.Title, t.Details, t.Due, t.Status = in.Title, in.Details, in.Due, in.Status
	if in.Status == store.TaskDone && in.Schedule.Repeats() {
		in.Schedule, in.SandboxID = nil, ""
	}
	if err := s.schedule(ctx, &t, in, &old); err != nil {
		return store.Task{}, err
	}
	// A schedule the teammate set stays its own, pinned to its computer, while the user only
	// pauses it or makes its runs quiet; changed otherwise, it is the user's.
	if old.Schedule == nil || t.Schedule == nil || t.SandboxID != old.SandboxID || !sameRules(old.Schedule, t.Schedule) {
		t.ScheduleBy = store.TaskByUser
	}
	err = s.edit(ctx, envID, teammateID, func(ctx context.Context) error {
		var err error
		if t, err = s.Store.UpdateTask(ctx, t); err != nil {
			return err
		}
		if t.Status == store.TaskDone && old.Status != store.TaskDone {
			if _, err := s.Store.FinishTaskRun(ctx, envID, id); err != nil {
				return err
			}
		}
		return nil
	})
	s.changed(envID)
	if err != nil {
		return t, err
	}
	return s.Store.Task(ctx, envID, id)
}

// StatusResult is a task after task_update_status, with a note when the status stayed.
type StatusResult struct {
	store.Task
	Note string `json:"note,omitempty"`
}

// SetStatus changes the status of a task of a teammate, as its task_update_status does. Done
// on a repeating task ends only its current run: the run is logged done, and the task keeps
// its status and waits for its next run.
func (s *Service) SetStatus(ctx context.Context, envID, teammateID, id, status string) (StatusResult, error) {
	if err := checkStatus(status); err != nil {
		return StatusResult{}, err
	}
	t, err := s.task(ctx, envID, teammateID, id)
	if err != nil {
		return StatusResult{}, err
	}
	if status == store.TaskDone && t.Schedule.Repeats() {
		if _, err := s.Store.FinishTaskRun(ctx, envID, id); err != nil {
			return StatusResult{}, err
		}
		s.changed(envID)
		if t, err = s.Store.Task(ctx, envID, id); err != nil {
			return StatusResult{}, err
		}
		note := "This task repeats on a schedule, so it stays " + t.Status + ": this run is done."
		if t.NextRunAt != nil {
			note += " The next run is at " + t.NextRunAt.In(time.Local).Format("Mon 2 Jan 15:04") + "."
		}
		return StatusResult{Task: t, Note: note}, nil
	}
	wasDone := t.Status == store.TaskDone
	t.Status = status
	err = s.edit(ctx, envID, teammateID, func(ctx context.Context) error {
		var err error
		if t, err = s.Store.UpdateTask(ctx, t); err != nil {
			return err
		}
		if status == store.TaskDone && !wasDone {
			if _, err := s.Store.FinishTaskRun(ctx, envID, id); err != nil {
				return err
			}
		}
		return nil
	})
	s.changed(envID)
	if err != nil {
		return StatusResult{}, err
	}
	t, err = s.Store.Task(ctx, envID, id)
	return StatusResult{Task: t}, err
}

// schedule sets t's schedule, sandbox and next run from in. old is the task before, nil for a
// new one: an unchanged schedule keeps its next run, so a run that is due or waiting stays,
// and a changed one keeps its count of runs. A new schedule counts from none.
func (s *Service) schedule(ctx context.Context, t *store.Task, in TaskInput, old *store.Task) error {
	t.Schedule, t.SandboxID, t.NextRunAt = in.Schedule, in.SandboxID, nil
	if old == nil || old.Schedule == nil || t.Schedule == nil {
		t.ScheduleRuns = 0
	}
	if in.SandboxID != "" {
		sb, err := s.Store.Sandbox(ctx, t.EnvironmentID, in.SandboxID)
		if errors.Is(err, store.ErrNotFound) || err == nil && (sb.TeammateID != t.TeammateID || sb.BuildJobID != "" || sb.Kind != "") {
			return fmt.Errorf("%w: the runs can only go to a sandbox of the teammate's", teammates.ErrInvalid)
		}
		if err != nil {
			return err
		}
	}
	if t.Schedule == nil || t.Status == store.TaskDone {
		return nil
	}
	if err := CheckSchedule(*t.Schedule); err != nil {
		return err
	}
	if t.Schedule.Model != "" {
		tm, err := s.Store.Teammate(ctx, t.EnvironmentID, t.TeammateID)
		if err != nil {
			return err
		}
		if err := teammates.CheckRunModel(tm, t.Schedule.Model); err != nil {
			return err
		}
	}
	if old == nil || old.Schedule == nil || old.Status == store.TaskDone {
		id := ""
		if old != nil {
			id = old.ID
		}
		if n, err := s.Store.ScheduledTasks(ctx, t.EnvironmentID, t.TeammateID, id); err != nil {
			return err
		} else if n >= MaxScheduled {
			return fmt.Errorf("%w: a teammate has at most %d scheduled tasks", teammates.ErrInvalid, MaxScheduled)
		}
	}
	if old != nil && old.Status != store.TaskDone && sameTimes(old.Schedule, t.Schedule) {
		t.NextRunAt = old.NextRunAt
		return nil
	}
	t.NextRunAt = NextRun(t.Schedule, t.ID, t.ScheduleRuns, s.now().In(time.Local))
	return nil
}

// sameTimes reports whether two schedules run at the same times: they differ at most in
// whether the runs are quiet, the model they run on and the thread they go into.
func sameTimes(a, b *store.TaskSchedule) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.Quiet, y.Quiet = false, false
	x.Model, y.Model = "", ""
	x.Thread, y.Thread = "", ""
	return reflect.DeepEqual(x, y)
}

// sameRules reports whether two schedules run at the same times when they run: they differ at
// most in whether they are paused, their runs quiet, their model and their thread.
func sameRules(a, b *store.TaskSchedule) bool {
	x, y := *a, *b
	x.Paused, y.Paused = false, false
	return sameTimes(&x, &y)
}

// AddNote appends a note to the details of a task of a teammate, after a blank line. The
// details stay within the size limit.
func (s *Service) AddNote(ctx context.Context, envID, teammateID, id, note string) (store.Task, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return store.Task{}, fmt.Errorf("%w: the note is empty", teammates.ErrInvalid)
	}
	if err := teammates.CheckTaskDetails(note); err != nil {
		return store.Task{}, err
	}
	var t store.Task
	err := s.edit(ctx, envID, teammateID, func(ctx context.Context) error {
		var err error
		t, err = s.Store.AppendTaskNote(ctx, envID, teammateID, id, note, teammates.MaxTaskDetailsSize)
		if errors.Is(err, store.ErrTooLarge) {
			return fmt.Errorf("%w: the details would be larger than %d KiB", teammates.ErrInvalid, teammates.MaxTaskDetailsSize>>10)
		}
		return err
	})
	if err != nil {
		return t, err
	}
	s.changed(envID)
	return t, nil
}

// task returns a task of a teammate; another teammate's task is not found.
func (s *Service) task(ctx context.Context, envID, teammateID, id string) (store.Task, error) {
	t, err := s.Store.Task(ctx, envID, id)
	if err == nil && t.TeammateID != teammateID {
		err = store.ErrNotFound
	}
	return t, err
}

func (s *Service) changed(envID string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicTasks, EnvironmentID: envID})
	}
}

func normalize(in TaskInput) TaskInput {
	in.Title = strings.TrimSpace(in.Title)
	in.Details = strings.TrimSpace(in.Details)
	in.Due = strings.TrimSpace(in.Due)
	in.Status = strings.TrimSpace(in.Status)
	in.SandboxID = strings.TrimSpace(in.SandboxID)
	if in.Schedule != nil {
		sched := normalizeSchedule(*in.Schedule)
		in.Schedule = &sched
	}
	return in
}

func validate(in TaskInput) error {
	if err := teammates.CheckTaskTitle(in.Title); err != nil {
		return err
	}
	if err := teammates.CheckTaskDetails(in.Details); err != nil {
		return err
	}
	return teammates.CheckTaskDue(in.Due)
}

func checkStatus(status string) error {
	switch status {
	case store.TaskOpen, store.TaskInProgress, store.TaskDone:
		return nil
	}
	return fmt.Errorf("%w: the status must be open, in_progress or done", teammates.ErrInvalid)
}

// HandleCall answers a task tool of a sandbox (agentproto.TaskMethodPrefix). The sandbox's
// owner teammate is the one whose tasks the call reads and writes, whatever the arguments
// name. Mistakes the agent can fix are returned as user errors, which it sees verbatim.
func (s *Service) HandleCall(ctx context.Context, sandboxID, method string, params json.RawMessage) (any, error) {
	sb, err := s.Store.LookupSandbox(ctx, sandboxID)
	if err != nil {
		return nil, userErrorf("this sandbox is not known to Studio")
	}
	if sb.TeammateID == "" || sb.BuildJobID != "" || sb.Kind != "" {
		return nil, userErrorf("this sandbox has no teammate, so it has no tasks")
	}
	// What the teammate's tools change in its tasks is its own commit, where they live in its
	// Studio repository.
	ctx = memrepo.WithCommitter(ctx, memrepo.Committer{By: memrepo.ByTeammate})
	res, err := s.call(ctx, sb, method, params)
	if err == nil {
		return res, nil
	}
	var ue userError
	if errors.As(err, &ue) {
		return nil, err
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, userErrorf("no task with that ID in your list")
	}
	if errors.Is(err, teammates.ErrInvalid) || errors.Is(err, store.ErrTooLarge) {
		return nil, userErrorf("%v", err)
	}
	s.log().Warn("task tool failed", "tool", method, "sandbox", sandboxID, "err", err)
	return nil, errors.New(method + " failed")
}

// tasks_list's caps. The list is in the agent's context for the rest of its session, and a
// teammate's list with its done tasks can run to hundreds, each with up to 8 KiB of details.
const (
	// maxListedTasks is the most tasks one list holds: the ones not done first, then the newest
	// done ones. More is a backlog no session works through.
	maxListedTasks = 50
	// maxListedDetails is the most of a task's details the list holds: enough to say what the
	// task is; tasks_list with its task_id has them whole.
	maxListedDetails = 1 << 10
)

// listed is tasks_list's answer: the tasks not done, and the done ones with includeDone, at most
// maxListedTasks of them, each task's details clipped to maxListedDetails.
func listed(list []store.Task, includeDone bool) map[string]any {
	var open, done []store.Task
	for _, t := range list {
		switch {
		case t.Status != store.TaskDone:
			open = append(open, t)
		case includeDone:
			done = append(done, t)
		}
	}
	all := len(open) + len(done)
	if len(open) > maxListedTasks {
		open = open[:maxListedTasks]
	}
	if keep := maxListedTasks - len(open); len(done) > keep {
		// Done tasks come oldest first: the newest stay.
		done = done[len(done)-keep:]
	}
	out := make([]store.Task, 0, len(open)+len(done))
	for _, t := range append(open, done...) {
		t.Details = agentproto.ClipText(t.Details, maxListedDetails, "tasks_list with task_id "+t.ID+" shows them whole")
		out = append(out, t)
	}
	res := map[string]any{"tasks": out}
	if n := all - len(out); n > 0 {
		res["notListed"] = n
		res["note"] = fmt.Sprintf("%d more tasks aren't listed: the list holds at most %d, the ones not done first, then the newest done ones.", n, maxListedTasks)
	}
	return res
}

func (s *Service) call(ctx context.Context, sb store.Sandbox, method string, params json.RawMessage) (any, error) {
	switch method {
	case agentproto.MethodTasksList:
		var in struct {
			IncludeDone bool   `json:"include_done"`
			TaskID      string `json:"task_id"`
		}
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		list, err := s.List(ctx, sb.EnvironmentID, sb.TeammateID)
		if err != nil {
			return nil, err
		}
		if in.TaskID != "" {
			for _, t := range list {
				if t.ID == in.TaskID {
					return s.withPickup(ctx, sb, map[string]any{"tasks": []store.Task{t}}, []store.Task{t})
				}
			}
			return nil, store.ErrNotFound
		}
		return s.withPickup(ctx, sb, listed(list, in.IncludeDone), list)
	case agentproto.MethodTaskCreate:
		var in struct {
			Title   string `json:"title"`
			Details string `json:"details"`
			Due     string `json:"due"`
			Reason  string `json:"reason"`
			scheduleParams
		}
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		task := TaskInput{Title: in.Title, Details: in.Details, Due: in.Due}
		if in.any() {
			return s.createScheduled(ctx, sb, task, in.scheduleParams, in.Reason)
		}
		t, err := s.Create(ctx, sb.EnvironmentID, sb.TeammateID, store.TaskByTeammate, task)
		if err != nil {
			return nil, err
		}
		p, err := s.pickup(ctx, sb, []store.Task{t})
		if err != nil {
			return nil, err
		}
		return created{Task: t, Pickup: p}, nil
	case agentproto.MethodTaskUpdateStatus:
		var in struct {
			TaskID string `json:"task_id"`
			Status string `json:"status"`
		}
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.SetStatus(ctx, sb.EnvironmentID, sb.TeammateID, in.TaskID, in.Status)
	case agentproto.MethodTaskAddNote:
		var in struct {
			TaskID string `json:"task_id"`
			Note   string `json:"note" also:"content,text"`
		}
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.AddNote(ctx, sb.EnvironmentID, sb.TeammateID, in.TaskID, in.Note)
	}
	return nil, userErrorf("unknown task tool %q", method)
}

// created is task_create's answer for a task without a schedule: the task, and whether anything
// will start work on it.
type created struct {
	store.Task
	Pickup Pickup `json:"pickup"`
}

// pickup is what starts work on the tasks of sb's teammate, of which list are in question.
func (s *Service) pickup(ctx context.Context, sb store.Sandbox, list []store.Task) (Pickup, error) {
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return Pickup{}, err
	}
	return PickupOf(tm, Unscheduled(list), s.now()), nil
}

// withPickup adds to tasks_list's answer res what starts work on the tasks of list.
func (s *Service) withPickup(ctx context.Context, sb store.Sandbox, res map[string]any, list []store.Task) (map[string]any, error) {
	p, err := s.pickup(ctx, sb, list)
	if err != nil {
		return nil, err
	}
	res["pickup"] = p
	return res, nil
}

// decode reads tool arguments strictly: an argument the tool doesn't take is refused.
func decode(params json.RawMessage, v any) error {
	if err := integrations.DecodeArgs(params, v); err != nil {
		return userErrorf("invalid arguments: %v", err)
	}
	return nil
}

// userError is a tool error the agent should see verbatim.
type userError struct{ msg string }

func (e userError) Error() string { return e.msg }

func userErrorf(format string, args ...any) error { return userError{fmt.Sprintf(format, args...)} }
