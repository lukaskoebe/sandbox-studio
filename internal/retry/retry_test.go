package retry

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/fallback"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const limitText = "The request failed: You've hit your 5-hour limit · resets 11:10am (UTC)"

type fixture struct {
	t       *testing.T
	st      *store.Store
	s       *Service
	now     time.Time
	env     string
	sb      store.Sandbox
	mate    store.Teammate
	markers []string
	sent    []chat.Prompt
	sendErr error
	onReady func() // called once the computer is ready, before the claim
}

func (f *fixture) AddRetryMarker(_ context.Context, _, _, text string) error {
	f.markers = append(f.markers, text)
	return nil
}

func newFixture(t *testing.T) *fixture {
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
	f := &fixture{t: t, st: st, env: env.ID, now: time.Now().UTC().Truncate(time.Second)}
	if f.mate, err = st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude"}); err != nil {
		t.Fatal(err)
	}
	if f.sb, err = st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev", TeammateID: f.mate.ID}); err != nil {
		t.Fatal(err)
	}
	answers := &fallback.Watch{Now: func() time.Time { return f.now }}
	f.s = &Service{Store: st, Now: func() time.Time { return f.now }, Random: func(time.Duration) time.Duration { return 0 }}
	f.s.Use(f, func(_ context.Context, c store.Chat, text string) (fallback.Failure, bool) {
		return answers.Why(c.SandboxID, "", text)
	},
		func(ctx context.Context, envID, chatID string, p chat.Prompt, claim func(context.Context) error) error {
			if f.sendErr != nil {
				return f.sendErr
			}
			if f.onReady != nil {
				f.onReady()
			}
			if err := claim(ctx); err != nil {
				return err
			}
			f.sent = append(f.sent, p)
			// The chat works from here on, until turn ends one in it.
			_, err := st.SetChatState(ctx, envID, chatID, store.ChatRunning, store.ChatIdle)
			return err
		})
	return f
}

func (f *fixture) chat(taskID string) store.Chat {
	f.t.Helper()
	c, err := f.st.CreateChat(context.Background(), store.Chat{EnvironmentID: f.env, SandboxID: f.sb.ID, TeammateID: f.mate.ID, Harness: "claude",
		Title: "Inbox", TaskID: taskID, State: store.ChatIdle})
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// turn runs a turn in c that p began, with tools calls, and ends it with the failure text, or well
// without one.
func (f *fixture) turn(c store.Chat, p chat.UserBody, alone bool, tools int, failure string) store.ChatTurn {
	f.t.Helper()
	ctx := context.Background()
	start := f.st.StartChatTurnOn
	if alone {
		start = f.st.StartChatTurnAlone
	}
	t, err := start(ctx, c.ID, store.OriginChat, "", "")
	if err != nil {
		f.t.Fatal(err)
	}
	add := func(kind string, body any) {
		raw, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		if _, err := f.st.AddChatItem(ctx, store.ChatItem{ChatID: c.ID, TurnID: t.ID, Kind: kind, Body: raw}); err != nil {
			f.t.Fatal(err)
		}
	}
	add(chat.KindUser, p)
	for range tools {
		add(chat.KindTool, chat.ToolBody{Title: "ls"})
	}
	reason := "end_turn"
	if failure != "" {
		reason = chat.StopInterrupted
		add(chat.KindAgent, chat.TextBody{Text: strings.TrimPrefix(failure, "The request failed: ")}) // as Claude Code does
		add(chat.KindMarker, chat.MarkerBody{Kind: chat.MarkerError, Text: failure})
	}
	if t, err = f.st.EndChatTurn(ctx, c.ID, t.ID, reason, nil); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.st.SetChatState(ctx, f.env, c.ID, store.ChatIdle, store.ChatRunning); err != nil && !errors.Is(err, store.ErrConflict) {
		f.t.Fatal(err)
	}
	f.s.TurnEnded(c, t)
	return t
}

// due is when the chat's first retry is due; zero for none, and while it runs.
func (f *fixture) due(c store.Chat) time.Time {
	f.t.Helper()
	if list := f.retries(c); len(list) > 0 {
		return list[0].DueAt
	}
	return time.Time{}
}

func (f *fixture) retries(c store.Chat) []store.TurnRetry {
	f.t.Helper()
	list, err := f.st.TurnRetries(context.Background(), c.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f *fixture) tick() {
	f.s.sendDue(context.Background())
	f.s.Wait()
}

func run(at time.Time) chat.UserBody {
	return chat.UserBody{Text: "Check the inbox", Run: &chat.FromRun{RunID: "run-1", DueAt: &at, At: at}}
}

func TestALimitIsTriedAgainAtItsReset(t *testing.T) {
	f := newFixture(t)
	day := f.now.AddDate(0, 0, 1)
	f.now = time.Date(day.Year(), day.Month(), day.Day(), 9, 40, 0, 0, time.UTC)
	c := f.chat("")
	f.turn(c, run(f.now), true, 0, limitText)
	want := time.Date(day.Year(), day.Month(), day.Day(), 11, 11, 0, 0, time.UTC)
	if got := f.due(c); !got.Equal(want) {
		t.Fatalf("due %v, want %v", got, want)
	}
	if len(f.markers) != 1 || !strings.Contains(f.markers[0], want.In(time.Local).Format("15:04")) {
		t.Errorf("markers %q", f.markers)
	}
	if f.tick(); len(f.sent) != 0 {
		t.Fatal("sent before the reset")
	}
	f.now = want
	f.tick()
	if len(f.sent) != 1 || f.sent[0].Text != "Check the inbox" || f.sent[0].Run == nil || f.sent[0].Run.RunID != "run-1" {
		t.Fatalf("sent %+v", f.sent)
	}
	if f.tick(); len(f.sent) != 1 {
		t.Error("sent twice")
	}
	f.turn(c, run(f.now), true, 1, "")
	if list := f.retries(c); len(list) != 0 {
		t.Errorf("a retry after it went well: %+v", list)
	}
}

// Chats that met the same limit come back apart from each other, never before the reset, and each
// says its own time, which is the one it is kept with.
func TestTriesSpreadOut(t *testing.T) {
	f := newFixture(t)
	f.s.Random = nil
	day := f.now.AddDate(0, 0, 1)
	f.now = time.Date(day.Year(), day.Month(), day.Day(), 9, 40, 0, 0, time.UTC)
	reset := time.Date(day.Year(), day.Month(), day.Day(), 11, 10, 0, 0, time.UTC)
	seen := map[time.Time]bool{}
	for i := range 20 {
		c := f.chat("")
		f.turn(c, run(f.now), true, 0, limitText)
		due := f.due(c)
		if due.Before(reset.Add(margin)) || due.After(reset.Add(margin+spread)) {
			t.Fatalf("due %v for a reset at %v", due, reset)
		}
		if !strings.Contains(f.markers[i], due.In(time.Local).Format("15:04")) {
			t.Errorf("due %v, the chat says %q", due, f.markers[i])
		}
		seen[due] = true
	}
	if len(seen) < 2 {
		t.Error("every chat comes back at the same time")
	}
	c := f.chat("")
	f.turn(c, run(f.now), true, 0, "The request failed: 529 Overloaded")
	if d := f.due(c).Sub(f.now); d < 5*time.Minute || d > 7*time.Minute+30*time.Second {
		t.Errorf("after an outage in %v", d)
	}
}

func TestBegunWorkGoesOn(t *testing.T) {
	f := newFixture(t)
	c := f.chat("")
	f.turn(c, run(f.now), true, 2, limitText)
	f.now = f.due(c)
	f.tick()
	if len(f.sent) != 1 || f.sent[0].Text != GoOn || f.sent[0].Run == nil {
		t.Fatalf("sent %+v", f.sent)
	}
}

func TestAnOutageBacksOffAndEnds(t *testing.T) {
	f := newFixture(t)
	c := f.chat("")
	for i, wait := range []time.Duration{5, 10, 20, 40, 60, 60} {
		f.turn(c, run(f.now), true, 0, "The request failed: 529 Overloaded")
		if got := f.due(c).Sub(f.now); got != wait*time.Minute {
			t.Fatalf("try %d waits %v, want %v minutes", i+1, got, wait)
		}
		f.now = f.due(c)
		f.tick()
		if len(f.sent) != i+1 {
			t.Fatalf("try %d: %d sent", i+1, len(f.sent))
		}
	}
	f.turn(c, run(f.now), true, 0, "The request failed: 529 Overloaded")
	if got := f.due(c); !got.IsZero() || !strings.Contains(f.markers[len(f.markers)-1], "leaves it") {
		t.Errorf("due %v, markers %q", got, f.markers)
	}
}

func TestNotTriedAgain(t *testing.T) {
	for name, do := range map[string]func(f *fixture, c store.Chat){
		"the user's message": func(f *fixture, c store.Chat) { f.turn(c, chat.UserBody{Text: "hi"}, false, 0, limitText) },
		"another failure": func(f *fixture, c store.Chat) {
			f.turn(c, run(f.now), true, 0, "The request failed: 401 unauthorized")
		},
		"Studio's /compact": func(f *fixture, c store.Chat) {
			b := run(f.now)
			b.Run.Compact = true
			f.turn(c, b, true, 0, limitText)
		},
		"another teammate's question": func(f *fixture, c store.Chat) {
			f.turn(c, chat.UserBody{Text: "q", Peer: &chat.FromPeer{ID: "p"}}, true, 0, limitText)
		},
		"the user wrote since": func(f *fixture, c store.Chat) {
			f.turn(c, run(f.now), true, 0, limitText)
			f.turn(c, chat.UserBody{Text: "hi"}, false, 0, "")
		},
	} {
		f := newFixture(t)
		c := f.chat("")
		do(f, c)
		if got := f.due(c); !got.IsZero() {
			t.Errorf("%s: due %v", name, got)
		}
	}
}

func TestDroppedWhileItsComputerStarts(t *testing.T) {
	f := newFixture(t)
	c := f.chat("")
	f.turn(c, run(f.now), true, 0, limitText)
	f.now = f.due(c)
	f.onReady = func() { f.turn(c, chat.UserBody{Text: "hi"}, false, 0, "") }
	f.tick()
	if len(f.sent) != 0 || !f.due(c).IsZero() {
		t.Errorf("sent %+v, due %v", f.sent, f.due(c))
	}
}

func TestASendThatFailedIsTriedLater(t *testing.T) {
	f := newFixture(t)
	c := f.chat("")
	f.turn(c, run(f.now), true, 0, limitText)
	f.sendErr = errors.New("dev did not start")
	for range MaxTries - 1 {
		f.now = f.due(c)
		f.tick()
		if got := f.due(c).Sub(f.now); got != 5*time.Minute {
			t.Fatalf("due in %v", got)
		}
	}
	f.now = f.due(c)
	f.tick()
	if !f.due(c).IsZero() || !strings.Contains(f.markers[len(f.markers)-1], "dev did not start") {
		t.Errorf("due %v, markers %q", f.due(c), f.markers)
	}
}

func TestTheSchedulesNextRunComesFirst(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		next   time.Duration // 0: the schedule ended
		paused bool
		again  bool
	}{
		"sooner": {next: 3 * time.Minute}, "later": {next: 48 * time.Hour, again: true}, "its last run": {again: true}, "paused": {next: 48 * time.Hour, paused: true},
	} {
		f := newFixture(t)
		task := store.Task{EnvironmentID: f.env, TeammateID: f.mate.ID, Title: "Inbox", Status: store.TaskOpen, CreatedBy: store.TaskByUser,
			Schedule: &store.TaskSchedule{Repeat: "days", Time: "09:00", Days: []string{"mon"}, Paused: c.paused}}
		if c.next > 0 {
			at := f.now.Add(c.next)
			task.NextRunAt = &at
		}
		task, err := f.st.CreateTask(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		ch := f.chat(task.ID)
		f.turn(ch, run(f.now), true, 0, limitText)
		if got := !f.due(ch).IsZero(); got != c.again {
			t.Errorf("%s: tried again: %v", name, got)
		}
	}
}

func TestWaitsForAnotherChat(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	c, other := f.chat(""), f.chat("")
	f.turn(c, run(f.now), true, 0, limitText)
	if _, err := f.st.SetChatState(ctx, f.env, other.ID, store.ChatRunning, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	f.now = f.due(c)
	if f.tick(); len(f.sent) != 0 {
		t.Fatal("sent beside another chat's turn")
	}
	f.now = f.now.Add(busyFor)
	if f.tick(); len(f.sent) != 1 {
		t.Error("not sent after an hour")
	}
}

func news(text string) chat.UserBody {
	return chat.UserBody{Text: text, Reminder: &chat.FromReminder{}}
}

func TestEachTurnOfAChatIsTriedAgain(t *testing.T) {
	f := newFixture(t)
	c := f.chat("")
	f.turn(c, news("Look at the build"), true, 1, limitText)
	f.turn(c, news("Water the plants"), true, 0, limitText)
	f.turn(c, news("Stretch"), true, 1, "") // one that goes well calls off neither
	if list := f.retries(c); len(list) != 2 {
		t.Fatalf("kept %+v", list)
	}
	f.now = f.retries(c)[1].DueAt
	f.tick()
	if len(f.sent) != 1 || !strings.HasPrefix(f.sent[0].Text, goOnWith) || !strings.HasSuffix(f.sent[0].Text, "Look at the build") {
		t.Fatalf("sent %+v", f.sent)
	}
	f.turn(c, news(f.sent[0].Text), true, 1, "")
	f.tick()
	// The agent worked in the chat since, though not on this one: the message is quoted all the same.
	if len(f.sent) != 2 || !strings.HasSuffix(f.sent[1].Text, "Water the plants") {
		t.Fatalf("sent %+v", f.sent)
	}
	f.turn(c, news(f.sent[1].Text), true, 1, "")
	if list := f.retries(c); len(list) != 0 {
		t.Errorf("left %+v", list)
	}

	f.turn(c, news("Look at the build"), true, 0, limitText)
	f.turn(c, news("Water the plants"), true, 0, limitText)
	f.turn(c, chat.UserBody{Text: "hi"}, false, 0, "")
	if list := f.retries(c); len(list) != 0 {
		t.Errorf("kept %+v after the user wrote", list)
	}
}

func TestALaterRunTakesTheRetrysPlace(t *testing.T) {
	f := newFixture(t)
	c := f.chat("")
	f.turn(c, run(f.now), true, 0, limitText)
	later := run(f.now)
	later.Run.RunID = "run-2"
	f.turn(c, later, true, 1, "")
	f.now = f.due(c)
	if f.tick(); len(f.sent) != 0 || len(f.retries(c)) != 0 {
		t.Errorf("sent %+v, kept %+v", f.sent, f.retries(c))
	}
}

func TestWaitsForTheChatsOwnTurn(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	c := f.chat("")
	f.turn(c, news("Look at the build"), true, 0, limitText)
	if _, err := f.st.SetChatState(ctx, f.env, c.ID, store.ChatRunning, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	f.now = f.due(c).Add(2 * busyFor)
	if f.tick(); len(f.sent) != 0 || len(f.retries(c)) != 1 {
		t.Fatalf("sent %+v, kept %+v", f.sent, f.retries(c))
	}
	if _, err := f.st.SetChatState(ctx, f.env, c.ID, store.ChatIdle, store.ChatRunning); err != nil {
		t.Fatal(err)
	}
	if f.tick(); len(f.sent) != 1 {
		t.Error("not sent once the chat was idle")
	}
}

func TestNewsInARoutinesChat(t *testing.T) {
	f := newFixture(t)
	next := f.now.Add(3 * time.Minute)
	task, err := f.st.CreateTask(context.Background(), store.Task{EnvironmentID: f.env, TeammateID: f.mate.ID, Title: "Inbox", Status: store.TaskOpen, CreatedBy: store.TaskByUser,
		Schedule: &store.TaskSchedule{Repeat: "days", Time: "09:00", Days: []string{"mon"}, Paused: true}, NextRunAt: &next})
	if err != nil {
		t.Fatal(err)
	}
	c := f.chat(task.ID)
	f.turn(c, news("Look at the build"), true, 0, limitText)
	f.now = f.due(c)
	if f.tick(); len(f.sent) != 1 {
		t.Error("the routine's schedule held back a reminder")
	}
}

func TestATryThatMayNotGo(t *testing.T) {
	f := newFixture(t)
	c := f.chat("")
	f.turn(c, run(f.now), true, 0, limitText)
	until := f.due(c).Add(9 * time.Hour)
	f.now, f.sendErr = f.due(c), NotNow{Until: until, Reason: "the turns of the day are used"}
	f.tick()
	if list := f.retries(c); len(list) != 1 || !list[0].DueAt.Equal(until) || list[0].Tries != 1 {
		t.Fatalf("kept %+v", list)
	}
	f.now, f.sendErr = until, Never{Reason: "it no longer takes steps"}
	f.tick()
	if len(f.retries(c)) != 0 || !strings.Contains(f.markers[len(f.markers)-1], "it no longer takes steps") {
		t.Errorf("kept %+v, markers %q", f.retries(c), f.markers)
	}
}

func TestATryCutOffByAStop(t *testing.T) {
	ctx := context.Background()
	for _, began := range []bool{false, true} {
		f := newFixture(t)
		c := f.chat("")
		f.turn(c, run(f.now), true, 0, limitText)
		f.now = f.due(c)
		f.tick() // claimed, and Studio stops
		if began {
			if _, err := f.st.StartChatTurnAlone(ctx, c.ID, store.OriginChat, "", ""); err != nil {
				t.Fatal(err)
			}
		}
		// At its next start the chats come first: none works any more.
		if _, err := f.st.SetChatState(ctx, f.env, c.ID, store.ChatIdle, store.ChatRunning); err != nil {
			t.Fatal(err)
		}
		if err := f.s.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		if f.tick(); len(f.sent) == 2 == began {
			t.Errorf("its turn began: %v; sent %d times", began, len(f.sent))
		}
	}
}
