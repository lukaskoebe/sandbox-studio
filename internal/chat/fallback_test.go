package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// on is the fixture's launch on a provider.
func (f *fixture) on(provider, model string, fallback bool) Launch {
	l := f.launch()
	l.Provider, l.Model, l.ModelName, l.Fallback, l.Alone = provider, model, model, fallback, true
	return l
}

func (f *fixture) sendOn(t *testing.T, l Launch, text string) store.ChatTurn {
	t.Helper()
	turn, err := f.s.Send(context.Background(), f.sb.EnvironmentID, f.chat.ID, l, Prompt{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func (f *fixture) idle(t *testing.T) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if c, err := f.s.Store.Chat(t.Context(), f.sb.EnvironmentID, f.chat.ID); err == nil && c.State == store.ChatIdle {
			return
		}
	}
	t.Fatal("the turn didn't end")
}

func says(text string) acptest.Step {
	b, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}})
	return acptest.Step{Update: b}
}

// body is every item of the chat as JSON lines, "kind body".
func (f *fixture) body(t *testing.T) string {
	t.Helper()
	items, err := f.s.Store.ChatItems(t.Context(), f.chat.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, it := range items {
		b.WriteString(it.Kind + " " + string(it.Body) + "\n")
	}
	return b.String()
}

// A turn whose model fails goes on as the same turn: on another model of the same agent, with
// the prompt again when nothing was done, and else with a word to go on.
func TestFallBack(t *testing.T) {
	agent := &acptest.Agent{Turns: []acptest.Turn{
		{Fail: "429 rate limit"}, {Steps: []acptest.Step{says("Done by the other.")}},
		{Steps: []acptest.Step{says("Half of it")}, Fail: "overloaded"}, {Steps: []acptest.Step{says("the other half.")}},
		{Fail: "still at the limit"},
	}}
	f := newFixture(t, agent)
	var failures []string
	f.s.Fallback = func(_ context.Context, _ store.Chat, failure string, _ bool) (Switch, bool) {
		failures = append(failures, failure)
		return Switch{Launch: f.on("p", "small", true), Text: "p reached its limit. Going on with small."}, true
	}
	ended := 0
	f.s.OnTurnEnd = func(store.Chat, store.ChatTurn, bool) { ended++ }
	f.sendOn(t, f.on("p", "", false), "Do it")
	f.idle(t)
	got := f.body(t)
	if ended != 1 || len(failures) != 1 || !strings.Contains(failures[0], "429 rate limit") ||
		!strings.Contains(got, "Going on with small") || !strings.Contains(got, "Done by the other.") || strings.Contains(got, "The request failed") {
		t.Fatalf("ended %d, failures %q, chat:\n%s", ended, failures, got)
	}
	prompts, _, _ := agent.Snapshot()
	if len(prompts) != 2 || !strings.Contains(string(prompts[1]), "Do it") {
		t.Fatalf("prompts %s", prompts)
	}
	if m := agent.SwitchedModels(); len(m) != 1 || m[0] != "small" {
		t.Fatalf("models %v", m)
	}
	turns, err := f.s.Store.ChatTurns(t.Context(), f.chat.ID)
	if err != nil || len(turns) != 1 || turns[0].Model != "small" || turns[0].StopReason != "end_turn" {
		t.Fatalf("turns %+v, %v", turns, err)
	}

	f.sendOn(t, f.on("p", "", false), "More") // its own model serves again, then fails halfway
	f.idle(t)
	prompts, _, _ = agent.Snapshot()
	if len(prompts) != 4 || strings.Contains(string(prompts[3]), "More") || !strings.Contains(string(prompts[3]), "Go on with the user's last message") {
		t.Fatalf("prompts %s", prompts)
	}

	f.sendOn(t, f.on("p", "small", true), "On the fallback") // which has none of its own
	f.idle(t)
	if got := f.body(t); len(failures) != 2 || !strings.Contains(got, "The request failed: still at the limit") {
		t.Fatalf("failures %q, chat:\n%s", failures, got)
	}
}

// Another provider's agent is a new process that resumes the session, and the next message on
// the teammate's own starts another.
func TestFallBackProvider(t *testing.T) {
	agent := &acptest.Agent{Turns: []acptest.Turn{{Fail: "503"}, {Steps: []acptest.Step{says("Here.")}}, {Steps: []acptest.Step{says("Back.")}}}}
	f := newFixture(t, agent)
	f.s.Fallback = func(context.Context, store.Chat, string, bool) (Switch, bool) {
		return Switch{Launch: f.on("q", "other", true), Text: "Going on with q."}, true
	}
	f.sendOn(t, f.on("p", "", false), "Do it")
	f.idle(t)
	if got := f.body(t); !strings.Contains(got, "Here.") {
		t.Fatalf("chat:\n%s", got)
	}
	l := f.s.get(f.chat.ID)
	if l == nil || l.provider != "q" || !l.fallback {
		t.Fatalf("runs on %+v", l)
	}
	own := f.on("p", "", false)
	own.DefaultModel = "big"
	f.sendOn(t, own, "Again")
	f.idle(t)
	if back := f.s.get(f.chat.ID); back == nil || back == l || back.provider != "p" || back.fallback {
		t.Fatalf("runs on %+v", back)
	}
	if on, err := f.s.Store.ChatOnFallback(t.Context(), f.chat.ID); err != nil || on {
		t.Fatalf("still marked: %v, %v", on, err)
	}
	if got := f.body(t); !strings.Contains(got, "Back.") {
		t.Fatalf("chat:\n%s", got)
	}
}

// Without a fallback, or when it can't start, the turn fails with what the agent said.
func TestNoFallBack(t *testing.T) {
	agent := &acptest.Agent{Turns: []acptest.Turn{{Fail: "429"}, {Fail: "429 again"}}, RefuseModel: []string{"refused"}}
	f := newFixture(t, agent)
	f.s.Fallback = func(context.Context, store.Chat, string, bool) (Switch, bool) { return Switch{}, false }
	f.sendOn(t, f.on("p", "", false), "Do it")
	f.idle(t)
	if got := f.body(t); !strings.Contains(got, "The request failed: 429") {
		t.Fatalf("chat:\n%s", got)
	}
	f.s.Fallback = func(context.Context, store.Chat, string, bool) (Switch, bool) {
		return Switch{Launch: f.on("p", "refused", true), Text: "Going on."}, true
	}
	f.sendOn(t, f.on("p", "", false), "Do it")
	f.idle(t)
	if got := f.body(t); !strings.Contains(got, "429 again Going on with the fallback failed too") {
		t.Fatalf("chat:\n%s", got)
	}
}

// An agent that goes on trying a provider that only fails is stopped, and goes on elsewhere.
func TestStalledFallsBack(t *testing.T) {
	agent := &acptest.Agent{Turns: []acptest.Turn{{Steps: []acptest.Step{{WaitCancel: true}}}, {Steps: []acptest.Step{says("Here.")}}}}
	f := newFixture(t, agent)
	f.s.Fallback = func(_ context.Context, _ store.Chat, failure string, _ bool) (Switch, bool) {
		return Switch{Launch: f.on("p", "small", true), Text: failure}, true
	}
	f.sendOn(t, f.on("p", "", false), "Do it")
	f.s.Stalled(f.sb.ID, time.Minute, "p isn't answering") // it heard from its model since
	if got := f.body(t); strings.Contains(got, "isn't answering") {
		t.Fatalf("stopped too soon:\n%s", got)
	}
	f.s.Stalled(f.sb.ID, 0, "p isn't answering")
	f.idle(t)
	if got := f.body(t); !strings.Contains(got, "p isn't answering") || !strings.Contains(got, "Here.") || strings.Contains(got, "Stopped.") {
		t.Fatalf("chat:\n%s", got)
	}
}

// A stop while the agent changes to the fallback's provider ends the turn there.
func TestStopWhileFallingBack(t *testing.T) {
	agent := &acptest.Agent{Turns: []acptest.Turn{{Fail: "503"}, {Steps: []acptest.Step{says("Here.")}}}}
	f := newFixture(t, agent)
	hold := make(chan struct{})
	f.s.Fallback = func(context.Context, store.Chat, string, bool) (Switch, bool) {
		f.g.mu.Lock()
		f.g.openHold = hold
		f.g.mu.Unlock()
		return Switch{Launch: f.on("q", "other", true), Text: "Going on with q."}, true
	}
	f.sendOn(t, f.on("p", "", false), "Do it")
	for end := time.Now().Add(5 * time.Second); f.s.get(f.chat.ID) != nil && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if err := f.s.Cancel(t.Context(), f.sb.EnvironmentID, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	close(hold)
	f.idle(t)
	if got := f.body(t); !strings.Contains(got, `"Stopped."`) || strings.Contains(got, "Here.") || strings.Contains(got, "failed") {
		t.Fatalf("chat:\n%s", got)
	}
}

// The session keeps the fallback's model, so the way back names the teammate's default, once.
func TestBackFromFallback(t *testing.T) {
	step := []acptest.Step{says("Here.")}
	agent := &acptest.Agent{Turns: []acptest.Turn{{Fail: "503"}, {Steps: step}, {Steps: step}, {Steps: step}}}
	f := newFixture(t, agent)
	f.s.Fallback = func(context.Context, store.Chat, string, bool) (Switch, bool) {
		return Switch{Launch: f.on("q", "other", true), Text: "Going on with q."}, true
	}
	own := f.on("p", "", false)
	own.DefaultModel = "big"
	for range 3 {
		f.sendOn(t, own, "Do it")
		f.idle(t)
	}
	if m := agent.SwitchedModels(); strings.Join(m, " ") != "other big" {
		t.Fatalf("models %v", m)
	}
}

// What the user wrote into the turn before its model failed goes to the fallback too.
func TestFallBackKeepsSteered(t *testing.T) {
	agent := &acptest.Agent{Steering: true, Turns: []acptest.Turn{{Steps: []acptest.Step{{WaitCancel: true}}}, {Steps: []acptest.Step{says("Here.")}}}}
	f := newFixture(t, agent)
	f.s.Fallback = func(_ context.Context, _ store.Chat, failure string, stalled bool) (Switch, bool) {
		return Switch{Launch: f.on("p", "small", true), Text: failure}, stalled
	}
	f.sendOn(t, f.on("p", "", false), "Refactor it")
	f.until(t, "the agent has the prompt", func(Log) bool { p, _, _ := agent.Snapshot(); return len(p) == 1 })
	if ok, err := f.s.SteerRunning(t.Context(), f.sb.EnvironmentID, f.chat.ID, Prompt{Text: "but leave the tests"}); err != nil || !ok {
		t.Fatalf("steered %v, %v", ok, err)
	}
	f.s.Stalled(f.sb.ID, 0, "p isn't answering")
	f.idle(t)
	prompts, _, _ := agent.Snapshot()
	if last := string(prompts[len(prompts)-1]); !strings.Contains(last, "Refactor it") || !strings.Contains(last, "leave the tests") {
		t.Fatalf("the fallback got %s", last)
	}
}

// A waiting message is planned again only when the fallback changed something, and a scheduled
// run's keeps the model it asked for. Studio's and other teammates' messages say so.
func TestQueuedRelaunch(t *testing.T) {
	hold := []acptest.Step{{WaitCancel: true}}
	agent := &acptest.Agent{Turns: []acptest.Turn{{Steps: hold}, {Steps: []acptest.Step{says("Run.")}}}}
	f := newFixture(t, agent)
	asked := make(chan string, 5)
	f.s.Relaunch = func(_ context.Context, _, _, model string) (Launch, error) {
		asked <- model
		return f.on("p", "", false), nil
	}
	f.sendOn(t, f.on("p", "", false), "Work")
	run := f.on("p", "mid", false)
	run.Asked = "mid"
	from := FromPeer{ID: "a", Event: "question", Teammate: "Atlas"}
	q, queued, err := f.s.Enqueue(t.Context(), f.sb.EnvironmentID, f.chat.ID, run, Prompt{Text: "Is it done?", Peer: &from}, nil)
	if err != nil || !queued || !q.Studio || q.Peer == nil || q.Peer.Teammate != "Atlas" {
		t.Fatalf("queued %+v, %v, %v", q, queued, err)
	}
	if err := f.s.Cancel(t.Context(), f.sb.EnvironmentID, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); !strings.Contains(f.body(t), "Run.") && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	f.idle(t)
	if got := <-asked; got != "mid" {
		t.Fatalf("planned again for %q", got)
	}
	if m := agent.SwitchedModels(); strings.Join(m, " ") != "mid" {
		t.Fatalf("models %v", m)
	}
}

// The agents of one computer start in line, for as long as the caller's context lets one wait.
func TestStartAlone(t *testing.T) {
	s := &Service{}
	done, err := s.startAlone(t.Context(), "sb")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.startAlone(t.Context(), "other")
	if err != nil {
		t.Fatal(err)
	}
	other()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.startAlone(ctx, "sb"); !errors.Is(err, context.Canceled) {
		t.Fatalf("in line with a context that ended: %v", err)
	}
	done()
	if done, err = s.startAlone(t.Context(), "sb"); err != nil {
		t.Fatal(err)
	}
	done()
}

// A chat's running agent of one harness never goes on with another's launch, though both use the
// same provider: neither for a new message nor for one that waited while the teammate changed.
func TestAnotherHarnessOnTheSameProvider(t *testing.T) {
	agent := &acptest.Agent{Turns: []acptest.Turn{{Steps: []acptest.Step{says("Here.")}}, {Steps: []acptest.Step{{WaitCancel: true}}}}}
	f := newFixture(t, agent)
	f.sendOn(t, f.on("p", "", false), "Do it")
	f.idle(t)
	other := f.on("p", "", false)
	other.Harness, _ = harness.Lookup("codex")
	if _, err := f.s.Send(t.Context(), f.sb.EnvironmentID, f.chat.ID, other, Prompt{Text: "Again"}); err == nil || !strings.Contains(err.Error(), "no longer runs OpenCode") {
		t.Fatalf("sent to the old agent: %v", err)
	}
	f.s.Relaunch = func(context.Context, string, string, string) (Launch, error) { return other, nil }
	f.sendOn(t, f.on("p", "", false), "Work")
	if _, queued, err := f.s.Enqueue(t.Context(), f.sb.EnvironmentID, f.chat.ID, f.on("p", "", false), Prompt{Text: "And more"}, nil); err != nil || !queued {
		t.Fatalf("queued %v, %v", queued, err)
	}
	if err := f.s.Cancel(t.Context(), f.sb.EnvironmentID, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	f.until(t, "the waiting message is refused", func(Log) bool {
		q := f.s.Queued(f.chat.ID)
		return len(q) == 1 && strings.Contains(q[0].Error, "no longer runs OpenCode")
	})
	if prompts, _, _ := agent.Snapshot(); len(prompts) != 2 {
		t.Fatalf("prompts %s", prompts)
	}
}

// Another provider of the same harness is another agent, and the running ones are listed by use.
func TestProvidersOfASandbox(t *testing.T) {
	f := newFixture(t, &acptest.Agent{})
	f.g.newAgent = func() *acptest.Agent {
		return &acptest.Agent{SessionID: "ses_n", Turns: []acptest.Turn{{Steps: []acptest.Step{says("Here.")}}}}
	}
	send := func(chatID string, l Launch) {
		t.Helper()
		if _, err := f.s.Send(t.Context(), f.sb.EnvironmentID, chatID, l, Prompt{Text: "Hi"}); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if c, err := f.s.Store.Chat(t.Context(), f.sb.EnvironmentID, chatID); err == nil && c.State == store.ChatIdle {
				return
			}
		}
		t.Fatal("the turn didn't end")
	}
	extra := f.on("q", "", false)
	extra.HarnessID = "x"
	second, err := f.s.CreateOn(t.Context(), f.sb, extra)
	if err != nil || second.HarnessID != "x" {
		t.Fatalf("second chat %+v, %v", second, err)
	}
	send(f.chat.ID, f.on("p", "", false))
	send(second.ID, extra)
	if got := f.s.Providers(f.sb.ID); strings.Join(got, " ") != "q p" {
		t.Fatalf("providers %v", got)
	}
	if got := f.s.Providers("other"); len(got) != 0 {
		t.Fatalf("another computer's %v", got)
	}
}
