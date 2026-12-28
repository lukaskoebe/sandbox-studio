package reminders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// fakeMessenger writes reminders as the API's does: it starts the computer (starting, which
// err fails), claims the reminder, and queues its message (which queueErr fails).
type fakeMessenger struct {
	mu            sync.Mutex
	sent          []sent
	starting      func()
	err, queueErr error
}

func (m *fakeMessenger) SendReminder(ctx context.Context, _, chatID string, claim func(context.Context) (string, chat.FromReminder, error)) error {
	if m.starting != nil {
		m.starting()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	text, from, err := claim(ctx)
	if err != nil {
		return err
	}
	if m.queueErr != nil {
		return m.queueErr
	}
	m.sent = append(m.sent, sent{chatID, text, from})
	return nil
}

type fakeBudget struct {
	v     budget.Verdict
	spent int
}

func (b *fakeBudget) Spend(context.Context, store.Sandbox, string, string) (budget.Verdict, error) {
	b.spent++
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

// A chat holds several reminders: a new one adds to them, the answer lists them, and one is
// replaced or cancelled by its ID, or all at once.
func TestAChatHasSeveralReminders(t *testing.T) {
	f := newFixture(t)
	first := f.set(t, `{"note":"packing list","in":"1h"}`)
	second := f.set(t, `{"note":"voucher","at":"16:00"}`)
	if second.Replaced != "" || len(second.Pending) != 2 || second.Pending[0].Note != "packing list" || second.Pending[1].Note != "voucher" {
		t.Fatalf("second: %+v", second)
	}
	shown := f.set(t, `{}`)
	if len(shown.Pending) != 2 || !strings.Contains(shown.Message, "2 reminders") {
		t.Fatalf("shown: %+v", shown)
	}
	// --replace swaps one for a new one.
	third := f.set(t, `{"note":"voucher, the new date","at":"17:00","replace":"`+second.Reminder+`"}`)
	if !strings.Contains(third.Replaced, "voucher") || len(third.Pending) != 2 {
		t.Fatalf("replace: %+v", third)
	}
	_, err := f.remind(t, `{"note":"x","in":"1h","replace":"nope"}`)
	toolErr(t, err, "no pending reminder")
	// An older guest's cancel: true is refused while several are pending.
	_, err = f.remind(t, `{"cancel":true}`)
	toolErr(t, err, "say which")
	out := f.set(t, `{"cancel":"`+first.Reminder+`"}`)
	if len(out.Pending) != 1 || out.Pending[0].Reminder != third.Reminder || !strings.Contains(out.Message, "Cancelled the reminder") {
		t.Fatalf("cancel one: %+v", out)
	}
	_, err = f.remind(t, `{"cancel":"`+first.Reminder+`"}`)
	toolErr(t, err, "no pending reminder")
	// With one left, cancel: true cancels it.
	if out := f.set(t, `{"cancel":true}`); out.Reminder != third.Reminder || len(out.Pending) != 0 {
		t.Fatalf("cancel the only one: %+v", out)
	}
	f.set(t, `{"note":"a","in":"1h"}`)
	f.set(t, `{"note":"b","in":"2h"}`)
	if out := f.set(t, `{"cancel":"all"}`); !strings.Contains(out.Message, "Cancelled 2 reminders") || len(out.Pending) != 0 {
		t.Fatalf("cancel all: %+v", out)
	}
	if shown := f.set(t, `{}`); len(shown.Pending) != 0 || !strings.Contains(shown.Message, "no reminder") {
		t.Fatalf("still set: %+v", shown)
	}
	states := map[string]int{}
	for _, r := range f.list(t) {
		states[r.State]++
	}
	if states[store.ReminderCancelled] != 5 || states[store.ReminderPending] != 0 {
		t.Fatalf("states: %v", states)
	}
}

// A chat holds at most MaxPending reminders; beyond, a new one is refused, and nothing replaced.
// Two chats of a teammate that remind themselves of the same errand would do it twice, so the
// answer names the other chats' reminders; another teammate's stay out of it.
func TestTheAnswerNamesTheOtherChatsReminders(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	add := func(teammate, title, note string) {
		t.Helper()
		c, err := f.s.Store.CreateChat(ctx, store.Chat{EnvironmentID: f.c.EnvironmentID, SandboxID: f.sb.ID, TeammateID: teammate, Harness: "claude", Title: title})
		if err != nil {
			t.Fatal(err)
		}
		other := f
		other.c = c
		other.set(t, `{"in":"2h","note":"`+note+`"}`)
	}
	if out := f.set(t, `{"in":"3h","note":"first"}`); len(out.Elsewhere) != 0 || strings.Contains(out.Message, "elsewhere") {
		t.Fatalf("alone: %+v", out)
	}
	add(f.c.TeammateID, "Check-ins", "send the list")
	add("someone-else", "Other", "not yours")
	out := f.set(t, `{"in":"2h","note":"send the list"}`)
	if len(out.Pending) != 2 || len(out.Elsewhere) != 1 || out.Elsewhere[0].Chat != "Check-ins" || out.Elsewhere[0].Note != "send the list" ||
		!strings.Contains(out.Message, "happens twice") {
		t.Fatalf("set: %+v", out)
	}
	if list, err := f.remind(t, `{}`); err != nil || len(list.Elsewhere) != 1 {
		t.Fatalf("list: %+v, %v", list, err)
	}
}

func TestAChatsRemindersHaveALimit(t *testing.T) {
	f := newFixture(t)
	var first string
	for i := range MaxPending {
		out := f.set(t, fmt.Sprintf(`{"note":"n%d","in":"%dm"}`, i, i+5))
		if i == 0 {
			first = out.Reminder
		}
	}
	_, err := f.remind(t, `{"note":"one more","in":"1h"}`)
	toolErr(t, err, "the most it may")
	if out := f.set(t, `{"note":"one more","in":"1h","replace":"`+first+`"}`); len(out.Pending) != MaxPending {
		t.Fatalf("replace at the limit: %d pending", len(out.Pending))
	}
}

// Reminders that come due together wake their chat once, with each note; one due later wakes
// it again with its own.
func TestRemindersDueTogetherComeInOneMessage(t *testing.T) {
	f := newFixture(t)
	a := f.set(t, `{"note":"DM about the packing list","at":"16:00"}`)
	b := f.set(t, `{"note":"DM about the voucher","at":"16:00"}`)
	c := f.set(t, `{"note":"later one","at":"18:00"}`)
	*f.now = f.now.Add(2 * time.Hour)
	f.deliver(t)
	if len(f.msgs.sent) != 1 {
		t.Fatalf("sent %d messages", len(f.msgs.sent))
	}
	m := f.msgs.sent[0]
	if !strings.Contains(m.text, "2 reminders you set came due") || !strings.Contains(m.text, "packing list") || !strings.Contains(m.text, "voucher") ||
		strings.Contains(m.text, "later one") {
		t.Fatalf("text: %q", m.text)
	}
	if m.from.ID != a.Reminder || strings.Join(m.from.IDs, ",") != a.Reminder+","+b.Reminder {
		t.Fatalf("from: %+v", m.from)
	}
	*f.now = f.now.Add(2 * time.Hour)
	f.deliver(t)
	if len(f.msgs.sent) != 2 || f.msgs.sent[1].text != "Reminder you set at 14:05: later one" || f.msgs.sent[1].from.ID != c.Reminder || f.msgs.sent[1].from.IDs != nil {
		t.Fatalf("second: %+v", f.msgs.sent)
	}
	for _, r := range f.list(t) {
		if r.State != store.ReminderSent {
			t.Fatalf("not sent: %+v", r)
		}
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

// Closing the turns card without an answer holds a reminder: it stays pending, saying when
// Studio asks again, rather than failing as after Not today.
func TestAClosedTurnsCardHoldsAReminder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	turns := &budget.Service{Store: f.s.Store, Now: func() time.Time { return *f.now }}
	f.s.Budget = turns
	if err := f.s.Store.SetTeammateTurnBudget(ctx, f.sb.EnvironmentID, f.sb.TeammateID, 1); err != nil {
		t.Fatal(err)
	}
	if v, err := turns.Spend(ctx, f.sb, "", budget.ScheduleRun); err != nil || !v.OK {
		t.Fatalf("the day's one turn: %+v, %v", v, err)
	}
	f.set(t, `{"note":"check","in":"20m"}`)
	*f.now = f.now.Add(time.Hour)
	f.deliver(t)
	u, err := turns.Usage(ctx, f.sb.EnvironmentID, f.sb.TeammateID)
	if err != nil || u.Card == "" {
		t.Fatalf("no card asks: %+v, %v", u, err)
	}
	card, err := f.s.Store.Approval(ctx, f.sb.EnvironmentID, u.Card)
	if err != nil {
		t.Fatal(err)
	}
	// The card's closing time is the store's clock, after the fixture's: it holds the turns.
	if err := turns.ApprovalKinds()[0].Decide(ctx, card, integrations.Decision{Action: integrations.Dismiss}); err != nil {
		t.Fatal(err)
	}
	f.deliver(t)
	if list := f.list(t); list[0].State != store.ReminderPending || !strings.Contains(list[0].Reason, "asks again at") || len(f.msgs.sent) != 0 {
		t.Fatalf("held: %+v", list[0])
	}
}

// events lists what Activity recorded of a reminder, sorted: records of one second come in any order.
func (f fixture) events(t *testing.T, id string) []string {
	t.Helper()
	recs, err := f.s.Store.Approvals(context.Background(), f.sb.EnvironmentID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range recs {
		if r, err := ReadRecord(a); err == nil && a.Kind == Kind && r.ID == id {
			out = append(out, r.Event)
		}
	}
	slices.Sort(out)
	return out
}

// A reminder cancelled while its computer starts writes nothing into the chat, and one that
// ended before its delivery began spends no turn.
func TestACancelledReminderIsNotSent(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	b := &fakeBudget{v: budget.Verdict{OK: true}}
	f.s.Budget = b
	out := f.set(t, `{"note":"check the deploy","in":"20m"}`)
	*f.now = f.now.Add(20 * time.Minute)
	f.msgs.starting = func() {
		if _, err := f.s.Cancel(ctx, f.sb.EnvironmentID, out.Reminder); err != nil {
			t.Error(err)
		}
	}
	f.deliver(t)
	f.msgs.starting = nil
	if list := f.list(t); len(f.msgs.sent) != 0 || list[0].State != store.ReminderCancelled {
		t.Fatalf("cancelled while its computer started: sent %+v, %+v", f.msgs.sent, list[0])
	}
	if got := f.events(t, out.Reminder); strings.Join(got, ",") != "cancelled,set" {
		t.Fatalf("activity: %v", got)
	}

	// Found due, then cancelled before its delivery began.
	out = f.set(t, `{"note":"check again","in":"20m"}`)
	*f.now = f.now.Add(20 * time.Minute)
	due, err := f.s.Store.DueReminders(ctx, *f.now)
	if err != nil || len(due) != 1 {
		t.Fatalf("due: %+v %v", due, err)
	}
	if _, err := f.s.Cancel(ctx, f.sb.EnvironmentID, out.Reminder); err != nil {
		t.Fatal(err)
	}
	b.spent = 0
	f.s.send(f.msgs, due[:1])
	if b.spent != 0 || len(f.msgs.sent) != 0 {
		t.Fatalf("a cancelled reminder spent %d turns and sent %+v", b.spent, f.msgs.sent)
	}

	// Claimed, and then not queued: it fails, recorded once.
	f.msgs.queueErr = errors.New("the chat is gone")
	out = f.set(t, `{"note":"one more","in":"20m"}`)
	*f.now = f.now.Add(20 * time.Minute)
	f.deliver(t)
	if list := f.list(t); list[0].State != store.ReminderFailed || !strings.Contains(list[0].Reason, "the chat is gone") {
		t.Fatalf("not queued: %+v", list[0])
	}
	if got := f.events(t, out.Reminder); strings.Join(got, ",") != "failed,set" {
		t.Fatalf("activity: %v", got)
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

// A guest of a release before several reminders per chat gets what its tool text says: a new
// reminder replaces the chat's one, and a bare cancel drops the chat's reminders. A newer one
// adds, and asks which to cancel.
func TestAnOlderGuestKeepsOneReminderPerChat(t *testing.T) {
	f := newFixture(t)
	old := true
	f.s.OldGuest = func(id string) bool { return old && id == f.sb.ID }
	first := f.set(t, `{"note":"first","in":"1h"}`)
	second := f.set(t, `{"note":"second","in":"2h"}`)
	if !strings.Contains(second.Replaced, first.Reminder) || len(second.Pending) != 1 || second.Pending[0].Note != "second" {
		t.Fatalf("an old guest's second reminder: %+v", second)
	}
	// Several pending, as a newer guest left them: the old guest's cancel drops them all.
	old = false
	f.set(t, `{"note":"third","in":"3h"}`)
	if _, err := f.remind(t, `{"cancel":true}`); err == nil {
		t.Fatal("a newer guest's bare cancel with several pending didn't ask which")
	}
	old = true
	if out := f.set(t, `{"cancel":true}`); len(out.Pending) != 0 || !strings.Contains(out.Message, "Cancelled 2 reminders") {
		t.Fatalf("an old guest's cancel: %+v", out)
	}
}

// One of two reminders due together is cancelled while the computer starts: the other comes
// once, alone, and the cancelled one stays cancelled.
func TestAPartlyCancelledWakeSendsTheRest(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a := f.set(t, `{"note":"packing list","at":"16:00"}`)
	b := f.set(t, `{"note":"voucher","at":"16:00"}`)
	f.msgs.starting = func() {
		if _, err := f.s.Cancel(ctx, f.sb.EnvironmentID, a.Reminder); err != nil {
			t.Error(err)
		}
	}
	*f.now = f.now.Add(2 * time.Hour)
	f.deliver(t)
	f.msgs.starting = nil
	f.deliver(t)
	if len(f.msgs.sent) != 1 || f.msgs.sent[0].text != "Reminder you set at 14:05: voucher" || f.msgs.sent[0].from.ID != b.Reminder ||
		f.msgs.sent[0].from.IDs != nil {
		t.Fatalf("sent %+v", f.msgs.sent)
	}
	states := map[string]string{}
	for _, r := range f.list(t) {
		states[r.ID] = r.State
	}
	if states[a.Reminder] != store.ReminderCancelled || states[b.Reminder] != store.ReminderSent {
		t.Fatalf("states %v", states)
	}
	if got := f.events(t, a.Reminder); strings.Join(got, ",") != "cancelled,set" {
		t.Fatalf("the cancelled one's records: %v", got)
	}
}
