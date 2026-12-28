package nextstep

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type sentStep struct {
	chatID, text string
	from         chat.FromNext
}

// fakeMessenger takes what the service writes into chats.
type fakeMessenger struct {
	mu      sync.Mutex
	steps   []sentStep
	notes   []chat.FromSuggestion
	texts   []string
	waiting []chat.FromNext // steps on a chat's queue
	err     error
	before  func()
}

func (m *fakeMessenger) SendNext(_ context.Context, _, chatID, text string, from chat.FromNext) error {
	if m.before != nil {
		m.before()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.steps = append(m.steps, sentStep{chatID, text, from})
	return nil
}

func (m *fakeMessenger) SendNote(_ context.Context, _, _, text string, from chat.FromSuggestion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notes, m.texts = append(m.notes, from), append(m.texts, text)
	return nil
}

func (m *fakeMessenger) UnqueueNext(context.Context, string, string) []chat.FromNext {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.waiting
	m.waiting = nil
	return out
}

type fixture struct {
	t    *testing.T
	s    *Service
	st   *store.Store
	env  string
	tm   store.Teammate
	sb   store.Sandbox
	c    store.Chat
	now  time.Time
	msgs *fakeMessenger
}

func newFixture(t *testing.T, level string) *fixture {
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
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Atlas", Harness: "claude", OnItsOwn: level})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: tm.ID, Harness: "claude", Title: "Imports"})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, st: st, env: env.ID, tm: tm, sb: sb, c: c, msgs: &fakeMessenger{},
		now: time.Date(2026, 11, 20, 10, 0, 0, 0, time.Local)}
	clock := func() time.Time { return f.now }
	f.s = &Service{Store: st, Now: clock, Budget: &budget.Service{Store: st, Now: clock}}
	f.s.SetMessenger(f.msgs)
	t.Cleanup(f.s.Wait)
	return f
}

// turn starts a turn of the chat.
func (f *fixture) turn() store.ChatTurn {
	f.t.Helper()
	f.state(store.ChatRunning)
	t, err := f.st.StartChatTurn(context.Background(), f.c.ID, store.OriginChat, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

// end ends a turn and waits for what that starts.
func (f *fixture) end(t store.ChatTurn, reason string) {
	f.t.Helper()
	t.StopReason = reason
	c, err := f.st.Chat(context.Background(), f.env, f.c.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	f.s.TurnEnded(c, t)
	defer f.state(store.ChatIdle)
	if err := end(f.st.EndChatTurn(context.Background(), f.c.ID, t.ID, reason, nil)); err != nil {
		f.t.Fatal(err)
	}
	f.s.Wait()
}

func (f *fixture) state(state string) {
	f.t.Helper()
	if _, err := f.st.SetChatState(context.Background(), f.env, f.c.ID, state, store.ChatIdle, store.ChatRunning); err != nil {
		f.t.Fatal(err)
	}
}

func end(_ store.ChatTurn, err error) error { return err }

func (f *fixture) call(title, brief string) (answer, error) {
	raw, _ := json.Marshal(map[string]string{"title": title, "brief": brief})
	v, err := f.s.next(agentproto.WithCallerChat(context.Background(), f.c.ID), f.sb, raw)
	a, _ := v.(answer)
	return a, err
}

func (f *fixture) must(title string) answer {
	f.t.Helper()
	a, err := f.call(title, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

func (f *fixture) cards(status string) []ProposedStep {
	f.t.Helper()
	list, err := f.st.ApprovalsByKind(context.Background(), Kind, status, 50)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []ProposedStep
	for _, a := range list {
		p, err := Read(a)
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func (f *fixture) decide(d integrations.Decision) error {
	f.t.Helper()
	list, err := f.st.ApprovalsByKind(context.Background(), Kind, store.StatusPending, 50)
	if err != nil || len(list) != 1 {
		f.t.Fatalf("%d cards wait, %v", len(list), err)
	}
	err = f.s.decide(context.Background(), list[0], d)
	f.s.Wait()
	return err
}

func (f *fixture) level(level string) {
	f.t.Helper()
	if _, err := f.st.SetTeammateOnItsOwn(context.Background(), f.env, f.tm.ID, &level, nil); err != nil {
		f.t.Fatal(err)
	}
}

// Off, `studio next` says so and sets nothing.
func TestOff(t *testing.T) {
	f := newFixture(t, store.OwnOff)
	_, err := f.call("Look at the import", "")
	if err == nil || !strings.Contains(err.Error(), "the user hasn't turned this on") {
		t.Fatalf("err %v", err)
	}
	if list, _ := f.st.LiveNextSteps(context.Background(), "", ""); len(list) != 0 || len(f.cards("")) != 0 {
		t.Fatalf("something was set: %+v", list)
	}
}

// At suggests, a step is a card until the user applies it; nothing runs by itself.
func TestSuggests(t *testing.T) {
	f := newFixture(t, store.OwnSuggests)
	turn := f.turn()
	a, err := f.call("Look at\n the import", "Profile it.\x1b[2J\nDone when it is known why.")
	if err != nil || a.Status != "proposed" || a.Approval == "" {
		t.Fatalf("%+v %v", a, err)
	}
	f.end(turn, acp.StopEndTurn)
	if len(f.msgs.steps) != 0 {
		t.Fatalf("a proposed step ran: %+v", f.msgs.steps)
	}
	cards := f.cards(store.StatusPending)
	if len(cards) != 1 || cards[0].Title != "Look at the import" || strings.Contains(cards[0].Brief, "\x1b") || cards[0].ChatTitle != "Imports" {
		t.Fatalf("cards %+v", cards)
	}
	// One waits per chat: a newer one takes its place.
	f.must("Fix the import")
	if cards = f.cards(store.StatusPending); len(cards) != 1 || cards[0].Title != "Fix the import" {
		t.Fatalf("cards %+v", cards)
	}
	if err := f.decide(integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	if len(f.msgs.steps) != 1 || !f.msgs.steps[0].from.Applied || f.msgs.steps[0].text != "Fix the import" {
		t.Fatalf("applied %+v", f.msgs.steps)
	}
	// The user's Apply is no turn of its own.
	if n, _ := f.s.Used(context.Background(), f.tm.ID); n != 0 {
		t.Errorf("%d own turns used", n)
	}
	// The card takes one answer.
	list, _ := f.st.ApprovalsByKind(context.Background(), Kind, store.StatusApproved, 5)
	if err := f.s.decide(context.Background(), list[0], integrations.Decision{Action: integrations.Allow}); !errors.Is(err, store.ErrApprovalDecided) {
		t.Errorf("second answer: %v", err)
	}
}

func TestDeclineWithNote(t *testing.T) {
	f := newFixture(t, store.OwnSuggests)
	a := f.must("Rewrite the parser")
	if err := f.decide(integrations.Decision{Action: integrations.Deny, Note: " Not now. "}); err != nil {
		t.Fatal(err)
	}
	if len(f.msgs.steps) != 0 || len(f.msgs.notes) != 1 || !f.msgs.notes[0].Next || f.msgs.texts[0] != "Not now." {
		t.Fatalf("steps %+v notes %+v %q", f.msgs.steps, f.msgs.notes, f.msgs.texts)
	}
	got, _ := f.st.Approval(context.Background(), f.env, a.Approval)
	v, done, err := f.s.outcome(context.Background(), got)
	if err != nil || !done || v["status"] != Declined || v["note"] != "Not now." {
		t.Fatalf("outcome %v %t %v", v, done, err)
	}
}

func TestCappedPerHour(t *testing.T) {
	f := newFixture(t, store.OwnSuggests)
	for range MaxPerHour {
		f.must("Look at the import")
	}
	if _, err := f.call("Once more", ""); err == nil {
		t.Fatal("no cap")
	}
	f.now = f.now.Add(61 * time.Minute)
	f.must("Once more")
}

// At acts, the step starts once the turn ended, and counts.
func TestActs(t *testing.T) {
	f := newFixture(t, store.OwnActs)
	turn := f.turn()
	if a := f.must("Look at the import"); a.Status != "queued" {
		t.Fatalf("%+v", a)
	}
	if len(f.msgs.steps) != 0 {
		t.Fatal("it started inside the turn")
	}
	f.end(turn, acp.StopEndTurn)
	if len(f.msgs.steps) != 1 || f.msgs.steps[0].from.Applied || len(f.cards("")) != 0 {
		t.Fatalf("steps %+v cards %+v", f.msgs.steps, f.cards(""))
	}
	d, err := f.st.TeammateTurnDay(context.Background(), f.tm.ID, budget.Day(f.now))
	if err != nil || d.Turns != 1 || d.Kinds[budget.Next] != 1 {
		t.Fatalf("turns of the day %+v %v", d, err)
	}
	// The same step again is proposed.
	turn = f.turn()
	if a := f.must("look at the import."); a.Status != "proposed" {
		t.Fatalf("a repeat: %+v", a)
	}
	// Another one starts.
	if a := f.must("Fix the import"); a.Status != "queued" || len(f.cards(store.StatusPending)) != 0 {
		t.Fatalf("%+v, cards %+v", a, f.cards(store.StatusPending))
	}
	f.end(turn, acp.StopEndTurn)
	if len(f.msgs.steps) != 2 {
		t.Fatalf("steps %+v", f.msgs.steps)
	}
}

// Past the own turns of the day, a step is a card that says so.
func TestOwnTurnsUsedUp(t *testing.T) {
	f := newFixture(t, store.OwnActs)
	if _, err := f.st.SetTeammateOnItsOwn(context.Background(), f.env, f.tm.ID, nil, new(1)); err != nil {
		t.Fatal(err)
	}
	turn := f.turn()
	f.must("First")
	f.end(turn, acp.StopEndTurn)
	turn = f.turn()
	if a := f.must("Second"); a.Status != "proposed" || !strings.Contains(a.Message, "used its 1 own turn today") {
		t.Fatalf("%+v", a)
	}
	f.end(turn, acp.StopEndTurn)
	if len(f.msgs.steps) != 1 {
		t.Fatalf("steps %+v", f.msgs.steps)
	}
	// Tomorrow it goes on.
	f.now = f.now.Add(24 * time.Hour)
	turn = f.turn()
	f.must("Third")
	f.end(turn, acp.StopEndTurn)
	if len(f.msgs.steps) != 2 {
		t.Fatalf("steps %+v", f.msgs.steps)
	}
}

// The turns of the day count too: past them the step waits for the user.
func TestDailyBudget(t *testing.T) {
	f := newFixture(t, store.OwnActs)
	if err := f.st.SetTeammateTurnBudget(context.Background(), f.env, f.tm.ID, 1); err != nil {
		t.Fatal(err)
	}
	if v, err := f.s.Budget.Spend(context.Background(), f.sb, "", budget.ScheduleRun); err != nil || !v.OK {
		t.Fatalf("%+v %v", v, err)
	}
	turn := f.turn()
	f.must("Look at the import")
	f.end(turn, acp.StopEndTurn)
	cards := f.cards(store.StatusPending)
	if len(f.msgs.steps) != 0 || len(cards) != 1 || cards[0].Why == "" {
		t.Fatalf("steps %+v cards %+v", f.msgs.steps, cards)
	}
}

// A turn the user stopped, or that failed, starts nothing after it.
func TestStoppedTurn(t *testing.T) {
	for _, reason := range []string{acp.StopCancelled, "max_tokens", ""} {
		f := newFixture(t, store.OwnActs)
		turn := f.turn()
		f.must("Look at the import")
		f.end(turn, reason)
		if cards := f.cards(store.StatusPending); len(f.msgs.steps) != 0 || len(cards) != 1 || cards[0].Why == "" {
			t.Errorf("%q: steps %+v cards %+v", reason, f.msgs.steps, cards)
		}
	}
}

// Switched off, what waits is dropped: the queued step, the one on the chat's queue, the card.
func TestSwitchedOff(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, store.OwnActs)
	turn := f.turn()
	f.must("Look at the import")
	f.level(store.OwnOff)
	f.s.Changed(ctx, f.env, f.tm.ID)
	f.end(turn, acp.StopEndTurn)
	if list, _ := f.st.LiveNextSteps(ctx, "", ""); len(list) != 0 || len(f.msgs.steps) != 0 || len(f.cards("")) != 0 {
		t.Fatalf("live %+v, steps %+v", list, f.msgs.steps)
	}

	f = newFixture(t, store.OwnSuggests)
	a := f.must("Look at the import")
	f.level(store.OwnOff)
	f.s.Changed(ctx, f.env, f.tm.ID)
	if got, _ := f.st.Approval(ctx, f.env, a.Approval); got.Status != store.StatusDismissed {
		t.Fatalf("card %+v", got)
	}

	// Switched off between the turn's end and the step's start, also without Changed.
	f = newFixture(t, store.OwnActs)
	turn = f.turn()
	f.must("Look at the import")
	f.level(store.OwnOff)
	f.end(turn, acp.StopEndTurn)
	if len(f.msgs.steps) != 0 {
		t.Fatalf("steps %+v", f.msgs.steps)
	}

	// Set to suggests, a step that waited for its turn is a card.
	f = newFixture(t, store.OwnActs)
	turn = f.turn()
	f.must("Look at the import")
	f.level(store.OwnSuggests)
	f.s.Changed(ctx, f.env, f.tm.ID)
	f.end(turn, acp.StopEndTurn)
	if len(f.msgs.steps) != 0 || len(f.cards(store.StatusPending)) != 1 {
		t.Fatalf("steps %+v cards %+v", f.msgs.steps, f.cards(""))
	}
}

// A level taken back while the computer starts stops the step before it is written.
func TestSwitchedOffWhileStarting(t *testing.T) {
	f := newFixture(t, store.OwnActs)
	turn := f.turn()
	f.must("Look at the import")
	f.msgs.before, f.msgs.err = func() { f.level(store.OwnOff) }, ErrLevel
	f.end(turn, acp.StopEndTurn)
	list, _ := f.st.LiveNextSteps(context.Background(), "", "")
	if len(list) != 0 || len(f.cards("")) != 0 {
		t.Fatalf("live %+v", list)
	}
}

// Studio stopped in the middle of the turn that set a step: it is a card after the restart,
// never a turn nobody expects.
func TestRestart(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, store.OwnActs)
	f.turn()
	f.must("Look at the import")
	f.state(store.ChatIdle) // as chat.Service.Recover leaves it
	after := &Service{Store: f.st, Now: f.s.Now, Budget: f.s.Budget}
	after.SetMessenger(f.msgs)
	if err := after.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if cards := f.cards(store.StatusPending); len(f.msgs.steps) != 0 || len(cards) != 1 || !strings.Contains(cards[0].Why, "interrupted") {
		t.Fatalf("steps %+v cards %+v", f.msgs.steps, cards)
	}
}

// A chat that is deleted takes its step along, and the sweep closes the card.
func TestChatDeleted(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, store.OwnSuggests)
	a := f.must("Look at the import")
	if err := f.st.DeleteChat(ctx, f.env, f.c.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.Approval(ctx, f.env, a.Approval); got.Status != store.StatusDismissed {
		t.Fatalf("card %+v", got)
	}
}

func TestRefusals(t *testing.T) {
	f := newFixture(t, store.OwnActs)
	for title, brief := range map[string]string{"": "", " \n": "x", strings.Repeat("a", MaxTitle+1): "", "ok": strings.Repeat("b", MaxBrief+1)} {
		if _, err := f.call(title, brief); err == nil {
			t.Errorf("%.20q took", title)
		}
	}
	if _, err := f.s.next(context.Background(), f.sb, json.RawMessage(`{"title":"x"}`)); err == nil {
		t.Error("a call from no chat took")
	}
	if _, err := f.s.next(agentproto.WithCallerChat(context.Background(), f.c.ID), f.sb, json.RawMessage(`{"title":"x","level":"acts"}`)); err == nil {
		t.Error("an unknown argument took")
	}
	other, err := f.st.CreateSandbox(context.Background(), store.Sandbox{EnvironmentID: f.env, Name: "web", TeammateID: f.tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.next(agentproto.WithCallerChat(context.Background(), f.c.ID), other, json.RawMessage(`{"title":"x"}`)); err == nil {
		t.Error("another computer's chat took")
	}
}
