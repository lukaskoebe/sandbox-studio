package heartbeat

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A scheduled run past the teammate's turns of the day waits for the card that asks for more,
// as for a busy teammate, and goes once the user allows them; Run now doesn't count.
func TestAScheduledRunWaitsPastTheTurnBudget(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.sandbox(runtime.StatusRunning, true)
	turns := &budget.Service{Store: f.st, Now: func() time.Time { return f.now }}
	f.svc.Budget = turns
	if err := f.st.SetTeammateTurnBudget(ctx, f.env.ID, f.teammate.ID, 1); err != nil {
		t.Fatal(err)
	}
	hourly := store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 0, ToHour: 24}
	task := f.due(f.scheduled("Poll", hourly, f.now))
	if runs := f.runs(task); len(runs) != 1 || runs[0].Outcome != store.RunStarted {
		t.Fatalf("the first run: %+v", runs)
	}
	f.idle()
	if _, err := f.svc.RunNow(ctx, f.env.ID, f.teammate.ID, task.ID); err != nil {
		t.Fatalf("Run now past the budget: %v", err)
	}
	f.idle()

	// The second scheduled run waits for the card.
	f.now = *task.NextRunAt
	task = f.due(task)
	runs := f.runs(task)
	if len(runs) != 2 {
		t.Fatalf("a run past the budget started or was logged: %+v", runs)
	}
	u, err := turns.Usage(ctx, f.env.ID, f.teammate.ID)
	if err != nil || u.Card == "" || u.Used != 1 || u.Kinds[budget.ScheduleRun] != 1 {
		t.Fatalf("usage: %+v (%v)", u, err)
	}
	card, err := f.st.Approval(ctx, f.env.ID, u.Card)
	if err != nil || card.Kind != budget.Kind || !strings.Contains(card.Subject, "used its 1 turn of the day") {
		t.Fatalf("card: %+v (%v)", card, err)
	}
	// The card holds up no check-in: it's an agent's call no one waits on.
	if pending, err := f.st.PendingApprovals(ctx, f.env.ID, "", budget.Kind); err != nil || pending != 0 {
		t.Fatalf("pending without the no-wait kinds: %+v (%v)", pending, err)
	}

	// Allowed, the waiting run goes.
	if err := turns.ApprovalKinds()[0].Decide(ctx, card, integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	task = f.due(task)
	if runs := f.runs(task); len(runs) != 3 || runs[0].Outcome != store.RunStarted {
		t.Fatalf("after Allow: %+v", runs)
	}
	if u, _ := turns.Usage(ctx, f.env.ID, f.teammate.ID); u.Used != 2 || u.Extra != budget.More || u.Card != "" {
		t.Fatalf("usage after Allow: %+v", u)
	}
}

// A card the user closed without an answer holds a scheduled run as a busy teammate does: it
// waits, and only past RunWait is it skipped, with when Studio asks again.
func TestAClosedCardHoldsTheScheduledRuns(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.sandbox(runtime.StatusRunning, true)
	turns := &budget.Service{Store: f.st, Now: func() time.Time { return f.now }}
	f.svc.Budget = turns
	if err := f.st.SetTeammateTurnBudget(ctx, f.env.ID, f.teammate.ID, 1); err != nil {
		t.Fatal(err)
	}
	hourly := store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 0, ToHour: 24}
	task := f.due(f.scheduled("Poll", hourly, f.now))
	f.idle()
	f.now = *task.NextRunAt
	task = f.due(task)
	u, _ := turns.Usage(ctx, f.env.ID, f.teammate.ID)
	card, err := f.st.Approval(ctx, f.env.ID, u.Card)
	if err != nil {
		t.Fatal(err)
	}
	if err := turns.ApprovalKinds()[0].Decide(ctx, card, integrations.Decision{Action: integrations.Dismiss}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	task = f.due(task)
	if runs := f.runs(task); len(runs) != 1 {
		t.Fatalf("a held run was logged: %+v", runs)
	}
	f.now = f.now.Add(RunWait)
	task = f.due(task)
	runs := f.runs(task)
	if len(runs) != 2 || runs[0].Outcome != store.RunSkipped || !strings.Contains(runs[0].Reason, "asks again at") {
		t.Fatalf("past the wait: %+v", runs)
	}
}

// Once the user said not today, a scheduled run is skipped with why.
func TestNotTodaySkipsTheScheduledRuns(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.sandbox(runtime.StatusRunning, true)
	turns := &budget.Service{Store: f.st, Now: func() time.Time { return f.now }}
	f.svc.Budget = turns
	if err := f.st.SetTeammateTurnBudget(ctx, f.env.ID, f.teammate.ID, 1); err != nil {
		t.Fatal(err)
	}
	hourly := store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 0, ToHour: 24}
	task := f.due(f.scheduled("Poll", hourly, f.now))
	f.idle()
	f.now = *task.NextRunAt
	task = f.due(task)
	u, _ := turns.Usage(ctx, f.env.ID, f.teammate.ID)
	card, err := f.st.Approval(ctx, f.env.ID, u.Card)
	if err != nil {
		t.Fatal(err)
	}
	if err := turns.ApprovalKinds()[0].Decide(ctx, card, integrations.Decision{Action: integrations.Deny}); err != nil {
		t.Fatal(err)
	}
	task = f.due(task)
	runs := f.runs(task)
	if len(runs) != 2 || runs[0].Outcome != store.RunSkipped || !strings.Contains(runs[0].Reason, "not today") || task.NextRunAt == nil {
		t.Fatalf("after Not today: %+v, next %v", runs, task.NextRunAt)
	}
}
