package reminders

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type sent struct {
	chatID, text string
	from         chat.FromReminder
}

type fakeMessenger struct {
	mu   sync.Mutex
	sent []sent
	err  error
}

func (m *fakeMessenger) SendReminder(_ context.Context, _, chatID, text string, from chat.FromReminder) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, sent{chatID, text, from})
	return nil
}

type fakeBudget struct{ v budget.Verdict }

func (b *fakeBudget) Spend(context.Context, store.Sandbox, string) (budget.Verdict, error) {
	return b.v, nil
}

type fixture struct {
	s    *Service
	sb   store.Sandbox
	c    store.Chat
	now  *time.Time
	msgs *fakeMessenger
}

func newFixture(t *testing.T) fixture {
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
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Atlas", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: tm.ID, Harness: "claude", Title: "Deploy"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 14, 5, 0, 0, time.Local)
	msgs := &fakeMessenger{}
	s := &Service{Store: st, Now: func() time.Time { return now }}
	s.SetMessenger(msgs)
	return fixture{s, sb, c, &now, msgs}
}

func (f fixture) remind(t *testing.T, args string) (remindOut, error) {
	t.Helper()
	ctx := agentproto.WithCallerChat(context.Background(), f.c.ID)
	out, err := f.s.remind(ctx, f.sb, json.RawMessage(args))
	if err != nil {
		return remindOut{}, err
	}
	return out.(remindOut), nil
}

// set is remind for a call that must succeed.
func (f fixture) set(t *testing.T, args string) remindOut {
	t.Helper()
	out, err := f.remind(t, args)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f fixture) list(t *testing.T) []store.Reminder {
	t.Helper()
	list, err := f.s.Store.Reminders(context.Background(), f.sb.EnvironmentID, store.ReminderFilter{ChatID: f.c.ID}, 10)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func (f fixture) deliver(t *testing.T) {
	t.Helper()
	if err := f.s.sendDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
}

func toolErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !integrations.IsToolError(err) || !strings.Contains(err.Error(), want) {
		t.Fatalf("want a tool error with %q, got %v", want, err)
	}
}

func TestWhen(t *testing.T) {
	now := time.Date(2026, 12, 8, 14, 5, 0, 0, time.Local)
	for _, c := range []struct {
		in, at string
		want   time.Time
		err    string
	}{
		{in: "20m", want: now.Add(20 * time.Minute)},
		{in: "1h30m", want: now.Add(90 * time.Minute)},
		{in: "3d", want: now.AddDate(0, 0, 3)},
		{in: "1d12h", want: now.Add(36 * time.Hour)},
		{at: "16:30", want: time.Date(2026, 12, 8, 16, 30, 0, 0, time.Local)},
		{at: "09:00", want: time.Date(2026, 12, 9, 9, 0, 0, 0, time.Local)},
		{at: now.Add(2 * time.Hour).Format(time.RFC3339), want: now.Add(2 * time.Hour)},
		{in: "30s", err: "at least a minute"},
		{in: "8d", err: "at most 7 days"},
		{in: "soon", err: "no span of time"},
		{at: "teatime", err: "no time"},
		{in: "1h", at: "16:00", err: "not both"},
		{err: "say when"},
	} {
		got, err := When(c.in, c.at, now)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("When(%q, %q): want %q, got %v", c.in, c.at, c.err, err)
			}
			continue
		}
		if err != nil || !got.Equal(c.want) {
			t.Errorf("When(%q, %q) = %v, %v; want %v", c.in, c.at, got, err, c.want)
		}
	}
}

// A reminder comes back into its chat once, at its time, as Studio's message.
func TestAReminderWakesItsChatOnce(t *testing.T) {
	f := newFixture(t)
	out, err := f.remind(t, `{"note":"check the deploy","in":"20m"}`)
	if err != nil {
		t.Fatal(err)
	}
	if out.Due != Clock(f.now.Add(20*time.Minute), *f.now) || !strings.Contains(out.Message, "Reminder you set at 14:05: check the deploy") {
		t.Fatalf("answer: %+v", out)
	}
	f.deliver(t)
	if len(f.msgs.sent) != 0 {
		t.Fatal("sent before its time")
	}
	*f.now = f.now.Add(20 * time.Minute)
	f.deliver(t)
	f.deliver(t)
	if len(f.msgs.sent) != 1 {
		t.Fatalf("sent %d times", len(f.msgs.sent))
	}
	m := f.msgs.sent[0]
	if m.chatID != f.c.ID || m.text != "Reminder you set at 14:05: check the deploy" || m.from.ID != out.Reminder {
		t.Fatalf("sent %+v", m)
	}
	list := f.list(t)
	if len(list) != 1 || list[0].State != store.ReminderSent || list[0].Chat != "Deploy" || list[0].Computer != "api" {
		t.Fatalf("list: %+v", list)
	}
	recs, err := f.s.Store.Approvals(context.Background(), f.sb.EnvironmentID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	for _, a := range recs {
		if a.Kind == Kind {
			r, _ := ReadRecord(a)
			events = append(events, r.Event)
		}
	}
	if len(events) != 2 {
		t.Fatalf("activity: %v", events)
	}
}

func TestAChatHasOneReminder(t *testing.T) {
	f := newFixture(t)
	if _, err := f.remind(t, `{"note":"first","in":"1h"}`); err != nil {
		t.Fatal(err)
	}
	out, err := f.remind(t, `{"note":"second","at":"16:00"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Replaced, "first") {
		t.Fatalf("replaced: %+v", out)
	}
	list := f.list(t)
	if len(list) != 2 || list[0].Note != "second" || list[0].State != store.ReminderPending || list[1].State != store.ReminderCancelled {
		t.Fatalf("list: %+v", list)
	}
	shown, err := f.remind(t, `{}`)
	if err != nil || shown.Note != "second" {
		t.Fatalf("shown: %+v %v", shown, err)
	}
	if _, err := f.remind(t, `{"cancel":true}`); err != nil {
		t.Fatal(err)
	}
	if shown, _ := f.remind(t, `{}`); shown.Reminder != "" {
		t.Fatalf("still set: %+v", shown)
	}
}

func TestRemindRefuses(t *testing.T) {
	f := newFixture(t)
	_, err := f.remind(t, `{"in":"20m"}`)
	toolErr(t, err, "needs a note")
	_, err = f.remind(t, `{"note":"x","in":"10s"}`)
	toolErr(t, err, "at least a minute")
	_, err = f.remind(t, `{"note":"`+strings.Repeat("x", MaxNote+1)+`","in":"20m"}`)
	toolErr(t, err, "characters long")
	_, err = f.s.remind(context.Background(), f.sb, json.RawMessage(`{"note":"x","in":"20m"}`))
	toolErr(t, err, "no chat Studio runs")
	if _, err := f.s.Store.SetChatState(context.Background(), f.sb.EnvironmentID, f.c.ID, store.ChatTerminal); err != nil {
		t.Fatal(err)
	}
	_, err = f.remind(t, `{"note":"x","in":"20m"}`)
	toolErr(t, err, "terminal")
}

// The user cancels a reminder; a chat in the terminal drops it; a deleted chat takes it along.
func TestRemindersEndWithoutBeingSent(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	out := f.set(t, `{"note":"one","in":"20m"}`)
	r, err := f.s.Cancel(ctx, f.sb.EnvironmentID, out.Reminder)
	if err != nil || r.State != store.ReminderCancelled {
		t.Fatalf("cancel: %+v %v", r, err)
	}
	if _, err := f.s.Cancel(ctx, f.sb.EnvironmentID, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cancel a stranger: %v", err)
	}

	f.set(t, `{"note":"two","in":"20m"}`)
	c, err := f.s.Store.SetChatState(ctx, f.sb.EnvironmentID, f.c.ID, store.ChatTerminal)
	if err != nil {
		t.Fatal(err)
	}
	f.s.DropChat(ctx, c)
	if list := f.list(t); list[0].State != store.ReminderDropped {
		t.Fatalf("after the terminal: %+v", list[0])
	}

	// One the terminal took after it was set, found at its time.
	if _, err := f.s.Store.SetChatState(ctx, f.sb.EnvironmentID, f.c.ID, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	f.set(t, `{"note":"three","in":"20m"}`)
	if _, err := f.s.Store.SetChatState(ctx, f.sb.EnvironmentID, f.c.ID, store.ChatTerminal); err != nil {
		t.Fatal(err)
	}
	*f.now = f.now.Add(time.Hour)
	f.deliver(t)
	if list := f.list(t); list[0].Note != "three" || list[0].State != store.ReminderDropped || len(f.msgs.sent) != 0 {
		t.Fatalf("at its time: %+v", list[0])
	}

	if _, err := f.s.Store.SetChatState(ctx, f.sb.EnvironmentID, f.c.ID, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	*f.now = f.now.Add(-time.Hour)
	f.set(t, `{"note":"four","in":"20m"}`)
	if err := f.s.Store.DeleteChat(ctx, f.sb.EnvironmentID, f.c.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.s.Store.Reminders(ctx, f.sb.EnvironmentID, store.ReminderFilter{}, 10); len(list) != 0 {
		t.Fatalf("after the chat went: %+v", list)
	}
}

// Past the teammate's turns of the day a reminder waits for the card; Not today fails it.
func TestAReminderSpendsATurn(t *testing.T) {
	f := newFixture(t)
	b := &fakeBudget{v: budget.Verdict{Card: "card", Reason: "Atlas has used its 48 turns of the day"}}
	f.s.Budget = b
	f.set(t, `{"note":"check","in":"20m"}`)
	*f.now = f.now.Add(time.Hour)
	f.deliver(t)
	list := f.list(t)
	if list[0].State != store.ReminderPending || !strings.Contains(list[0].Reason, "48 turns") || len(f.msgs.sent) != 0 {
		t.Fatalf("waiting: %+v", list[0])
	}
	b.v = budget.Verdict{OK: true}
	f.deliver(t)
	if list := f.list(t); list[0].State != store.ReminderSent || len(f.msgs.sent) != 1 {
		t.Fatalf("allowed: %+v", list[0])
	}

	f.set(t, `{"note":"again","in":"20m"}`)
	*f.now = f.now.Add(time.Hour)
	b.v = budget.Verdict{Refused: true, Reason: "the user said not today"}
	f.deliver(t)
	if list := f.list(t); list[0].State != store.ReminderFailed || list[0].Reason != "the user said not today" {
		t.Fatalf("refused: %+v", list[0])
	}
}

func TestAReminderThatCantBeWrittenFails(t *testing.T) {
	f := newFixture(t)
	f.msgs.err = errors.New("api did not start")
	f.set(t, `{"note":"check","in":"20m"}`)
	*f.now = f.now.Add(time.Hour)
	f.deliver(t)
	if list := f.list(t); list[0].State != store.ReminderFailed || !strings.Contains(list[0].Reason, "api did not start") {
		t.Fatalf("failed: %+v", list[0])
	}
}

func TestReminderText(t *testing.T) {
	set := time.Date(2026, 12, 8, 14, 5, 0, 0, time.Local)
	if got := chat.ReminderText("check", set, set.Add(time.Hour)); got != "Reminder you set at 14:05: check" {
		t.Fatal(got)
	}
	if got := chat.ReminderText("check", set, set.AddDate(0, 0, 2)); got != "Reminder you set on Tue 8 Dec at 14:05: check" {
		t.Fatal(got)
	}
}
