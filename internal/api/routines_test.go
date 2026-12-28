package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/heartbeat"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/reminders"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A teammate's routines come from four places in one list, soonest next first: the run that
// waits for its fix, the watch's next call, the reminder, the check-in, then the paused task.
func TestRoutines(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Reminders = &reminders.Service{Store: s.Store, Bus: s.Bus}
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log}
	s.Budget = &budget.Service{Store: s.Store, Bus: s.Bus}
	env := newEnvironment(t, s, "work")
	prov, err := s.Store.CreateProvider(ctx, store.Provider{ID: "p-sub", EnvironmentID: env.ID, Name: "claude", Kind: "claude_subscription"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	iris, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", ProviderID: prov.ID,
		GitName: "Iris", GitEmail: "iris@agents.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Atlas", Harness: "claude", ProviderID: prov.ID,
		GitName: "Atlas", GitEmail: "atlas@agents.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.SetHeartbeat(ctx, env.ID, iris.ID, &store.Heartbeat{EveryHours: 4, FromHour: 0, ToHour: 24}); err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev", TeammateID: iris.ID})
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "ops", TeammateID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: iris.ID, Harness: "claude", Title: "Release 2.4"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Its last check-in started now: the next is in 4 hours.
	if err := s.Store.RecordBeat(ctx, store.Beat{EnvironmentID: env.ID, TeammateID: iris.ID, At: now, Outcome: store.BeatStarted}); err != nil {
		t.Fatal(err)
	}

	// A scheduled task whose run waits for the provider's sign-in, and a paused one.
	due := now.Add(-10 * time.Minute).Truncate(time.Second)
	weekdays := store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon", "tue", "wed", "thu", "fri"}, Time: "09:00"}
	triage, err := s.Store.CreateTask(ctx, store.Task{EnvironmentID: env.ID, TeammateID: iris.ID, Title: "CI triage", Status: store.TaskOpen,
		CreatedBy: store.TaskByUser, Schedule: &weekdays, NextRunAt: &due, ScheduleBy: store.TaskByUser})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.AddTaskRun(ctx, store.TaskRun{EnvironmentID: env.ID, TeammateID: iris.ID, TaskID: triage.ID, DueAt: &due, At: due,
		Outcome: store.RunSkipped, Reason: "provider claude needs a sign-in"}); err != nil {
		t.Fatal(err)
	}
	paused := weekdays
	paused.Paused = true
	if _, err := s.Store.CreateTask(ctx, store.Task{EnvironmentID: env.ID, TeammateID: iris.ID, Title: "Weekly notes", Status: store.TaskOpen,
		CreatedBy: store.TaskByUser, Schedule: &paused}); err != nil {
		t.Fatal(err)
	}
	// A done task's schedule is no routine.
	if _, err := s.Store.CreateTask(ctx, store.Task{EnvironmentID: env.ID, TeammateID: iris.ID, Title: "Old", Status: store.TaskDone,
		CreatedBy: store.TaskByUser, Schedule: &weekdays}); err != nil {
		t.Fatal(err)
	}

	// The agent's reminder, and the other teammate's, which isn't Iris's.
	rem, _, err := s.Store.AddReminder(ctx, store.Reminder{ID: store.NewID(), EnvironmentID: env.ID, SandboxID: sb.ID, ChatID: c.ID,
		Note: "check the deploy", CreatedAt: now, DueAt: now.Add(20 * time.Minute)}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	oc, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: stranger.ID, TeammateID: other.ID, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Store.AddReminder(ctx, store.Reminder{ID: store.NewID(), EnvironmentID: env.ID, SandboxID: stranger.ID, ChatID: oc.ID,
		Note: "not Iris's", CreatedAt: now, DueAt: now.Add(time.Minute)}, "", 0); err != nil {
		t.Fatal(err)
	}

	// Its agent's watch on a tracker.
	srv, err := s.Store.CreateMCPServer(ctx, store.MCPServer{EnvironmentID: env.ID, Slug: "tracker", Title: "Tracker", Source: "custom",
		ServerJSON: json.RawMessage(`{}`), Target: "remote:0", Auth: "none", Status: "ready"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := store.MCPWatch{ID: store.NewID(), EnvironmentID: env.ID, SandboxID: sb.ID, MCPID: srv.ID, Tool: "search", EverySeconds: 300,
		ForSeconds: 3600, EndsAt: now.Add(time.Hour), ChatID: c.ID, State: store.WatchActive, NextAt: now.Add(5 * time.Minute), CreatedAt: now}
	if err := s.Store.CreateMCPWatch(ctx, w, store.WatchCaps{PerSandbox: 5, PerEnv: 50, PerHour: 50}); err != nil {
		t.Fatal(err)
	}

	var list []Routine
	rec := do(h, http.MethodGet, testOrigin+"/api/environments/"+env.ID+"/routines?teammateId="+iris.ID, "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	kinds := []string{}
	for _, r := range list {
		kinds = append(kinds, r.Kind+":"+r.Name)
	}
	want := []string{"schedule:CI triage", "watch:search", "reminder:check the deploy", "checkin:Check-ins", "schedule:Weekly notes"}
	if len(kinds) != len(want) {
		t.Fatalf("routines: %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("routines: %v, want %v", kinds, want)
		}
	}

	run := list[0]
	if run.State != store.RunSkipped || run.SetBy != store.TaskByUser || run.Problem == nil || run.Problem.Fix != heartbeat.FixSignIn ||
		run.Problem.ProviderID != prov.ID || run.Problem.RetryUntil == nil || !run.Problem.RetryUntil.Equal(due.Add(heartbeat.CatchUp)) ||
		run.Problem.Reason != "provider claude needs a sign-in" {
		t.Fatalf("waiting run: %+v %+v", run, run.Problem)
	}
	watch := list[1]
	if watch.ID != w.ID || watch.Server != "Tracker" || watch.SetBy != store.TaskByTeammate || watch.EverySeconds != 300 || watch.Chat != "Release 2.4" ||
		watch.Teammate != "Iris" {
		t.Fatalf("watch: %+v", watch)
	}
	reminder := list[2]
	if reminder.ID != rem.ID || reminder.Chat != "Release 2.4" || reminder.SetBy != store.TaskByTeammate || reminder.Computer != "dev" {
		t.Fatalf("reminder: %+v", reminder)
	}
	checkin := list[3]
	if checkin.ID != iris.ID || checkin.SetBy != store.TaskByUser || checkin.Heartbeat == nil || checkin.NextAt == nil ||
		checkin.Last == nil || checkin.Last.Outcome != store.BeatStarted {
		t.Fatalf("check-in: %+v", checkin)
	}
	if list[4].State != "paused" || list[4].NextAt != nil {
		t.Fatalf("paused: %+v", list[4])
	}

	// Signed in, nothing holds the run: no fix, only Run now. Missed, it isn't tried again.
	if _, err := s.Store.AttachProviderSecret(ctx, env.ID, prov.ID, store.Secret{ID: "sec-login", EnvironmentID: env.ID, Name: "PROVIDER_CLAUDE_LOGIN",
		Sealed: []byte("sealed"), Hosts: []string{"api.anthropic.com"}, Placeholder: "studio-sec-login"}); err != nil {
		t.Fatal(err)
	}
	runs, _ := s.Store.TaskRuns(ctx, env.ID, triage.ID, 1)
	runs[0].Outcome = store.RunMissed
	if err := s.Store.UpdateTaskRun(ctx, runs[0]); err != nil {
		t.Fatal(err)
	}
	rec = do(h, http.MethodGet, testOrigin+"/api/environments/"+env.ID+"/routines?teammateId="+iris.ID, "")
	if list = nil; json.Unmarshal(rec.Body.Bytes(), &list) != nil || list[0].Problem == nil || list[0].Problem.Fix != "" || list[0].Problem.RetryUntil != nil ||
		list[0].State != store.RunMissed {
		t.Fatalf("after the sign-in: %s", rec.Body)
	}

	// Past its turns of the day, the fix is more turns.
	if _, err := s.Budget.SetPerDay(ctx, env.ID, iris.ID, 1); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Budget.Spend(ctx, sb, "", budget.ScheduleRun); err != nil || !v.OK {
		t.Fatalf("spend: %+v %v", v, err)
	}
	rec = do(h, http.MethodGet, testOrigin+"/api/environments/"+env.ID+"/routines?teammateId="+iris.ID, "")
	if list = nil; json.Unmarshal(rec.Body.Bytes(), &list) != nil || list[0].Problem == nil || list[0].Problem.Fix != heartbeat.FixBudget {
		t.Fatalf("past the budget: %s", rec.Body)
	}

	// The environment's list has both teammates'; an unknown teammate is not found.
	rec = do(h, http.MethodGet, testOrigin+"/api/environments/"+env.ID+"/routines", "")
	if list = nil; json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list) != 6 {
		t.Fatalf("environment: %s", rec.Body)
	}
	if rec := do(h, http.MethodGet, testOrigin+"/api/environments/"+env.ID+"/routines?teammateId=nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown teammate: %d", rec.Code)
	}
}
