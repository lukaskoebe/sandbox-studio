package store

import (
	"context"
	"testing"
	"time"
)

// The logs keep what their lists show and everything recent; older entries past that go.
func TestPruneBeatsAndTaskRuns(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	iris, _ := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@agents.invalid"})
	otto, _ := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Otto", Harness: "claude", GitName: "Otto", GitEmail: "otto@agents.invalid"})
	base := time.Unix(1_800_000_000, 0)
	for i := range 5 {
		if err := s.RecordBeat(ctx, Beat{EnvironmentID: work.ID, TeammateID: iris.ID, At: base.Add(time.Duration(i) * time.Hour), Outcome: BeatSkipped, Reason: "busy"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordBeat(ctx, Beat{EnvironmentID: work.ID, TeammateID: otto.ID, At: base, Outcome: BeatSkipped, Reason: "busy"}); err != nil {
		t.Fatal(err)
	}
	// Older than an hour and a half, past each teammate's newest two: Iris's first two go, the
	// third is recent; Otto's one is his newest.
	if err := s.PruneBeats(ctx, base.Add(90*time.Minute), 2); err != nil {
		t.Fatal(err)
	}
	if beats, _ := s.Beats(ctx, work.ID, iris.ID, 0); len(beats) != 3 || !beats[2].At.Equal(base.Add(2*time.Hour)) {
		t.Fatalf("Iris's beats %+v", beats)
	}
	if beats, _ := s.Beats(ctx, work.ID, otto.ID, 0); len(beats) != 1 {
		t.Fatalf("Otto's beats %+v", beats)
	}

	task, err := s.CreateTask(ctx, Task{EnvironmentID: work.ID, TeammateID: iris.ID, Title: "Nightly report", Status: TaskOpen, CreatedBy: TaskByUser})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if _, err := s.AddTaskRun(ctx, TaskRun{EnvironmentID: work.ID, TeammateID: iris.ID, TaskID: task.ID, At: base.Add(time.Duration(i) * 24 * time.Hour), Outcome: RunMissed}); err != nil {
			t.Fatal(err)
		}
	}
	// All of them are old: the latest stays, as the task's last run.
	if err := s.PruneTaskRuns(ctx, base.Add(30*24*time.Hour), 0); err != nil {
		t.Fatal(err)
	}
	runs, _ := s.TaskRuns(ctx, work.ID, task.ID, 0)
	if len(runs) != 1 || !runs[0].At.Equal(base.Add(48*time.Hour)) {
		t.Fatalf("runs %+v", runs)
	}
}

// Lead's days, questions and usage stay for long; the notes only until their day is written;
// a plan only once it is closed, and not while a standing order links to it.
func TestPruneLead(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	for _, day := range []string{"2024-01-02", "2026-01-02"} {
		if err := s.PutLeadDay(ctx, LeadDay{EnvironmentID: work.ID, Day: day, WrittenAt: time.Now(), Trigger: "schedule", Facts: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
		if err := s.AddLeadUsage(ctx, work.ID, day, 1, 10, 10, 5); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddLeadAsk(ctx, work.ID, LeadAsk{Day: day, Question: "What happened?", AskedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if err := s.PutLeadNote(ctx, work.ID, day, LeadNote{TeammateID: "tm1", Note: "Worked on coupons.", Through: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PruneLeadDays(ctx, "2025-01-01"); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneLeadNotes(ctx, "2026-06-01"); err != nil {
		t.Fatal(err)
	}
	for _, day := range []string{"2024-01-02", "2026-01-02"} {
		_, err := s.LeadDay(ctx, work.ID, day)
		u, _ := s.LeadUsage(ctx, work.ID, day)
		asks, _ := s.LeadAsks(ctx, work.ID, day)
		notes, _ := s.LeadNotes(ctx, work.ID, day)
		kept := day > "2025"
		if (err == nil) != kept || (u.Calls == 1) != kept || (len(asks) == 1) != kept || len(notes) != 0 {
			t.Errorf("%s: day %v, usage %+v, asks %d, notes %d", day, err, u, len(asks), len(notes))
		}
	}

	old := time.Now().AddDate(-3, 0, 0)
	plan := func(state string) LeadPlan {
		p, err := s.AddLeadPlan(ctx, LeadPlan{EnvironmentID: work.ID, Title: state, CreatedAt: old})
		if err != nil {
			t.Fatal(err)
		}
		p.State, p.UpdatedAt = state, old
		if err := s.SaveLeadPlan(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddLeadPlanItem(ctx, LeadPlanItem{PlanID: p.ID, Kind: "you", Text: "Do it", At: old}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	done, open, linked := plan(LeadPlanDone), plan(LeadPlanProposed), plan(LeadPlanCancelled)
	if _, err := s.AddLeadOrder(ctx, LeadOrder{EnvironmentID: work.ID, Text: "Each morning", LastPlanID: linked.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneLeadPlans(ctx, time.Now().AddDate(-1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetLeadPlan(ctx, work.ID, done.ID); err == nil {
		t.Error("an old done plan stayed")
	}
	if items, _ := s.LeadPlanItems(ctx, done.ID); len(items) != 0 {
		t.Errorf("the pruned plan's items stayed: %+v", items)
	}
	for _, p := range []LeadPlan{open, linked} {
		if _, err := s.GetLeadPlan(ctx, work.ID, p.ID); err != nil {
			t.Errorf("plan %s: %v", p.Title, err)
		}
	}
}
