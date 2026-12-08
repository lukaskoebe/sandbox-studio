package heartbeat

import (
	"context"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A schedule that ends after a number of runs counts the runs that started, not the ones
// skipped or Run now, and has no time left after its last.
func TestAScheduleEndsAfterItsRuns(t *testing.T) {
	f := newFixture(t)
	sb := f.sandbox(runtime.StatusRunning, true)
	ctx := context.Background()
	twice := daily
	twice.Runs = 2
	task := f.scheduled("Digest", twice, f.now)

	task = f.due(task)
	if task.ScheduleRuns != 1 || task.NextRunAt == nil {
		t.Fatalf("after the first run: %+v", task)
	}
	f.idle()
	if _, err := f.svc.RunNow(ctx, f.env.ID, f.teammate.ID, task.ID); err != nil {
		t.Fatal(err)
	}
	f.idle()
	// A run the teammate's busy computer skips doesn't count.
	f.now = *task.NextRunAt
	f.chatIn(sb, false)
	task = f.due(task)
	f.now = f.now.Add(RunWait)
	task = f.due(task)
	if task.ScheduleRuns != 1 || task.NextRunAt == nil {
		t.Fatalf("after a skipped run: %+v", task)
	}
	f.idle()
	f.now = *task.NextRunAt
	task = f.due(task)
	if task.ScheduleRuns != 2 || task.NextRunAt != nil {
		t.Fatalf("after the last run: %+v", task)
	}
}

// A schedule with a last day has no run after it.
func TestAScheduleEndsOnItsLastDay(t *testing.T) {
	f := newFixture(t)
	f.sandbox(runtime.StatusRunning, true)
	until := daily
	until.Until = f.now.Format(time.DateOnly)
	task := f.due(f.scheduled("Digest", until, f.now))
	if task.NextRunAt != nil || len(f.runs(task)) != 1 {
		t.Fatalf("after the last day's run: %+v", task)
	}
}

// endTurn runs and ends a turn of a run's chat as the chat service would, and tells the
// service.
func (f *fixture) endTurn(chatID string, changed bool, reason string) store.Chat {
	f.t.Helper()
	ctx := context.Background()
	turn, err := f.st.StartChatTurnOn(ctx, chatID, store.OriginChat, "", "")
	if err != nil {
		f.t.Fatal(err)
	}
	if turn, err = f.st.EndChatTurn(ctx, chatID, turn.ID, reason, nil); err != nil {
		f.t.Fatal(err)
	}
	c, err := f.st.Chat(ctx, f.env.ID, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	f.svc.TurnEnded(c, turn, changed)
	if c, err = f.st.Chat(ctx, f.env.ID, chatID); err != nil {
		f.t.Fatal(err)
	}
	return c
}

// A run of a quiet schedule is quiet only when Studio's records show it did nothing to see.
func TestQuietRuns(t *testing.T) {
	ctx := context.Background()
	quiet := daily
	quiet.Quiet = true
	for _, tc := range []struct {
		name   string
		quiet  bool
		sched  store.TaskSchedule
		reason string
		before func(t *testing.T, f *fixture, sb store.Sandbox)
		change bool
	}{
		{name: "nothing happened", quiet: true, sched: quiet},
		{name: "the schedule isn't quiet", sched: daily},
		{name: "files changed", sched: quiet, change: true},
		{name: "the turn failed", sched: quiet, reason: "interrupted"},
		{name: "a card", sched: quiet, before: func(t *testing.T, f *fixture, sb store.Sandbox) {
			a := store.Approval{EnvironmentID: f.env.ID, SandboxID: sb.ID, Kind: "browser.action", Subject: "s", Payload: []byte("{}")}
			if _, _, err := f.st.RequestApproval(ctx, a); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a request decided without asking", quiet: true, sched: quiet, before: func(t *testing.T, f *fixture, sb store.Sandbox) {
			a := store.Approval{EnvironmentID: f.env.ID, SandboxID: sb.ID, Kind: "network", Subject: "example.com", Payload: []byte("{}")}
			if _, err := f.st.RecordDecided(ctx, a, store.StatusApproved, ""); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			sb := f.sandbox(runtime.StatusRunning, true)
			f.now = time.Now().Truncate(time.Minute)
			task := f.due(f.scheduled("Inbox", tc.sched, f.now))
			run := f.runs(task)[0]
			f.idle()
			if tc.before != nil {
				tc.before(t, f, sb)
			}
			reason := tc.reason
			if reason == "" {
				reason = "end_turn"
			}
			c := f.endTurn(run.ChatID, tc.change, reason)
			if c.Quiet != tc.quiet {
				t.Fatalf("chat quiet = %v, want %v", c.Quiet, tc.quiet)
			}
			if got := f.runs(task)[0]; got.Quiet != tc.quiet {
				t.Fatalf("run quiet = %v, want %v", got.Quiet, tc.quiet)
			}
			if !tc.quiet {
				return
			}
			// The user writes in it: it is a quiet run no more.
			if c := f.endTurn(run.ChatID, false, "end_turn"); c.Quiet {
				t.Fatal("a later turn left the run quiet")
			}
		})
	}
}
