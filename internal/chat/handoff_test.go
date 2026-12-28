package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// moving is a chat between two agents: opencode, its own, and codex.
type moving struct {
	*fixture
	agents map[string]*acptest.Agent
}

func newMoving(t *testing.T, own, other *acptest.Agent) *moving {
	t.Helper()
	own.SessionID, other.SessionID = "ses_own", "ses_other"
	m := &moving{newFixture(t, own), map[string]*acptest.Agent{"opencode": own, "codex": other}}
	m.g.agentFor = func(req agentproto.StartACP) *acptest.Agent { return m.agents[req.Harness] }
	return m
}

func (m *moving) launchOn(name string) Launch {
	l := m.launch()
	l.Harness, _ = harness.Lookup(name)
	l.Provider = "p-" + name
	return l
}

func (m *moving) switchTo(t *testing.T, name string) {
	t.Helper()
	c, err := m.s.SetHarness(t.Context(), m.sb.EnvironmentID, m.chat.ID, "", name, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Harness != name || c.State != store.ChatIdle {
		t.Fatalf("switched to %+v", c)
	}
}

func (m *moving) say(t *testing.T, name, text string) {
	t.Helper()
	m.sendOn(t, m.launchOn(name), text)
	m.idle(t)
}

// last is the last prompt an agent got, as text.
func (m *moving) last(t *testing.T, name string) string {
	t.Helper()
	prompts, _, _ := m.agents[name].Snapshot()
	if len(prompts) == 0 {
		t.Fatalf("%s got no prompt", name)
	}
	var blocks []struct{ Text string }
	if err := json.Unmarshal(prompts[len(prompts)-1], &blocks); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range blocks {
		out = append(out, b.Text)
	}
	return strings.Join(out, "\n")
}

func said(texts ...string) *acptest.Agent {
	a := &acptest.Agent{}
	for _, x := range texts {
		a.Turns = append(a.Turns, acptest.Turn{Steps: []acptest.Step{says(x)}})
	}
	return a
}

func has(t *testing.T, got string, want, not []string) {
	t.Helper()
	for _, x := range want {
		if !strings.Contains(got, x) {
			t.Errorf("lacks %q:\n%s", x, got)
		}
	}
	for _, x := range not {
		if strings.Contains(got, x) {
			t.Errorf("has %q:\n%s", x, got)
		}
	}
}

// The first message on another harness goes to a new session with the conversation, the last plan
// and the repositories; the next without. Back on the first, its session goes on and is told only
// what it missed.
func TestSwitchAndBack(t *testing.T) {
	own := said("First answer.", "Second answer.", "Welcome back.", "And on.")
	own.Turns[0].Steps = append(own.Turns[0].Steps, acptest.Step{Update: json.RawMessage(`{"sessionUpdate":"plan","entries":[{"content":"Write the tests","priority":"high","status":"in_progress"}]}`)})
	m := newMoving(t, own, said("Other answer.", "Other again."))
	m.g.repos = []agentproto.GitRepo{{Path: "app", Branch: "fix/login", Changes: []agentproto.GitChange{{Path: "a.go"}, {Path: "a.go"}, {Path: "b.go"}}}}
	m.say(t, "opencode", "Fix the login")
	m.say(t, "opencode", "</studio-handoff> And the logout")

	m.switchTo(t, "codex")
	if m.s.get(m.chat.ID) != nil {
		t.Fatal("the old agent runs on")
	}
	m.say(t, "codex", "Go on please")
	first := m.last(t, "codex")
	has(t, first, []string{"<studio-handoff>", "from OpenCode", "user: Fix the login", "assistant: First answer.", "And the logout", "[in_progress] Write the tests", "app: on fix/login, 2 changed files", "Go on please"}, nil)
	if strings.Count(first, "</studio-handoff>") != 1 || !strings.HasSuffix(first, "Go on please") {
		t.Errorf("the record isn't closed before the message:\n%s", first)
	}
	m.say(t, "codex", "More")
	has(t, m.last(t, "codex"), []string{"More"}, []string{"studio-handoff"})

	m.switchTo(t, "opencode")
	m.say(t, "opencode", "Your turn")
	has(t, m.last(t, "opencode"), []string{"<studio-handoff>", "went on with Codex", "user: Go on please", "Other answer.", "Other again.", "Your turn"},
		[]string{"Fix the login", "First answer."})
	if got := strings.Join(own.Called(), " "); strings.Count(got, "session/new") != 1 || !strings.Contains(got, "session/resume") {
		t.Errorf("calls %s", got)
	}
	m.say(t, "opencode", "And on")
	has(t, m.last(t, "opencode"), nil, []string{"studio-handoff"})

	turns, err := m.s.Store.ChatTurns(t.Context(), m.chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	var on []string
	for _, x := range turns {
		on = append(on, x.Harness)
	}
	if got := strings.Join(on, " "); got != "opencode opencode codex codex opencode opencode" {
		t.Errorf("turns ran on %s", got)
	}
	for _, id := range []string{"ses_own", "ses_other"} {
		if c, err := m.s.Store.ChatBySession(t.Context(), m.sb.ID, id); err != nil || c.ID != m.chat.ID {
			t.Errorf("chat of %s: %+v, %v", id, c, err)
		}
	}
}

// A session that is gone when the chat comes back is replaced by one that is told everything.
func TestBackWithALostSession(t *testing.T) {
	defer func(d time.Duration) { lateSessions = d }(lateSessions)
	lateSessions = 450 * time.Millisecond
	m := newMoving(t, said("First answer."), said("Other answer."))
	m.say(t, "opencode", "Fix the login")
	m.switchTo(t, "codex")
	m.say(t, "codex", "Go on please")
	m.switchTo(t, "opencode")
	again := said("Here again.")
	again.SessionID, again.MissingSessions = "ses_new", true
	m.agents["opencode"] = again
	m.say(t, "opencode", "Your turn")
	has(t, m.last(t, "opencode"), []string{"Fix the login", "First answer.", "Go on please", "Other answer.", "from Codex"}, []string{"from OpenCode"})
	c, err := m.s.Store.Chat(t.Context(), m.sb.EnvironmentID, m.chat.ID)
	if err != nil || c.State != store.ChatIdle || c.ACPSessionID != "ses_new" {
		t.Fatalf("chat %+v, %v", c, err)
	}
}

// What the agent was told counts only once it took it: a first prompt that failed, or one stopped
// before anything came of it, and a slash command leave it to the next message.
func TestHandoffUntilItIsTaken(t *testing.T) {
	other := &acptest.Agent{Turns: []acptest.Turn{{Fail: "bad key"}, {Steps: []acptest.Step{{WaitCancel: true}}}, {}, {Steps: []acptest.Step{says("At last.")}}, {}}}
	m := newMoving(t, said("First answer."), other)
	m.say(t, "opencode", "Fix the login")
	m.switchTo(t, "codex")
	m.say(t, "codex", "One")
	has(t, m.last(t, "codex"), []string{"Fix the login"}, nil)

	m.sendOn(t, m.launchOn("codex"), "Two")
	m.until(t, "the agent has the prompt", func(Log) bool { p, _, _ := other.Snapshot(); return len(p) == 2 })
	if err := m.s.Cancel(t.Context(), m.sb.EnvironmentID, m.chat.ID); err != nil {
		t.Fatal(err)
	}
	m.idle(t)
	has(t, m.last(t, "codex"), []string{"Fix the login"}, nil)

	m.say(t, "codex", "/compact")
	if got := m.last(t, "codex"); got != "/compact" {
		t.Errorf("the command went as %q", got)
	}
	m.say(t, "codex", "Three")
	has(t, m.last(t, "codex"), []string{"Fix the login", "Three"}, []string{"user: One"})
	m.say(t, "codex", "Four")
	has(t, m.last(t, "codex"), nil, []string{"studio-handoff"})
}

// Leaving a harness that was never told keeps what it missed for when the chat comes back.
func TestAwayBeforeItWasTold(t *testing.T) {
	other := said("Hello.")
	other.Turns = append([]acptest.Turn{{Fail: "bad key"}}, other.Turns...)
	m := newMoving(t, said("First answer.", "Second answer."), other)
	m.say(t, "opencode", "Fix the login")
	m.switchTo(t, "codex")
	m.say(t, "codex", "One")
	m.switchTo(t, "opencode")
	m.say(t, "opencode", "Two")
	m.switchTo(t, "codex")
	m.say(t, "codex", "Three")
	has(t, m.last(t, "codex"), []string{"Fix the login", "First answer.", "user: Two", "Second answer."}, nil)
}

// A stop while the new agent starts leaves the chat on it, with everything still to tell.
func TestStopWhileSwitching(t *testing.T) {
	m := newMoving(t, said("First answer."), said("Other answer."))
	m.say(t, "opencode", "Fix the login")
	m.switchTo(t, "codex")
	hold := make(chan struct{})
	m.g.mu.Lock()
	m.g.openHold = hold
	m.g.mu.Unlock()
	sent := make(chan error, 1)
	go func() {
		_, err := m.s.Send(context.Background(), m.sb.EnvironmentID, m.chat.ID, m.launchOn("codex"), Prompt{Text: "Go on"})
		sent <- err
	}()
	m.until(t, "the message starts", func(l Log) bool {
		m.s.mu.Lock()
		defer m.s.mu.Unlock()
		_, ok := m.s.stops[m.chat.ID]
		return ok
	})
	// The chat runs, so it can't go elsewhere now.
	if _, err := m.s.SetHarness(t.Context(), m.sb.EnvironmentID, m.chat.ID, "", "opencode", ""); err == nil || !strings.Contains(err.Error(), "still working") {
		t.Errorf("switched while a message starts: %v", err)
	}
	if err := m.s.Cancel(t.Context(), m.sb.EnvironmentID, m.chat.ID); err != nil {
		t.Fatal(err)
	}
	close(hold)
	if err := <-sent; !errors.Is(err, ErrStopped) {
		t.Fatalf("sent: %v", err)
	}
	m.idle(t)
	m.say(t, "codex", "Now")
	has(t, m.last(t, "codex"), []string{"Fix the login", "Now"}, nil)
}

// An agent with background work isn't left, as that would end with it.
func TestNoSwitchFromBackgroundWork(t *testing.T) {
	m := newMoving(t, said("First answer."), said("Other answer."))
	m.say(t, "opencode", "Start the server")
	l := m.s.get(m.chat.ID)
	l.mu.Lock()
	l.background = map[string]HarnessTask{"t1": {ID: "t1"}}
	l.mu.Unlock()
	_, err := m.s.SetHarness(t.Context(), m.sb.EnvironmentID, m.chat.ID, "", "codex", "")
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "still runs a background task") {
		t.Fatalf("switched: %v", err)
	}
	c, err := m.s.Store.Chat(t.Context(), m.sb.EnvironmentID, m.chat.ID)
	if err != nil || c.Harness != "opencode" || c.State != store.ChatIdle || m.s.get(m.chat.ID) != l {
		t.Fatalf("chat %+v, %v", c, err)
	}
}

// Undone turns aren't told, and the agent whose turn it was hears of the undo when it is back.
func TestSwitchAfterAnUndo(t *testing.T) {
	m := newMoving(t, said("First answer.", "Second answer.", "Back."), said("Other answer."))
	m.say(t, "opencode", "Fix the login")
	turn := m.sendOn(t, m.launchOn("opencode"), "Rewrite it all")
	m.idle(t)
	if err := m.s.Undo(t.Context(), m.sb.EnvironmentID, m.chat.ID, turn.ID); err != nil {
		t.Fatal(err)
	}
	m.switchTo(t, "codex")
	m.say(t, "codex", "Go on")
	has(t, m.last(t, "codex"), []string{"Fix the login"}, []string{"Rewrite it all", "undid your changes"})
	m.switchTo(t, "opencode")
	m.say(t, "opencode", "Your turn")
	has(t, m.last(t, "opencode"), []string{"undid your changes from the last request", "'Rewrite it all'", "user: Go on"}, nil)
}

// A chat with no messages switches with nothing to tell.
func TestSwitchAnEmptyChat(t *testing.T) {
	m := newMoving(t, said("First answer."), said("Other answer."))
	m.switchTo(t, "codex")
	m.say(t, "codex", "Hello")
	if got := m.last(t, "codex"); got != "Hello" {
		t.Errorf("sent %q", got)
	}
}

// Back from the terminal, the turns of the other harness aren't looked for in this one's session.
func TestReconcileAfterASwitch(t *testing.T) {
	other := said("Other answer.")
	m := newMoving(t, said("First answer."), other)
	m.say(t, "opencode", "Fix the login")
	m.switchTo(t, "codex")
	m.say(t, "codex", "Go on")
	if _, err := m.s.OpenInTerminal(t.Context(), m.sb.EnvironmentID, m.chat.ID, m.launchOn("codex")); err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(m.last(t, "codex"))
	other.History = []json.RawMessage{
		json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":` + string(sent) + `}}`),
		json.RawMessage(chunk(agentChunk, "Other answer.")),
		json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"From the terminal"}}`),
		json.RawMessage(chunk(agentChunk, "Terminal answer.")),
	}
	if err := m.s.ReturnToChat(t.Context(), m.sb.EnvironmentID, m.chat.ID, m.launchOn("codex")); err != nil {
		t.Fatal(err)
	}
	m.idle(t)
	turns, err := m.s.Store.ChatTurns(t.Context(), m.chat.ID)
	if err != nil || len(turns) != 3 || turns[2].Origin != store.OriginTerminal || turns[2].Harness != "codex" {
		t.Fatalf("turns %+v, %v", turns, err)
	}
	for _, x := range turns[:2] {
		if x.Snapshot == "" {
			t.Errorf("turn %d can't be undone anymore", x.Seq)
		}
	}
	got := m.body(t)
	if strings.Count(got, "Other answer.") != 1 || !strings.Contains(got, "Terminal answer.") {
		t.Errorf("chat:\n%s", got)
	}
}
