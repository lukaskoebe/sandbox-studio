package tasks

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/manifest"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A schedule proposal is a proposal for the schedules of the teammate's tasks in the
// environment file: it shows the change as lines of the file, and says up front what Allow
// would find, that the task's schedule changed after it was proposed.
func TestAScheduleProposalIsAProposal(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return now }
	weekly := &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00"}
	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Triage", Schedule: weekly})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","repeat":"days","days":"mon,thu","time":"09:00","runs":5}`); err != nil {
		t.Fatal(err)
	}
	a, _ := f.proposal(t, task.ID)
	set := integrations.Set{f.svc}
	p := set.Proposed(ctx, a)
	if p == nil || p.What != "Schedule" || p.Verb != approvals.Changes || p.Path != manifest.Schedules(f.iris.Name) || p.By != f.iris.Name ||
		p.On != f.owned.Name || p.Editable || !p.Again || p.Stale != "" {
		t.Fatalf("proposal %+v", p)
	}
	var lines []string
	for _, l := range p.Patch {
		if l.Op != approvals.PatchKey {
			lines = append(lines, l.Op+" "+strings.TrimSpace(l.Text))
		}
	}
	want := "same - task: Triage|same repeat: days|same time: \"09:00\"|del days: [mon]|add days: [mon, thu]|add runs: 5|add computer: " + f.owned.Name
	if got := strings.Join(lines, "|"); got != want {
		t.Fatalf("patch:\n%s\nwant:\n%s", got, want)
	}

	// The user makes it hourly: the proposal can't be applied as it is.
	hourly := &store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 8, ToHour: 18}
	if _, err := f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Triage", Status: store.TaskOpen, Schedule: hourly}); err != nil {
		t.Fatal(err)
	}
	if p = set.Proposed(ctx, a); p.Stale != "The task's schedule changed after "+f.iris.Name+" proposed this." || p.ChangedAt == nil {
		t.Fatalf("after the schedule changed: %+v", p)
	}

	// A first schedule adds, and taking one away removes.
	fresh, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Dependency updates"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+fresh.ID+`","repeat":"days","days":"mon","time":"07:00","runs":5}`); err != nil {
		t.Fatal(err)
	}
	a, _ = f.proposal(t, fresh.ID)
	if p = set.Proposed(ctx, a); p.Verb != approvals.Adds || p.Patch[len(p.Patch)-1].Op != approvals.PatchAdd {
		t.Fatalf("a first schedule: %+v", p)
	}
	if _, err := f.schedule(t, f.owned, `{"task_id":"`+task.ID+`","remove":true}`); err != nil {
		t.Fatal(err)
	}
	a, _ = f.proposal(t, task.ID)
	if p = set.Proposed(ctx, a); p.Verb != approvals.Removes || p.Stale != "" || p.Patch[len(p.Patch)-1].Op != approvals.PatchDel {
		t.Fatalf("taking a schedule away: %+v", p)
	}
	// A done task takes no schedule until it is reopened.
	if _, err := f.svc.SetStatus(ctx, f.env.ID, f.iris.ID, fresh.ID, store.TaskDone); err != nil {
		t.Fatal(err)
	}
	a, _ = f.proposal(t, fresh.ID)
	if a.Status == store.StatusPending {
		if p = set.Proposed(ctx, a); !strings.Contains(p.Stale, "done") {
			t.Fatalf("a proposal for a done task: %+v", p)
		}
	}
}
