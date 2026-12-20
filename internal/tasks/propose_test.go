package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// proposal is the waiting task.schedule card of a task.
func (f fixture) proposal(t *testing.T, taskID string) (store.Approval, *ScheduleProposal) {
	t.Helper()
	list, err := f.st.ApprovalsByKind(context.Background(), KindSchedule, store.StatusPending, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if p, err := ReadProposal(a); err == nil && p.TaskID == taskID {
			return a, p
		}
	}
	t.Fatalf("no proposal waits for task %s", taskID)
	return store.Approval{}, nil
}

func (f fixture) decide(t *testing.T, a store.Approval, action, note string) error {
	t.Helper()
	return f.svc.decideProposal(context.Background(), a, integrations.Decision{Action: action, Note: note})
}

func (f fixture) schedule(t *testing.T, sb store.Sandbox, args string) (map[string]any, error) {
	t.Helper()
	out, err := f.svc.scheduleTool(context.Background(), sb, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	return asJSON(t, out), nil
}

// A terminal-only teammate's schedule would wait for the user and then never run.
func TestTerminalOnlyProposesNoSchedule(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p, err := f.st.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: f.env.ID, Name: "claude", Kind: teammates.KindClaudeTerminal}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.iris.ProviderID = p.ID
	if f.iris, err = f.st.UpdateTeammate(ctx, f.iris); err != nil {
		t.Fatal(err)
	}
	_, err = f.call(t, f.owned, "task_create", `{"title":"Check the nightly build","repeat":"days","days":"weekdays","time":"09:00","runs":3}`)
	if !isUserError(err) || !strings.Contains(err.Error(), "terminal only") {
		t.Fatalf("a schedule that never runs: %v", err)
	}
	if list, _ := f.svc.List(ctx, f.env.ID, f.iris.ID); len(list) != 0 {
		t.Fatalf("a refused proposal made a task: %+v", list)
	}
}

func TestTaskCreateProposesASchedule(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local) // a Monday
	f.svc.Now = func() time.Time { return now }

	// A proposed schedule ends.
	_, err := f.call(t, f.owned, "task_create", `{"title":"Check the nightly build","repeat":"days","days":"weekdays","time":"09:00"}`)
	if !isUserError(err) || !strings.Contains(err.Error(), "ends") {
		t.Fatalf("a schedule without an end: %v", err)
	}
	if list, _ := f.svc.List(ctx, f.env.ID, f.iris.ID); len(list) != 0 {
		t.Fatalf("a refused proposal made a task: %+v", list)
	}
	// Nor does one whose times have passed, or whose reason is too long.
	for _, args := range []string{
		`{"title":"Check the nightly build","repeat":"once","date":"2026-10-18","time":"09:00"}`,
		`{"title":"Check the nightly build","repeat":"once","date":"2026-10-20","time":"09:00","reason":"` + strings.Repeat("x", MaxReason+1) + `"}`,
	} {
		if _, err := f.call(t, f.owned, "task_create", args); !isUserError(err) {
			t.Fatalf("%s: %v", args, err)
		}
		if list, _ := f.svc.List(ctx, f.env.ID, f.iris.ID); len(list) != 0 {
			t.Fatalf("a refused proposal made a task: %+v", list)
		}
	}

	got, err := f.call(t, f.owned, "task_create",
		`{"title":"Check the nightly build","details":"Read the log.","repeat":"days","days":"weekdays","time":"09:00","runs":5,"quiet":true,"reason":"It breaks on Mondays."}`)
	if err != nil {
		t.Fatal(err)
	}
	out := asJSON(t, got)
	if out["status"] != "awaiting approval" || out["approval"] == "" || !strings.HasPrefix(out["firstRun"].(string), "Mon 19 Oct 2026 08:5") && out["firstRun"] != "Mon 19 Oct 2026 09:00" || // up to 10 minutes before 09:00
		!strings.HasPrefix(out["schedule"].(string), "Every weekday at 09:00, 5 runs, quiet") {
		t.Fatalf("answer: %v", out)
	}
	task := out["task"].(map[string]any)
	created, err := f.st.Task(ctx, f.env.ID, task["id"].(string))
	if err != nil || created.Schedule != nil || created.CreatedBy != store.TaskByTeammate {
		t.Fatalf("the task waits without its schedule: %+v (%v)", created, err)
	}
	a, p := f.proposal(t, created.ID)
	if !p.New || p.Details != "Read the log." || p.SandboxName != "dev" || p.Before != nil || p.Reason != "It breaks on Mondays." ||
		p.Schedule == nil || p.Schedule.Runs != 5 || !p.Schedule.Quiet || p.Zone == "" || a.SandboxID != f.owned.ID {
		t.Fatalf("proposal: %+v", p)
	}

	// Allowed, the schedule is the teammate's, pinned to the computer that proposed it.
	if err := f.decide(t, a, integrations.Allow, ""); err != nil {
		t.Fatal(err)
	}
	got2, err := f.st.Task(ctx, f.env.ID, created.ID)
	if err != nil || got2.Schedule == nil || got2.ScheduleBy != store.TaskByTeammate || got2.SandboxID != f.owned.ID ||
		got2.NextRunAt == nil || !got2.NextRunAt.Equal(time.Date(2026, 10, 19, 9, 0, 0, 0, time.Local).Add(Jitter(*got2.Schedule, created.ID))) {
		t.Fatalf("allowed: %+v (%v)", got2, err)
	}
	decided, _ := f.st.Approval(ctx, f.env.ID, a.ID)
	outcome, done, err := f.svc.proposalOutcome(ctx, decided)
	if err != nil || !done || outcome["status"] != ProposalAllowed || decided.Status != store.StatusApproved {
		t.Fatalf("outcome: %v %v (%v), %s", outcome, done, err, decided.Status)
	}
	if err := f.decide(t, a, integrations.Allow, ""); !errors.Is(err, store.ErrApprovalDecided) {
		t.Fatalf("allowed twice: %v", err)
	}

	// Pausing it or making it quiet keeps it the teammate's; changing its times makes it the user's.
	paused := *got2.Schedule
	paused.Paused = true
	edited, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, created.ID, TaskInput{Title: created.Title, Status: store.TaskOpen, Schedule: &paused, SandboxID: f.owned.ID})
	if err != nil || edited.ScheduleBy != store.TaskByTeammate {
		t.Fatalf("paused: %+v (%v)", edited, err)
	}
	later := *got2.Schedule
	later.Time = "10:00"
	if edited, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, created.ID, TaskInput{Title: created.Title, Status: store.TaskOpen, Schedule: &later, SandboxID: f.owned.ID}); err != nil ||
		edited.ScheduleBy != store.TaskByUser {
		t.Fatalf("retimed: %+v (%v)", edited, err)
	}
}

func TestAProposalChangesTheUsersScheduleOnlyOnApproval(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return now }
	mornings := &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon", "tue", "wed", "thu", "fri"}, Time: "09:00"}
	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Triage", Details: "Label new issues.", Schedule: mornings})
	if err != nil {
		t.Fatal(err)
	}

	// The same schedule on the same computer is no change; another computer's teammate has no
	// say over the task.
	if _, err := f.schedule(t, f.siblingS, `{"task_id":"`+task.ID+`","repeat":"once","date":"2026-10-20","time":"09:00"}`); err == nil {
		t.Fatal("a sibling proposed a schedule for Iris's task")
	}
	out, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","repeat":"days","days":["mon","wed"],"time":"07:30","until":"2026-12-31"}`)
	if err != nil || out["status"] != "awaiting approval" {
		t.Fatalf("propose: %v (%v)", out, err)
	}
	a, p := f.proposal(t, task.ID)
	if p.Before == nil || p.Before.Time != "09:00" || p.BeforeBy != store.TaskByUser || p.BeforeSandbox != "" || p.New {
		t.Fatalf("before: %+v", p)
	}
	// Nothing changes until the user answers.
	if got, _ := f.st.Task(ctx, f.env.ID, task.ID); got.Schedule.Time != "09:00" || got.ScheduleBy != store.TaskByUser {
		t.Fatalf("changed before the answer: %+v", got.Schedule)
	}

	// A newer proposal takes the card's place.
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","repeat":"days","days":"mon,wed","time":"08:00","runs":10}`); err != nil {
		t.Fatal(err)
	}
	if err := f.decide(t, a, integrations.Allow, ""); !errors.Is(err, store.ErrApprovalReplaced) {
		t.Fatalf("the replaced card: %v", err)
	}
	a, _ = f.proposal(t, task.ID)
	if err := f.decide(t, a, integrations.Deny, "Mornings suit me."); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.Task(ctx, f.env.ID, task.ID); got.Schedule.Time != "09:00" || got.ScheduleBy != store.TaskByUser {
		t.Fatalf("declined, yet changed: %+v", got.Schedule)
	}
	decided, _ := f.st.Approval(ctx, f.env.ID, a.ID)
	if outcome, _, _ := f.svc.proposalOutcome(ctx, decided); outcome["status"] != ProposalDeclined || outcome["note"] != "Mornings suit me." {
		t.Fatalf("declined: %v", outcome)
	}

	// Taking the user's schedule away is a proposal too.
	if out, err = f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","remove":true}`); err != nil || out["status"] != "awaiting approval" {
		t.Fatalf("remove: %v (%v)", out, err)
	}
	a, p = f.proposal(t, task.ID)
	if p.Schedule != nil || p.Before == nil {
		t.Fatalf("remove proposal: %+v", p)
	}
	if err := f.decide(t, a, integrations.Allow, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.Task(ctx, f.env.ID, task.ID); got.Schedule != nil || got.NextRunAt != nil {
		t.Fatalf("removed: %+v", got)
	}
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","remove":true}`); err == nil {
		t.Fatal("took away a schedule the task hasn't")
	}
}

func TestTheTeammateTakesItsOwnScheduleAway(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return now }
	got, err := f.call(t, f.owned, "task_create", `{"title":"Poll the release","repeat":"hours","every_hours":2,"from_hour":8,"to_hour":18,"until":"2026-10-23"}`)
	if err != nil {
		t.Fatal(err)
	}
	id := asJSON(t, got)["task"].(map[string]any)["id"].(string)
	a, p := f.proposal(t, id)
	if p.Schedule.ToHour != 18 || p.Schedule.EveryHours != 2 {
		t.Fatalf("proposal: %+v", p.Schedule)
	}
	if err := f.decide(t, a, integrations.Allow, ""); err != nil {
		t.Fatal(err)
	}
	out, err := f.schedule(t, f.owned, `{"task_id":"`+id+`","remove":true}`)
	if err != nil || out["status"] != "removed" {
		t.Fatalf("remove: %v (%v)", out, err)
	}
	if task, _ := f.st.Task(ctx, f.env.ID, id); task.Schedule != nil || task.ScheduleBy != "" {
		t.Fatalf("still scheduled: %+v", task)
	}
}

func TestProposalsAreBounded(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return now }
	args := `{"title":"T","repeat":"once","date":"2026-10-20","time":"09:00"}`
	var first string
	for i := range MaxWaiting {
		got, err := f.call(t, f.owned, "task_create", args)
		if err != nil {
			t.Fatalf("proposal %d: %v", i, err)
		}
		if i == 0 {
			first = asJSON(t, got)["task"].(map[string]any)["id"].(string)
		}
	}
	if _, err := f.call(t, f.owned, "task_create", args); !isUserError(err) {
		t.Fatalf("past the waiting cap: %v", err)
	}
	// A proposal that replaces its task's card still goes.
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+first+`","repeat":"once","date":"2026-10-21","time":"09:00"}`); err != nil {
		t.Fatal(err)
	}
	// A task's proposals in an hour are bounded too: it has made two.
	for _, day := range []string{"22", "23", "24"} {
		if _, err := f.schedule(t, f.owned, `{"task_id":"`+first+`","repeat":"once","date":"2026-10-`+day+`","time":"09:00"}`); err != nil {
			t.Fatalf("proposal for the %s: %v", day, err)
		}
	}
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+first+`","repeat":"once","date":"2026-10-28","time":"09:00"}`); err == nil ||
		!strings.Contains(err.Error(), "last hour") {
		t.Fatalf("past the hourly cap: %v", err)
	}
	// Times that passed have no run.
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+first+`","repeat":"once","date":"2026-10-18","time":"09:00"}`); err == nil {
		t.Fatal("a schedule in the past")
	}
	if list, _ := f.svc.List(ctx, f.env.ID, f.iris.ID); len(list) != MaxWaiting {
		t.Fatalf("tasks: %d", len(list))
	}
}

func TestDeletingTheComputerEndsAPinnedSchedule(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return now }
	got, err := f.call(t, f.owned, "task_create", `{"title":"Watch the queue","repeat":"days","days":"daily","time":"09:00","runs":3}`)
	if err != nil {
		t.Fatal(err)
	}
	id := asJSON(t, got)["task"].(map[string]any)["id"].(string)
	a, _ := f.proposal(t, id)
	if err := f.decide(t, a, integrations.Allow, ""); err != nil {
		t.Fatal(err)
	}
	// A user's schedule in the same computer goes on in the teammate's latest.
	users, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Mine",
		Schedule: &store.TaskSchedule{Repeat: store.RepeatOnce, Date: "2026-10-20", Time: "09:00"}, SandboxID: f.owned.ID})
	if err != nil {
		t.Fatal(err)
	}

	if err := f.st.DeleteSandbox(ctx, f.env.ID, f.owned.ID); err != nil {
		t.Fatal(err)
	}
	task, err := f.st.Task(ctx, f.env.ID, id)
	if err != nil || task.Schedule != nil || task.NextRunAt != nil || task.SandboxID != "" {
		t.Fatalf("pinned schedule after the computer went: %+v (%v)", task, err)
	}
	runs, err := f.st.TaskRuns(ctx, f.env.ID, id, 5)
	if err != nil || len(runs) != 1 || runs[0].Outcome != store.RunSkipped || !strings.Contains(runs[0].Reason, "deleted") {
		t.Fatalf("runs: %+v (%v)", runs, err)
	}
	if mine, _ := f.st.Task(ctx, f.env.ID, users.ID); mine.Schedule == nil || mine.SandboxID != "" {
		t.Fatalf("the user's schedule: %+v", mine)
	}
}

func TestAnOldCardChangesNoScheduleChangedSince(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return now }
	weekly := &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00"}
	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Triage", Schedule: weekly})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","repeat":"days","days":"daily","time":"09:00","runs":5}`); err != nil {
		t.Fatal(err)
	}
	a, _ := f.proposal(t, task.ID)

	// Editing the task's title leaves its schedule as the card shows it.
	if _, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Triage issues", Status: store.TaskOpen, Schedule: weekly}); err != nil {
		t.Fatal(err)
	}
	// The user makes it hourly; Allow on the old card then changes nothing and closes it.
	hourly := &store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 8, ToHour: 18}
	if _, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Triage issues", Status: store.TaskOpen, Schedule: hourly}); err != nil {
		t.Fatal(err)
	}
	err = f.decide(t, a, integrations.Allow, "")
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "changed since") {
		t.Fatalf("allowed an old card: %v", err)
	}
	got, _ := f.st.Task(ctx, f.env.ID, task.ID)
	if got.Schedule == nil || got.Schedule.Repeat != store.RepeatHours || got.ScheduleBy != store.TaskByUser || got.SandboxID != "" {
		t.Fatalf("the user's schedule changed: %+v", got)
	}
	closed, _ := f.st.Approval(ctx, f.env.ID, a.ID)
	if outcome, done, _ := f.svc.proposalOutcome(ctx, closed); closed.Status != store.StatusDismissed || !done || outcome["status"] != ProposalOutdated {
		t.Fatalf("the old card: %s %v", closed.Status, outcome)
	}
	if err := f.decide(t, a, integrations.Allow, ""); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("allowed the closed card: %v", err)
	}

	// A card that takes the schedule away takes away only the one it shows.
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","remove":true}`); err != nil {
		t.Fatal(err)
	}
	a, _ = f.proposal(t, task.ID)
	if _, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Triage issues", Status: store.TaskOpen, Schedule: weekly}); err != nil {
		t.Fatal(err)
	}
	if err := f.decide(t, a, integrations.Allow, ""); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("took away a schedule set since: %v", err)
	}
	if got, _ := f.st.Task(ctx, f.env.ID, task.ID); got.Schedule == nil || got.Schedule.Repeat != store.RepeatDays {
		t.Fatalf("the schedule set since: %+v", got.Schedule)
	}

	// A card made while the task had a schedule the user then took away doesn't get past the cap.
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","repeat":"days","days":"daily","time":"10:00","runs":5}`); err != nil {
		t.Fatal(err)
	}
	a, _ = f.proposal(t, task.ID)
	if _, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Triage issues", Status: store.TaskOpen, RemoveSchedule: true}); err != nil {
		t.Fatal(err)
	}
	for i := range MaxScheduled {
		if _, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: fmt.Sprintf("Other %d", i), Schedule: weekly}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.decide(t, a, integrations.Allow, ""); err == nil {
		t.Fatal("allowed a schedule past the cap")
	}
	if got, _ := f.st.Task(ctx, f.env.ID, task.ID); got.Schedule != nil {
		t.Fatalf("scheduled past the cap: %+v", got.Schedule)
	}
}

// The cap counts the task as it is when the card is allowed.
func TestAllowCountsTheCapAsTheTaskIsThen(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return now }
	got, err := f.call(t, f.owned, "task_create", `{"title":"Watch the queue","repeat":"days","days":"daily","time":"09:00","runs":3}`)
	if err != nil {
		t.Fatal(err)
	}
	id := asJSON(t, got)["task"].(map[string]any)["id"].(string)
	a, _ := f.proposal(t, id)
	weekly := &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00"}
	for i := range MaxScheduled {
		if _, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: fmt.Sprintf("Other %d", i), Schedule: weekly}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.decide(t, a, integrations.Allow, ""); !errors.Is(err, integrations.ErrAction) || !strings.Contains(err.Error(), "scheduled tasks") {
		t.Fatalf("past the cap: %v", err)
	}
	if a, _ = f.proposal(t, id); a.Status != store.StatusPending {
		t.Fatalf("the card: %s", a.Status)
	}
}

// A proposal says nothing of the runs' thread: approving it keeps a schedule whose runs each
// open a thread of their own so.
func TestAProposalKeepsTheRunsThread(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return now }
	own := &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon", "tue", "wed", "thu", "fri"}, Time: "09:00", Thread: store.ThreadNew}
	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Triage", Schedule: own})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","repeat":"days","days":["mon","wed"],"time":"07:30","until":"2026-12-31"}`); err != nil {
		t.Fatal(err)
	}
	a, p := f.proposal(t, task.ID)
	if p.Schedule == nil || p.Schedule.Thread != store.ThreadNew {
		t.Fatalf("proposal: %+v", p.Schedule)
	}
	if err := f.decide(t, a, integrations.Allow, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.Task(ctx, f.env.ID, task.ID); got.Schedule == nil || got.Schedule.Time != "07:30" || got.Schedule.Thread != store.ThreadNew {
		t.Fatalf("allowed: %+v", got.Schedule)
	}
}
