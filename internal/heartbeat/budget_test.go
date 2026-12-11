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

	// The second scheduled run waits for the card, logged skipped with why, its time kept.
	f.now = *task.NextRunAt
	task = f.due(task)
	runs := f.runs(task)
	if len(runs) != 3 || runs[0].Outcome != store.RunSkipped || !strings.Contains(runs[0].Reason, "card that asks the user for more") ||
		!task.NextRunAt.Equal(f.now) {
		t.Fatalf("a run past the budget: %+v, next %v", runs, task.NextRunAt)
	}
	skipped := runs[0].ID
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
	// Its skip becomes the run.
	if runs := f.runs(task); len(runs) != 3 || runs[0].Outcome != store.RunStarted || runs[0].ID != skipped || runs[0].ChatID == "" {
		t.Fatalf("after Allow: %+v", runs)
	}
	if !task.NextRunAt.After(f.now) {
		t.Fatalf("next after Allow: %v", task.NextRunAt)
	}
	if u, _ := turns.Usage(ctx, f.env.ID, f.teammate.ID); u.Used != 2 || u.Extra != budget.More || u.Card != "" {
		t.Fatalf("usage after Allow: %+v", u)
	}
}

// A card the user closed without an answer holds a scheduled run: it waits, logged skipped
// with when Studio asks again, and past the hour catch-up allows it is missed with that.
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
	due := *task.NextRunAt
	f.now = f.now.Add(time.Minute)
	task = f.due(task)
	runs := f.runs(task)
	if len(runs) != 2 || runs[0].Outcome != store.RunSkipped || !strings.Contains(runs[0].Reason, "asks again at") || !task.NextRunAt.Equal(due) {
		t.Fatalf("a held run: %+v, next %v", runs, task.NextRunAt)
	}
	// Past RunWait it still waits: a busy teammate's wait is not the fix's.
	f.now = due.Add(RunWait)
	if task = f.due(task); len(f.runs(task)) != 2 || f.runs(task)[0].Outcome != store.RunSkipped || !task.NextRunAt.Equal(due) {
		t.Fatalf("past the wait: %+v", f.runs(task))
	}
	// An hour on, the hourly schedule's next time is due too: it waits in its place.
	f.now = due.Add(CatchUp)
	task = f.due(task)
	runs = f.runs(task)
	if len(runs) != 3 || runs[1].Outcome != store.RunMissed || !strings.Contains(runs[1].Reason, "asks again at") || !runs[1].DueAt.Equal(due) ||
		runs[0].Outcome != store.RunSkipped || !runs[0].DueAt.Equal(f.now) || !task.NextRunAt.Equal(f.now) {
		t.Fatalf("past the hour: %+v, next %v", runs, task.NextRunAt)
	}
}

// Once the user said not today, a scheduled run is skipped with why, and runs once they give
// the teammate more turns within the hour.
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
	// The budget lifted in the settings, the run goes.
	if _, err := turns.SetPerDay(ctx, f.env.ID, f.teammate.ID, 0); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(20 * time.Minute)
	task = f.due(task)
	if runs := f.runs(task); len(runs) != 2 || runs[0].Outcome != store.RunStarted || !task.NextRunAt.After(f.now) {
		t.Fatalf("after the budget was lifted: %+v, next %v", runs, task.NextRunAt)
	}
}

// A run that waits for the turns of the day runs when the day turns, within its hour.
func TestARunWaitsForTheNextDaysTurns(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.sandbox(runtime.StatusRunning, true)
	turns := &budget.Service{Store: f.st, Now: func() time.Time { return f.now }}
	f.svc.Budget = turns
	f.svc.NoWait = []string{budget.Kind}
	if err := f.st.SetTeammateTurnBudget(ctx, f.env.ID, f.teammate.ID, 1); err != nil {
		t.Fatal(err)
	}
	f.now = time.Date(2026, 10, 13, 23, 0, 0, 0, time.Local)
	late := store.TaskSchedule{Repeat: store.RepeatDays, Days: daily.Days, Time: "23:30"}
	early := f.due(f.scheduled("Early", daily, f.now)) // spends the day's turn
	if runs := f.runs(early); len(runs) != 1 || runs[0].Outcome != store.RunStarted {
		t.Fatalf("the day's turn: %+v", runs)
	}
	f.idle()
	f.now = time.Date(2026, 10, 13, 23, 30, 0, 0, time.Local)
	task := f.due(f.scheduled("Nightly", late, f.now))
	if runs := f.runs(task); len(runs) != 1 || runs[0].Outcome != store.RunSkipped {
		t.Fatalf("past the budget: %+v", runs)
	}
	f.now = time.Date(2026, 10, 14, 0, 10, 0, 0, time.Local)
	task = f.due(task)
	if runs := f.runs(task); len(runs) != 1 || runs[0].Outcome != store.RunStarted || !runs[0].DueAt.Equal(time.Date(2026, 10, 13, 23, 30, 0, 0, time.Local)) {
		t.Fatalf("the next day: %+v", runs)
	}
}
