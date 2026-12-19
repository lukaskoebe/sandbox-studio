package approvals

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// work is a teammate with two computers and a browser, in an environment that asks.
type work struct {
	t            *testing.T
	st           *store.Store
	env          string
	ada          string
	api, web     store.Sandbox
	browser      store.Sandbox
	agents       map[string]bool // computers with an agent in a terminal
	agentErr     error
	drives       bool
	presence     *Presence
	asksTerminal int
}

func newWork(t *testing.T, level string) *work {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "Work")
	if err != nil {
		t.Fatal(err)
	}
	prov, err := st.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: "Claude", Kind: "claude_subscription"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ada, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude", ProviderID: prov.ID, OnItsOwn: level})
	if err != nil {
		t.Fatal(err)
	}
	w := &work{t: t, st: st, env: env.ID, ada: ada.ID, agents: map[string]bool{}}
	for _, c := range []struct {
		to   *store.Sandbox
		name string
	}{{&w.api, "api"}, {&w.web, "web"}} {
		if *c.to, err = st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: c.name, CPUs: 1, MemoryMiB: 512, TeammateID: ada.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if w.browser, err = st.CreateBrowserSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "browser-ada", CPUs: 1, MemoryMiB: 512, TeammateID: ada.ID}); err != nil {
		t.Fatal(err)
	}
	w.presence = &Presence{
		Agent: func(_ context.Context, id string) (bool, error) {
			w.asksTerminal++
			return w.agents[id], w.agentErr
		},
		Drives: func(env, teammate string) bool { return w.drives && env == w.env && teammate == w.ada },
	}
	return w
}

// chat opens a chat on sb that runs a turn, alone or the user's.
func (w *work) chat(sb store.Sandbox, alone bool) (store.Chat, store.ChatTurn) {
	w.t.Helper()
	c, err := w.st.CreateChat(w.t.Context(), store.Chat{EnvironmentID: w.env, SandboxID: sb.ID, TeammateID: w.ada, Harness: "claude"})
	if err != nil {
		w.t.Fatal(err)
	}
	return c, w.turn(c, alone)
}

func (w *work) turn(c store.Chat, alone bool) store.ChatTurn {
	w.t.Helper()
	ctx := w.t.Context()
	if _, err := w.st.SetChatState(ctx, w.env, c.ID, store.ChatRunning, store.ChatIdle); err != nil {
		w.t.Fatal(err)
	}
	start := w.st.StartChatTurnOn
	if alone {
		start = w.st.StartChatTurnAlone
	}
	t, err := start(ctx, c.ID, store.OriginChat, "", "")
	if err != nil {
		w.t.Fatal(err)
	}
	return t
}

func (w *work) end(c store.Chat, t store.ChatTurn) {
	w.t.Helper()
	if _, err := w.st.EndChatTurn(w.t.Context(), c.ID, t.ID, "end_turn", nil); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.st.SetChatState(w.t.Context(), w.env, c.ID, store.ChatIdle, store.ChatRunning); err != nil {
		w.t.Fatal(err)
	}
}

func (w *work) want(what string, sb store.Sandbox, chat string, want Answer) {
	w.t.Helper()
	if got := Asks(w.t.Context(), w.st, w.presence, From{Environment: w.env, Sandbox: sb.ID, Chat: chat}); got != want {
		w.t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func TestAsksTheEnvironment(t *testing.T) {
	ctx := t.Context()
	w := newWork(t, store.OwnOff)
	w.want("an environment that asks", w.api, "", Ask)
	if err := w.st.SetUnknown(ctx, w.env, store.UnknownDeny); err != nil {
		t.Fatal(err)
	}
	w.want("one that asks nobody", w.api, "", Deny)
	if got := Asks(ctx, w.st, nil, From{Environment: w.env}); got != Deny {
		t.Errorf("without a computer: %v", got)
	}
	if got := Asks(ctx, w.st, nil, From{Environment: "gone"}); got != Ask {
		t.Errorf("an environment that can't be read: %v", got)
	}
	if got := Asks(ctx, nil, nil, From{Environment: w.env}); got != Ask {
		t.Errorf("without a reader: %v", got)
	}
	if msg := Deny.Refusal("A connection to example.com:443"); !strings.HasPrefix(msg, "A connection to example.com:443 isn't allowed ahead") || !strings.Contains(msg, "asks nobody") {
		t.Errorf("Deny.Refusal: %q", msg)
	}
	if msg := Alone.Refusal("A connection to example.com:443"); !strings.Contains(msg, "recorded for the user") || !strings.Contains(msg, "Go on with what is allowed, or end your turn") {
		t.Errorf("Alone.Refusal: %q", msg)
	}
	if Ask.Hold(5) != 5 || Deny.Hold(5) != 0 || Alone.Hold(5) != 0 {
		t.Error("only Ask holds")
	}
}

// Only at Acts does a run nobody started change anything: the other levels are as before.
func TestAsksByLevel(t *testing.T) {
	for level, want := range map[string]Answer{store.OwnOff: Ask, store.OwnSuggests: Ask, store.OwnActs: Alone} {
		w := newWork(t, level)
		c, _ := w.chat(w.api, true)
		w.want("a scheduled run at "+level, w.api, "", want)
		w.want("a scheduled run at "+level+", by its chat", w.api, c.ID, want)
	}
}

// Two chats on one computer, the user's and a scheduled run: a request that names its chat is
// judged by that chat, and one that can't be told apart asks.
func TestAsksTwoChats(t *testing.T) {
	w := newWork(t, store.OwnActs)
	run, _ := w.chat(w.api, true)
	w.want("the run by itself", w.api, "", Alone)
	mine, turn := w.chat(w.api, false)
	w.want("a connection of either", w.api, "", Ask)
	w.want("the run's call", w.api, run.ID, Alone)
	w.want("the user's chat's call", w.api, mine.ID, Ask)
	w.want("the other computer", w.web, "", Ask)
	w.want("a chat that isn't here", w.api, "nobody", Ask)
	w.end(mine, turn)
	w.want("once the user's turn ended", w.api, "", Alone)
	w.want("a call of the ended turn's chat", w.api, mine.ID, Alone)
}

// A message of the user's into a running turn makes it one with the user there.
func TestAsksAJoinedTurn(t *testing.T) {
	w := newWork(t, store.OwnActs)
	run, turn := w.chat(w.api, true)
	w.want("the run", w.api, run.ID, Alone)
	if err := w.st.JoinChatTurn(t.Context(), run.ID, turn.ID); err != nil {
		t.Fatal(err)
	}
	w.want("after the user's message", w.api, run.ID, Ask)
	w.want("after the user's message, unnamed", w.api, "", Ask)
	w.end(run, turn)
	w.turn(run, true)
	w.want("the next run", w.api, "", Alone)
}

// Someone started the agents in terminals, and a chat handed to one.
func TestAsksATerminal(t *testing.T) {
	ctx := t.Context()
	w := newWork(t, store.OwnActs)
	run, _ := w.chat(w.api, true)
	w.agents[w.api.ID] = true
	w.want("an agent in a terminal", w.api, "", Ask)
	asked := w.asksTerminal
	w.want("the run's own call", w.api, run.ID, Alone)
	if w.asksTerminal != asked {
		t.Error("a call that names its chat looked at the terminals")
	}
	w.agents[w.api.ID] = false
	w.want("once it is gone", w.api, "", Alone)
	w.agentErr = errors.New("no answer")
	w.want("a computer that can't say", w.api, "", Ask)
	w.agentErr = nil
	w.presence.Agent = nil
	w.want("nothing that could say", w.api, "", Ask)
	w.presence.Agent = func(context.Context, string) (bool, error) { return false, nil }

	c, err := w.st.CreateChat(ctx, store.Chat{EnvironmentID: w.env, SandboxID: w.api.ID, TeammateID: w.ada, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.SetChatState(ctx, w.env, c.ID, store.ChatTerminal, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	w.want("a chat in the terminal", w.api, "", Ask)
	w.want("the chat in the terminal's call", w.api, c.ID, Ask)
	w.want("the run's call beside it", w.api, run.ID, Alone)
}

// Whatever can't be told asks: nothing runs, or an agent that starts and has no turn yet.
func TestAsksWhatCantBeTold(t *testing.T) {
	ctx := t.Context()
	w := newWork(t, store.OwnActs)
	w.want("nothing runs", w.api, "", Ask)
	c, turn := w.chat(w.api, true)
	w.end(c, turn)
	w.want("after the run", w.api, "", Ask)
	if _, err := w.st.SetChatState(ctx, w.env, c.ID, store.ChatRunning, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	w.want("an agent that still starts", w.api, "", Ask)
	w.want("an agent that still starts, by its chat", w.api, c.ID, Ask)
	if got := Asks(ctx, w.st, w.presence, From{Environment: "other", Sandbox: w.api.ID}); got != Ask {
		t.Errorf("a computer of another environment: %v", got)
	}
}

// A browser's pages belong to whoever works on any of its teammate's computers, or to the user
// who has it in hand.
func TestAsksABrowser(t *testing.T) {
	w := newWork(t, store.OwnActs)
	w.want("a browser nobody works with", w.browser, "", Ask)
	w.chat(w.api, true)
	w.want("a run's browser", w.browser, "", Alone)
	w.drives = true
	w.want("the user drives it", w.browser, "", Ask)
	w.drives = false
	w.agents[w.web.ID] = true
	w.want("an agent in another computer's terminal", w.browser, "", Ask)
	w.agents[w.web.ID] = false
	w.chat(w.web, false)
	w.want("the user's chat on another computer", w.browser, "", Ask)
	w.want("the run's computer", w.api, "", Alone)
}
