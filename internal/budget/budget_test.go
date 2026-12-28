package budget

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func newService(t *testing.T, perDay int) (*Service, store.Sandbox, *time.Time) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Atlas", Harness: "claude", Role: "Backend"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	s := &Service{Store: st, Now: func() time.Time { return now }}
	if _, err := s.SetPerDay(ctx, env.ID, tm.ID, perDay); err != nil {
		t.Fatal(err)
	}
	return s, sb, &now
}

func spend(t *testing.T, s *Service, sb store.Sandbox, kind string) Verdict {
	t.Helper()
	v, err := s.Spend(context.Background(), sb, "", kind)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func decide(t *testing.T, s *Service, sb store.Sandbox, id, action string) {
	t.Helper()
	a, err := s.Store.Approval(context.Background(), sb.EnvironmentID, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.decide(context.Background(), a, integrations.Decision{Action: action}); err != nil {
		t.Fatal(err)
	}
}

func TestANewTeammateHas48TurnsADay(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	env, _ := st.CreateEnvironment(ctx, "Acme")
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Atlas", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st.TeammateTurnBudget(ctx, env.ID, tm.ID); err != nil || n != 48 || store.DefaultTurnBudget != 48 {
		t.Fatalf("budget = %d, %v; want 48", n, err)
	}
}

func TestTheBudgetAsksPastItsTurns(t *testing.T) {
	s, sb, _ := newService(t, 3)
	for i := range 3 {
		if v := spend(t, s, sb, ScheduleRun); !v.OK {
			t.Fatalf("turn %d: %+v", i+1, v)
		}
	}
	v := spend(t, s, sb, Watch)
	if v.OK || v.Card == "" || v.Refused || !strings.Contains(v.Reason, "Atlas has used its 3 turns of the day") {
		t.Fatalf("past the budget: %+v", v)
	}
	a, err := s.Store.Approval(context.Background(), sb.EnvironmentID, v.Card)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := ReadCard(a)
	if a.Kind != Kind || a.Subject != "Atlas has used its 3 turns of the day" || c.Used != 3 || c.Kinds[ScheduleRun] != 3 || c.More != More || c.Limit != 3 {
		t.Fatalf("card: %+v %+v", a, c)
	}
	// Another turn waits for the same card.
	if again := spend(t, s, sb, Reminder); again.OK || again.Card != v.Card {
		t.Fatalf("again: %+v, want the same card", again)
	}
	// Allow gives 24 more today.
	decide(t, s, sb, v.Card, integrations.Allow)
	for i := range More {
		if v := spend(t, s, sb, Own); !v.OK {
			t.Fatalf("allowed turn %d: %+v", i+1, v)
		}
	}
	next := spend(t, s, sb, Own)
	if next.OK || next.Card == "" || next.Card == v.Card {
		t.Fatalf("past the allowed turns: %+v, want a new card", next)
	}
	a, _ = s.Store.Approval(context.Background(), sb.EnvironmentID, next.Card)
	if a.Subject != "Atlas has used its 27 turns of the day" {
		t.Fatalf("subject %q", a.Subject)
	}
	u, err := s.Usage(context.Background(), sb.EnvironmentID, sb.TeammateID)
	if err != nil || u.Used != 27 || u.Extra != More || u.Card != next.Card || u.Kinds[Own] != More || u.Kinds[ScheduleRun] != 3 {
		t.Fatalf("usage: %+v, %v", u, err)
	}
}

func TestNotTodayRefusesUntilTomorrow(t *testing.T) {
	s, sb, now := newService(t, 1)
	spend(t, s, sb, ScheduleRun)
	v := spend(t, s, sb, ScheduleRun)
	decide(t, s, sb, v.Card, integrations.Deny)
	if v := spend(t, s, sb, ScheduleRun); v.OK || !v.Refused || v.Card != "" || !strings.Contains(v.Reason, "not today") {
		t.Fatalf("after not today: %+v", v)
	}
	*now = now.Add(24 * time.Hour)
	if v := spend(t, s, sb, ScheduleRun); !v.OK {
		t.Fatalf("the next day: %+v", v)
	}
}

func TestAClosedCardHoldsTheTurnsAnHour(t *testing.T) {
	s, sb, now := newService(t, 1)
	// The card's decided time is the store's clock, so the day is today's: set before the
	// turns, or they would count on another day than the one Spend reads after.
	*now = time.Now()
	spend(t, s, sb, ScheduleRun)
	v := spend(t, s, sb, ScheduleRun)
	decide(t, s, sb, v.Card, integrations.Dismiss)
	// Closing the card holds the turns, unlike Not today: they wait until Studio asks again.
	if v := spend(t, s, sb, ScheduleRun); v.OK || v.Refused || v.Card != "" || v.Until.Before(*now) || v.Until.After(now.Add(notNowFor+time.Minute)) ||
		!strings.Contains(v.Reason, "asks again at "+v.Until.In(time.Local).Format("15:04")) {
		t.Fatalf("after closing the card: %+v", v)
	}
	closed := *now
	*now = now.Add(notNowFor + time.Minute)
	if Day(*now) != Day(closed) {
		// Run late in the evening, the hour crossed midnight: the new day's one turn comes first.
		spend(t, s, sb, ScheduleRun)
	}
	if again := spend(t, s, sb, ScheduleRun); again.OK || again.Card == "" || again.Card == v.Card {
		t.Fatalf("an hour later: %+v, want a new card", again)
	}
}

func TestAPastDaysCardExpires(t *testing.T) {
	s, sb, now := newService(t, 1)
	spend(t, s, sb, ScheduleRun)
	v := spend(t, s, sb, ScheduleRun)
	*now = now.Add(24 * time.Hour)
	if err := s.closePast(context.Background()); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Store.Approval(context.Background(), sb.EnvironmentID, v.Card)
	if c, _ := ReadCard(a); a.Status != store.StatusDismissed || c.State != Expired {
		t.Fatalf("yesterday's card: %s %+v", a.Status, c)
	}
	if err := s.decide(context.Background(), a, integrations.Decision{Action: integrations.Allow}); !errors.Is(err, store.ErrApprovalDecided) {
		t.Fatalf("answering an expired card: %v", err)
	}
}

func TestRaisingTheBudgetClosesTheCard(t *testing.T) {
	s, sb, _ := newService(t, 1)
	spend(t, s, sb, ScheduleRun)
	v := spend(t, s, sb, ScheduleRun)
	u, err := s.SetPerDay(context.Background(), sb.EnvironmentID, sb.TeammateID, 5)
	if err != nil || u.Card != "" || u.PerDay != 5 {
		t.Fatalf("raised: %+v, %v", u, err)
	}
	a, _ := s.Store.Approval(context.Background(), sb.EnvironmentID, v.Card)
	if c, _ := ReadCard(a); a.Status != store.StatusDismissed || c.State != Raised {
		t.Fatalf("card after raising the budget: %s %+v", a.Status, c)
	}
	if v := spend(t, s, sb, ScheduleRun); !v.OK {
		t.Fatalf("after raising: %+v", v)
	}
	if _, err := s.SetPerDay(context.Background(), sb.EnvironmentID, sb.TeammateID, MaxPerDay+1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("too many: %v", err)
	}
}

func TestNoLimitAndNoTeammate(t *testing.T) {
	s, sb, _ := newService(t, 0)
	for range 100 {
		if v := spend(t, s, sb, Own); !v.OK {
			t.Fatalf("no limit: %+v", v)
		}
	}
	sb.TeammateID = ""
	if v := spend(t, s, sb, Own); !v.OK {
		t.Fatalf("no teammate: %+v", v)
	}
}

// Past its share of the subscription's week a teammate starts nothing on its own, the day's first
// turn too: a card asks, Allow gives 24 more that day, and a higher share lets it go on.
func TestAShareOfTheWeek(t *testing.T) {
	ctx := context.Background()
	s, sb, now := newService(t, 0)
	p, err := s.Store.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: sb.EnvironmentID, Name: "Claude", Kind: "claude_subscription"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		t.Fatal(err)
	}
	tm.ProviderID = p.ID
	if _, err := s.Store.UpdateTeammate(ctx, tm); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetWeekShare(ctx, sb.EnvironmentID, tm.ID, 101); !errors.Is(err, ErrInvalid) {
		t.Fatalf("101 percent: %v", err)
	}
	if u, err := s.SetWeekShare(ctx, sb.EnvironmentID, tm.ID, 20); err != nil || !u.Subscription || u.WeekShare != 20 || u.Week != nil {
		t.Fatalf("set: %+v %v", u, err)
	}
	if v := spend(t, s, sb, Watch); !v.OK {
		t.Fatalf("nothing known of the week: %+v", v)
	}
	week := store.ProviderWeek{Used: 60, ResetsAt: now.Add(72 * time.Hour), SeenAt: *now}
	if err := s.Store.SetProviderWeek(ctx, p.ID, week, tm.ID, 19.5); err != nil {
		t.Fatal(err)
	}
	if v := spend(t, s, sb, Watch); !v.OK {
		t.Fatalf("within its share: %+v", v)
	}
	week.Used = 61
	if err := s.Store.SetProviderWeek(ctx, p.ID, week, tm.ID, 1); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(24 * time.Hour) // a new day doesn't help
	v := spend(t, s, sb, Watch)
	if v.OK || v.Card == "" || !strings.Contains(v.Reason, "Atlas has used its 20% of the subscription's week") {
		t.Fatalf("past it: %+v", v)
	}
	a, err := s.Store.Approval(ctx, sb.EnvironmentID, v.Card)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := ReadCard(a); err != nil || c.Week == nil || c.Week.Used != 20.5 || c.Week.All != 61 || c.Used != 0 {
		t.Fatalf("card: %+v %v", c, err)
	}
	decide(t, s, sb, v.Card, integrations.Allow)
	for i := range More {
		if v := spend(t, s, sb, Watch); !v.OK {
			t.Fatalf("allowed turn %d: %+v", i, v)
		}
	}
	if v = spend(t, s, sb, Watch); v.OK || v.Card == "" {
		t.Fatalf("past the allowed ones: %+v", v)
	}
	if u, err := s.SetWeekShare(ctx, sb.EnvironmentID, tm.ID, 50); err != nil || u.Card != "" || u.Extra != 0 || u.Week == nil || u.Week.Used != 20.5 {
		t.Fatalf("raised: %+v %v", u, err)
	}
	if v := spend(t, s, sb, Watch); !v.OK {
		t.Fatalf("after raising it: %+v", v)
	}
	if u, err := s.SetWeekShare(ctx, sb.EnvironmentID, tm.ID, 20); err != nil || u.WeekShare != 20 {
		t.Fatal(u, err)
	}
	decide(t, s, sb, spend(t, s, sb, Watch).Card, integrations.Deny)
	if v := spend(t, s, sb, Watch); !v.Refused {
		t.Fatalf("after not today: %+v", v)
	}
	*now = now.Add(72 * time.Hour) // the week is over
	if v := spend(t, s, sb, Watch); !v.OK {
		t.Fatalf("in the next week: %+v", v)
	}
}
