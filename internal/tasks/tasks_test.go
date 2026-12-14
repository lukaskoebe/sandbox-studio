package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

type fixture struct {
	svc      *Service
	st       *store.Store
	bus      *events.Bus
	env      store.Environment
	iris     store.Teammate
	owned    store.Sandbox // Iris's sandbox
	unowned  store.Sandbox
	browser  store.Sandbox // Iris's browser VM
	sibling  store.Teammate
	siblingS store.Sandbox
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	iris, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@agents.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude", GitName: "Ada", GitEmail: "ada@agents.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{st: st, env: env, iris: iris, sibling: sibling, bus: &events.Bus{}}
	f.svc = &Service{Store: st, Bus: f.bus}
	if f.owned, err = st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev", TeammateID: iris.ID}); err != nil {
		t.Fatal(err)
	}
	if f.unowned, err = st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "scratch"}); err != nil {
		t.Fatal(err)
	}
	if f.browser, err = st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "browser", TeammateID: iris.ID, Kind: store.SandboxKindBrowser}); err != nil {
		t.Fatal(err)
	}
	if f.siblingS, err = st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "ada", TeammateID: sibling.ID}); err != nil {
		t.Fatal(err)
	}
	return f
}

// call runs a task tool from sandbox sb with the arguments as JSON text.
func (f fixture) call(t *testing.T, sb store.Sandbox, method, args string) (any, error) {
	t.Helper()
	return f.svc.HandleCall(context.Background(), sb.ID, method, json.RawMessage(args))
}

// asJSON round-trips a tool result, so it can be read by key.
func asJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func isUserError(err error) bool {
	var ue userError
	return errors.As(err, &ue)
}

func TestTasksFromTheTab(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	ch, unsubscribe := f.bus.Subscribe()
	defer unsubscribe()

	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "  Write the report  ", Details: "Scope first.\n", Due: "2026-10-20", Status: "done"})
	if err != nil {
		t.Fatal(err)
	}
	// A new task is open, whatever status the request sent.
	if task.Title != "Write the report" || task.Details != "Scope first." || task.Status != store.TaskOpen || task.CreatedBy != store.TaskByUser {
		t.Fatalf("created: %+v", task)
	}
	select {
	case e := <-ch:
		if e.Topic != events.TopicTasks || e.EnvironmentID != f.env.ID {
			t.Fatalf("event: %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("creating a task published no event")
	}

	for _, in := range []TaskInput{
		{Title: "   "},
		{Title: "Ok", Due: "next week"},
		{Title: "Ok", Details: strings.Repeat("x", teammates.MaxTaskDetailsSize+1)},
	} {
		if _, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, in); !errors.Is(err, teammates.ErrInvalid) {
			t.Errorf("create %+v: %v", in, err)
		}
	}

	edited, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Write the final report", Details: "", Due: "", Status: store.TaskDone})
	if err != nil || edited.Title != "Write the final report" || edited.Status != store.TaskDone || edited.Details != "" || edited.Due != "" {
		t.Fatalf("update: %+v (%v)", edited, err)
	}
	if _, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "x", Status: "later"}); !errors.Is(err, teammates.ErrInvalid) {
		t.Errorf("an unknown status: %v", err)
	}
	// Another teammate's task is not this one's to edit.
	if _, err := f.svc.Update(ctx, f.env.ID, f.sibling.ID, task.ID, TaskInput{Title: "x", Status: store.TaskOpen}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another teammate's task: %v", err)
	}

	list, err := f.svc.List(ctx, f.env.ID, f.iris.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v (%v)", list, err)
	}
}

func TestTaskToolsActForTheSandboxOwnerOnly(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)

	answer, err := f.call(t, f.owned, "task_create", `{"title":"Check the flaky test","details":"It fails on CI only.","due":"2026-10-21"}`)
	if err != nil {
		t.Fatal(err)
	}
	task := answer.(created).Task
	if task.TeammateID != f.iris.ID || task.CreatedBy != store.TaskByTeammate || task.Status != store.TaskOpen {
		t.Fatalf("task_create: %+v", task)
	}
	// Iris's check-ins are off: the answer says nothing starts work on the task by itself.
	if out := asJSON(t, answer); out["id"] != task.ID || out["pickup"].(map[string]any)["checkIns"] != "off" ||
		out["pickup"].(map[string]any)["note"] != NoPickup {
		t.Fatalf("task_create's answer: %v", out)
	}
	// The sibling's sandbox adds to the sibling's list, never to Iris's.
	if _, err := f.call(t, f.siblingS, "task_create", `{"title":"Ada's own"}`); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.svc.List(ctx, f.env.ID, f.sibling.ID); len(list) != 1 || list[0].Title != "Ada's own" {
		t.Fatalf("sibling list: %+v", list)
	}

	// A note goes to the task's notes, never into its details, and takes the ID by the names
	// agents give it from habit.
	if _, err := f.call(t, f.owned, "task_add_note", `{"id":"`+task.ID+`","note":"Reproduced on the runner."}`); err != nil {
		t.Fatal(err)
	}
	updated, err := f.call(t, f.owned, "task_update_status", `{"taskId":"`+task.ID+`","status":"in_progress"}`)
	if err != nil || updated.(StatusResult).Status != store.TaskInProgress || strings.Contains(updated.(StatusResult).Details, "Reproduced") ||
		len(updated.(StatusResult).Notes) != 1 || updated.(StatusResult).Notes[0].Text != "Reproduced on the runner." {
		t.Fatalf("status and note: %+v (%v)", updated, err)
	}

	// tasks_list hides done tasks unless asked for them.
	if _, err := f.call(t, f.owned, "task_update_status", `{"task_id":"`+task.ID+`","status":"done"}`); err != nil {
		t.Fatal(err)
	}
	list, err := f.call(t, f.owned, "tasks_list", `{}`)
	if err != nil || len(asJSON(t, list)["tasks"].([]any)) != 0 {
		t.Fatalf("open tasks: %v (%v)", asJSON(t, list), err)
	}
	list, err = f.call(t, f.owned, "tasks_list", `{"include_done":true}`)
	if err != nil || len(asJSON(t, list)["tasks"].([]any)) != 1 {
		t.Fatalf("all tasks: %v (%v)", asJSON(t, list), err)
	}
	// With nothing left undone, there is nothing to warn of.
	if p := asJSON(t, list)["pickup"].(map[string]any); p["checkIns"] != "off" || p["note"] != nil {
		t.Fatalf("pickup with every task done: %v", p)
	}

	// With check-ins on, the answer says when the next one is.
	if _, err := f.st.SetHeartbeat(ctx, f.env.ID, f.iris.ID, &store.Heartbeat{EveryHours: 2, FromHour: 9, ToHour: 18}); err != nil {
		t.Fatal(err)
	}
	created2, err := f.call(t, f.owned, "task_create", `{"title":"Look at the logs"}`)
	if err != nil {
		t.Fatal(err)
	}
	if p := asJSON(t, created2)["pickup"].(map[string]any); p["checkIns"] != "every 2 h, 09–18" || p["next"] == "" || p["note"] != nil {
		t.Fatalf("pickup with check-ins on: %v", p)
	}
}

func TestTaskToolsRefuseWhatTheAgentCannotDo(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	mine, err := f.svc.Create(ctx, f.env.ID, f.sibling.ID, store.TaskByUser, TaskInput{Title: "Ada's task"})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		sb   store.Sandbox
		tool string
		args string
	}{
		{"a sandbox without a teammate", f.unowned, "tasks_list", `{}`},
		{"a browser VM", f.browser, "tasks_list", `{}`},
		{"another teammate's task", f.owned, "task_update_status", `{"task_id":"` + mine.ID + `","status":"done"}`},
		{"a missing task", f.owned, "task_add_note", `{"task_id":"nope","note":"x"}`},
		{"an unknown status", f.owned, "task_update_status", `{"task_id":"` + mine.ID + `","status":"later"}`},
		{"an empty note", f.owned, "task_add_note", `{"task_id":"` + mine.ID + `","note":"  "}`},
		{"a status on create", f.owned, "task_create", `{"title":"x","status":"done"}`},
		{"an argument the tool doesn't take", f.owned, "tasks_list", `{"owner":"ada"}`},
		{"an unknown tool", f.owned, "task_delete", `{}`},
	} {
		if _, err := f.call(t, tc.sb, tc.tool, tc.args); !isUserError(err) {
			t.Errorf("%s: want a user error, got %v", tc.name, err)
		}
	}
	// A sandbox Studio doesn't know is refused too.
	if _, err := f.svc.HandleCall(ctx, "no-such-sandbox", "tasks_list", json.RawMessage(`{}`)); !isUserError(err) {
		t.Errorf("an unknown sandbox: %v", err)
	}
	// The sibling's task is still the sibling's, untouched.
	if got, _ := f.st.Task(ctx, f.env.ID, mine.ID); got.Status != store.TaskOpen {
		t.Fatalf("a refused call changed the task: %+v", got)
	}
}

// Notes keep apart from the brief: past their limit the oldest go, so noting never fails for
// lack of room; a note too large for one says what to do instead.
func TestNotesRollOver(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Long", Details: "The brief."})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		noted, err := f.svc.AddNote(ctx, f.env.ID, f.iris.ID, task.ID, fmt.Sprintf("run %d ", i)+strings.Repeat("n", 2<<10))
		if err != nil || noted.File != "" {
			t.Fatalf("note %d: %+v (%v)", i, noted, err)
		}
		if i == 4 && !strings.Contains(noted.Message, "oldest note went") {
			t.Fatalf("rollover not said: %q", noted.Message)
		}
	}
	got, _ := f.st.Task(ctx, f.env.ID, task.ID)
	if got.Details != "The brief." || len(got.Notes) != 3 || !strings.HasPrefix(got.Notes[0].Text, "run 2") {
		t.Fatalf("details %q, %d notes", got.Details, len(got.Notes))
	}
	_, err = f.call(t, f.owned, "task_add_note", `{"task_id":"`+task.ID+`","note":"`+strings.Repeat("x", teammates.MaxTaskNoteSize+1)+`"}`)
	if err == nil || !strings.Contains(err.Error(), "note a summary, and put the full text in a file") {
		t.Fatalf("a note too large: %v", err)
	}
	// The latest notes for a run: the newest three, with a pointer to the rest.
	recent, err := f.svc.RecentNotes(ctx, got)
	if err != nil || recent.File != "" || !recent.More || !strings.Contains(recent.Text, "run 4") || len(recent.Text) > recentNotesBytes+64 {
		t.Fatalf("recent: %+v (%v)", recent, err)
	}
	if sec := recent.Section(task.ID); !strings.Contains(sec, "tasks_list with task_id "+task.ID+" has the rest") {
		t.Fatalf("section: %q", sec)
	}
}

// tasks_list shows a task's latest note only; with its task_id, all of them.
func TestListedNotes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	task, _ := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Watch"})
	for _, n := range []string{"first", "second"} {
		if _, err := f.svc.AddNote(ctx, f.env.ID, f.iris.ID, task.ID, n); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := f.call(t, f.owned, "tasks_list", `{}`)
	got := asJSON(t, list)
	notes := got["tasks"].([]any)[0].(map[string]any)["notes"].([]any)
	if len(notes) != 1 || notes[0].(map[string]any)["text"] != "second" || !strings.Contains(got["note"].(string), "latest note") {
		t.Fatalf("listed: %v", got)
	}
	one, _ := f.call(t, f.owned, "tasks_list", `{"task_id":"`+task.ID+`"}`)
	if n := asJSON(t, one)["tasks"].([]any)[0].(map[string]any)["notes"].([]any); len(n) != 2 {
		t.Fatalf("one task: %v", n)
	}
}

func TestTaskSchedulesFromTheTab(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local) // a Monday
	f.svc.Now = func() time.Time { return now }
	weekdays := &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"fri", "mon", "tue", "wed", "thu"}, Time: "09:00"}

	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "CI triage", Schedule: weekdays, SandboxID: f.owned.ID})
	if err != nil {
		t.Fatal(err)
	}
	if task.Schedule == nil || task.Schedule.Days[0] != "mon" || task.SandboxID != f.owned.ID || task.NextRunAt == nil ||
		!task.NextRunAt.Equal(time.Date(2026, 10, 19, 9, 0, 0, 0, time.Local).Add(Jitter(*weekdays, task.ID))) {
		t.Fatalf("created: %+v next %v", task, task.NextRunAt)
	}

	// Runs go to a sandbox of the teammate's only.
	for _, sb := range []store.Sandbox{f.unowned, f.browser, f.siblingS} {
		if _, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "x", Schedule: weekdays, SandboxID: sb.ID}); !errors.Is(err, teammates.ErrInvalid) {
			t.Errorf("runs in sandbox %s: %v", sb.Name, err)
		}
	}
	if _, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "x", Schedule: &store.TaskSchedule{Repeat: "hours", EveryHours: 4, FromHour: 20, ToHour: 8}}); !errors.Is(err, teammates.ErrInvalid) {
		t.Errorf("an empty window: %v", err)
	}

	// An edit that keeps the schedule keeps its next run, even one that is due.
	due := now.Add(-time.Minute)
	if err := f.st.SetTaskNextRun(ctx, f.env.ID, task.ID, &due); err != nil {
		t.Fatal(err)
	}
	edited, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "CI triage, nightly", Status: store.TaskOpen, Schedule: weekdays, SandboxID: f.owned.ID})
	if err != nil || edited.NextRunAt == nil || !edited.NextRunAt.Equal(due) {
		t.Fatalf("edit: %+v (%v)", edited, err)
	}
	// Pausing it leaves no next run.
	paused := *weekdays
	paused.Paused = true
	if edited, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "CI triage", Status: store.TaskOpen, Schedule: &paused}); err != nil || edited.NextRunAt != nil || !edited.Schedule.Paused {
		t.Fatalf("paused: %+v (%v)", edited, err)
	}
	// Update without a schedule removes it (the API merges a PUT with the task first: Merge).
	if edited, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "CI triage", Status: store.TaskOpen}); err != nil || edited.Schedule != nil || edited.NextRunAt != nil {
		t.Fatalf("removed: %+v (%v)", edited, err)
	}

	// The user marking a repeating task done ends its schedule.
	if _, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "CI triage", Status: store.TaskOpen, Schedule: weekdays}); err != nil {
		t.Fatal(err)
	}
	if edited, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "CI triage", Status: store.TaskDone, Schedule: weekdays}); err != nil || edited.Schedule != nil || edited.Status != store.TaskDone {
		t.Fatalf("done: %+v (%v)", edited, err)
	}
}

func TestScheduledTasksAreBounded(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	hourly := &store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 0, ToHour: 24}
	var last store.Task
	for i := range MaxScheduled {
		var err error
		if last, err = f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "run " + string(rune('a'+i)), Schedule: hourly}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "one more", Schedule: hourly}); !errors.Is(err, teammates.ErrInvalid) {
		t.Fatalf("a scheduled task past the limit: %v", err)
	}
	// A scheduled task can still be edited at the limit, and one without a schedule added.
	if _, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, last.ID, TaskInput{Title: "renamed", Status: store.TaskOpen, Schedule: hourly}); err != nil {
		t.Fatalf("an edit at the limit: %v", err)
	}
	if _, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "unscheduled"}); err != nil {
		t.Fatalf("an unscheduled task at the limit: %v", err)
	}
}

func TestTheTeammateMarksARunDone(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	daily := &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}, Time: "09:00"}
	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Dependency report", Schedule: daily})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddTaskRun(ctx, store.TaskRun{EnvironmentID: f.env.ID, TeammateID: f.iris.ID, TaskID: task.ID, At: time.Now(), Outcome: store.RunStarted}); err != nil {
		t.Fatal(err)
	}

	// The teammate can't schedule: its tools take no schedule.
	if _, err := f.call(t, f.owned, "task_create", `{"title":"x","schedule":{"repeat":"hours","everyHours":1,"fromHour":0,"toHour":24}}`); !isUserError(err) {
		t.Fatalf("task_create with a schedule: %v", err)
	}
	// tasks_list shows the schedule and the next run.
	list, err := f.call(t, f.owned, "tasks_list", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	listed := asJSON(t, list)["tasks"].([]any)[0].(map[string]any)
	if listed["schedule"] == nil || listed["nextRunAt"] == nil {
		t.Fatalf("tasks_list: %v", listed)
	}

	// Done ends the run, not the repeating task.
	res, err := f.call(t, f.owned, "task_update_status", `{"task_id":"`+task.ID+`","status":"done"}`)
	if err != nil {
		t.Fatal(err)
	}
	got := res.(StatusResult)
	if got.Status != store.TaskOpen || got.Schedule == nil || got.LastRun == nil || got.LastRun.Outcome != store.RunDone || !strings.Contains(got.Note, "repeats on a schedule") {
		t.Fatalf("done on a repeating task: %+v", got)
	}

	// A one-off task is done as usual, and so is its run.
	once := &store.TaskSchedule{Repeat: store.RepeatOnce, Date: "2099-01-01", Time: "09:00"}
	one, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Check the release", Schedule: once})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddTaskRun(ctx, store.TaskRun{EnvironmentID: f.env.ID, TeammateID: f.iris.ID, TaskID: one.ID, At: time.Now(), Outcome: store.RunStarted}); err != nil {
		t.Fatal(err)
	}
	if res, err = f.call(t, f.owned, "task_update_status", `{"task_id":"`+one.ID+`","status":"done"}`); err != nil {
		t.Fatal(err)
	}
	if got := res.(StatusResult); got.Status != store.TaskDone || got.LastRun.Outcome != store.RunDone || got.Note != "" {
		t.Fatalf("done on a one-off task: %+v", got)
	}
}

// tasks_list holds at most maxListedTasks tasks, the ones not done first and then the newest
// done ones, each one's details cut short; with task_id it answers one task whole.
func TestTasksListCaps(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	long := strings.Repeat("d", maxListedDetails+500)
	var first store.Task
	for i := range maxListedTasks + 5 {
		task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByTeammate, TaskInput{Title: "task", Details: long})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = task
		}
		if i < 10 {
			if _, err := f.svc.SetStatus(ctx, f.env.ID, f.iris.ID, task.ID, store.TaskDone); err != nil {
				t.Fatal(err)
			}
		}
	}
	list, err := f.call(t, f.owned, "tasks_list", `{"include_done":true}`)
	if err != nil {
		t.Fatal(err)
	}
	got := asJSON(t, list)
	tasks := got["tasks"].([]any)
	if len(tasks) != maxListedTasks || got["notListed"] != float64(5) || !strings.Contains(got["note"].(string), "5 more tasks") {
		t.Fatalf("%d tasks, notListed %v, note %v", len(tasks), got["notListed"], got["note"])
	}
	// The 45 not done, then the 5 newest done ones: the 5 oldest done are left out.
	for i, raw := range tasks {
		task := raw.(map[string]any)
		if done := task["status"] == store.TaskDone; done != (i >= 45) {
			t.Fatalf("task %d: %v", i, task["status"])
		}
		if task["id"] == first.ID {
			t.Fatal("the oldest done task is listed")
		}
		d := task["details"].(string)
		if len(d) > maxListedDetails+200 || !strings.Contains(d, "500 more characters; tasks_list with task_id "+task["id"].(string)) {
			t.Fatalf("details: %d bytes, %q", len(d), d[len(d)-100:])
		}
	}
	one, err := f.call(t, f.owned, "tasks_list", `{"task_id":"`+first.ID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if whole := asJSON(t, one)["tasks"].([]any); len(whole) != 1 || whole[0].(map[string]any)["details"] != long {
		t.Fatalf("one task: %v", whole)
	}
	if _, err := f.call(t, f.owned, "tasks_list", `{"task_id":"nope"}`); !isUserError(err) {
		t.Fatalf("a missing task: %v", err)
	}
}

// A schedule's model is one the teammate offers. Changing only it keeps the next run; a PUT
// that leaves it out keeps it, and a proposal names one the teammate offers too.
func TestScheduleModel(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.iris.Model, f.iris.Models = "big", []string{"small"}
	if _, err := f.st.UpdateTeammate(ctx, f.iris); err != nil {
		t.Fatal(err)
	}
	f.svc.Now = func() time.Time { return time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local) }
	daily := store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00", Model: "huge"}
	if _, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "x", Schedule: &daily}); !errors.Is(err, teammates.ErrInvalid) {
		t.Fatalf("a model Iris doesn't offer: %v", err)
	}
	daily.Model = "small"
	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "x", Schedule: &daily})
	if err != nil || task.Schedule.Model != "small" {
		t.Fatalf("create: %+v (%v)", task.Schedule, err)
	}
	next := *task.NextRunAt
	f.svc.Now = func() time.Time { return time.Date(2026, 10, 19, 8, 30, 0, 0, time.Local) }
	big := daily
	big.Model = "big"
	if task, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "x", Status: store.TaskOpen, Schedule: &big}); err != nil ||
		task.Schedule.Model != "big" || !task.NextRunAt.Equal(next) {
		t.Fatalf("model changed: %+v next %v (%v)", task.Schedule, task.NextRunAt, err)
	}
	merged := Merge(task, TaskInput{Title: "x", Schedule: &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00"}},
		map[string]json.RawMessage{"title": nil, "schedule": json.RawMessage(`{"repeat":"days","days":["mon"],"time":"09:00"}`)})
	if merged.Schedule.Model != "big" {
		t.Fatalf("a PUT without the model dropped it: %+v", merged.Schedule)
	}

	if _, err := f.call(t, f.owned, "task_create", `{"title":"y","repeat":"once","date":"2026-10-20","time":"09:00","model":"huge"}`); !isUserError(err) ||
		!strings.Contains(err.Error(), "doesn't offer the model") {
		t.Fatalf("a proposal on a model Iris doesn't offer: %v", err)
	}
}

// brokenFiles is a Studio repository in trouble: it can't take a note, and has one file of
// notes from before.
type brokenFiles struct{ err error }

func (b brokenFiles) AddTaskNote(context.Context, store.Teammate, store.Task, string, time.Time) (string, error) {
	return "", b.err
}

func (b brokenFiles) LatestTaskNotes(context.Context, store.Teammate, store.Task) (string, []byte, int, error) {
	return "tasks/long/notes/2026-12-13.md", []byte("# Long: notes of 2026-12-13\n\n## 09:00\n\nFrom the file.\n"), 1, nil
}

// A repository that can't take a note leaves it to Studio, which keeps it; a note the checks
// refuse goes back to the agent, whose to change it is. A run then gets the notes of both,
// newest last, and where each kind is.
func TestNotesFallBackAndMerge(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.st.SetTeammateStudioRepo(ctx, f.env.ID, f.iris.ID, true); err != nil {
		t.Fatal(err)
	}
	f.svc.Now = func() time.Time { return time.Date(2026, 12, 14, 8, 0, 0, 0, time.Local) }
	task, _ := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Long"})
	if err := f.st.SetTaskRepoName(ctx, f.env.ID, task.ID, "long"); err != nil {
		t.Fatal(err)
	}
	f.svc.NoteFiles = brokenFiles{err: errors.New("disk full")}
	noted, err := f.svc.AddNote(ctx, f.env.ID, f.iris.ID, task.ID, "From Studio.")
	if err != nil || noted.File != "" {
		t.Fatalf("a broken repository: %+v (%v)", noted, err)
	}
	f.svc.NoteFiles = brokenFiles{err: fmt.Errorf("%w: a link doesn't resolve", teammates.ErrInvalid)}
	if _, err := f.svc.AddNote(ctx, f.env.ID, f.iris.ID, task.ID, "Refused."); !errors.Is(err, teammates.ErrInvalid) {
		t.Fatalf("a refused note: %v", err)
	}
	got, _ := f.st.Task(ctx, f.env.ID, task.ID)
	recent, err := f.svc.RecentNotes(ctx, got)
	if err != nil || recent.File != "~/studio/tasks/long/notes/2026-12-13.md" || !recent.Kept ||
		!strings.Contains(recent.Text, "- 2026-12-13 09:00: From the file.\n- 2026-12-14 08:00: From Studio.") {
		t.Fatalf("recent: %+v (%v)", recent, err)
	}
	if sec := recent.Section(task.ID); !strings.HasPrefix(sec, "Your notes on it:\n") {
		t.Fatalf("section: %q", sec)
	}
	// With the repository off, its notes still reach the run, but no clone's path does.
	if _, err := f.st.SetTeammateStudioRepo(ctx, f.env.ID, f.iris.ID, false); err != nil {
		t.Fatal(err)
	}
	recent, _ = f.svc.RecentNotes(ctx, got)
	if recent.File != "" || !strings.Contains(recent.Text, "From the file.") || strings.Contains(recent.Section(task.ID), "~/studio") {
		t.Fatalf("repository off: %+v", recent)
	}
}
