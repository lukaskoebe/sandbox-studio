package peers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// message is one the fake messenger wrote into a chat.
type message struct {
	chat, text string
	from       chat.FromPeer
}

// fakeMessenger starts a turn with each message, which stays open.
type fakeMessenger struct {
	f    *fixture
	t    *testing.T
	mu   sync.Mutex
	list []message
	turn map[string]store.ChatTurn // chat → its open turn
	fail error
	// queue keeps what Tell's caller waits for, as a busy chat does.
	queue bool
	waits []func()
}

func (m *fakeMessenger) Ask(ctx context.Context, env, sandboxID, chatID, title, text string, from chat.FromPeer) (string, error) {
	if chatID == "" {
		sb, err := m.f.s.Store.Sandbox(ctx, env, sandboxID)
		if err != nil {
			return "", err
		}
		c, err := m.f.s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env, SandboxID: sandboxID, TeammateID: sb.TeammateID, Harness: "claude", Title: title})
		if err != nil {
			return "", err
		}
		chatID = c.ID
	}
	return chatID, m.Tell(ctx, env, chatID, text, from, func() {})
}

func (m *fakeMessenger) Tell(ctx context.Context, _, chatID, text string, from chat.FromPeer, sent func()) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	if m.queue && from.Event != "question" {
		m.waits = append(m.waits, sent)
		return nil
	}
	turn, err := m.f.s.Store.StartChatTurn(ctx, chatID, store.OriginChat, "")
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(chat.UserBody{Text: text, Peer: &from})
	if _, err := m.f.s.Store.AddChatItem(ctx, store.ChatItem{ChatID: chatID, TurnID: turn.ID, Kind: "user", Body: raw}); err != nil {
		return err
	}
	m.turn[chatID] = turn
	m.list = append(m.list, message{chatID, text, from})
	sent()
	return nil
}

// answer ends a chat's open turn with what its agent says, "" for nothing.
func (m *fakeMessenger) answer(chatID, text string) { m.ends(chatID, text, "end_turn") }

func (m *fakeMessenger) ends(chatID, text, reason string) {
	m.t.Helper()
	ctx := m.t.Context()
	m.mu.Lock()
	turn := m.turn[chatID]
	m.mu.Unlock()
	for _, part := range []string{"Let me look.", text} {
		if text == "" {
			break
		}
		raw, _ := json.Marshal(map[string]any{"text": part})
		if _, err := m.f.s.Store.AddChatItem(ctx, store.ChatItem{ChatID: chatID, TurnID: turn.ID, Kind: "agent", Body: raw}); err != nil {
			m.t.Fatal(err)
		}
	}
	if _, err := m.f.s.Store.EndChatTurn(ctx, chatID, turn.ID, reason, nil); err != nil {
		m.t.Fatal(err)
	}
	c, err := m.f.s.Store.Chat(ctx, m.f.ada.EnvironmentID, chatID)
	if err != nil {
		m.t.Fatal(err)
	}
	m.f.s.TurnEnded(c)
}

func (m *fakeMessenger) wait(n int) message {
	m.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		m.mu.Lock()
		if len(m.list) >= n {
			defer m.mu.Unlock()
			return m.list[n-1]
		}
		m.mu.Unlock()
	}
	m.t.Fatalf("no message %d", n)
	return message{}
}

func newAsking(t *testing.T) (*fixture, *fakeMessenger) {
	f := newFixture(t)
	m := &fakeMessenger{f: f, t: t, turn: map[string]store.ChatTurn{}}
	f.s.SetMessenger(m)
	t.Cleanup(f.s.Wait)
	return f, m
}

func (f *fixture) ask(t *testing.T, sb store.Sandbox, chatID, to, question string) (askOut, string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"teammate": to, "question": question})
	out, err := f.s.ask(agentproto.WithCallerChat(t.Context(), chatID), sb, raw)
	if err != nil {
		if !integrations.IsToolError(err) {
			t.Fatal(err)
		}
		return askOut{}, err.Error()
	}
	return out.(askOut), ""
}

func (f *fixture) decide(t *testing.T, id, action, note string) {
	t.Helper()
	a, err := f.s.Store.Approval(t.Context(), f.ada.EnvironmentID, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.decide(t.Context(), a, integrations.Decision{Action: action, Note: note}); err != nil {
		t.Fatal(err)
	}
}

// The user allows a pair once; the question goes into a chat of the other's, its last words come
// back, and a follow-up goes to the same chat without a card. Taken back, the next one asks again.
func TestAsk(t *testing.T) {
	f, m := newAsking(t)
	c := f.chat(t, f.api, "Release")
	out, msg := f.ask(t, f.api, c.ID, "Bob", "Is the staging database migrated?")
	if msg != "" || out.Status != "awaiting approval" || out.Approval == "" {
		t.Fatalf("asked %+v, %q", out, msg)
	}
	if _, msg := f.ask(t, f.api, c.ID, "bob", "Again?"); !strings.Contains(msg, "hasn't answered yet") {
		t.Fatalf("asked twice: %q", msg)
	}
	a, _ := f.s.Store.Approval(t.Context(), f.ada.EnvironmentID, out.Approval)
	if p, err := ReadAsk(a); err != nil || p.From != "ada" || p.To != "bob" || p.Question != "Is the staging database migrated?" || p.Chat != "Release" || p.Each {
		t.Fatalf("card %+v, %v", p, err)
	}
	f.decide(t, out.Approval, integrations.Allow, "")
	q := m.wait(1)
	asked, err := f.s.Store.Chat(t.Context(), f.ada.EnvironmentID, q.chat)
	if err != nil || asked.TeammateID != f.bob.ID || asked.SandboxID != f.bobs.ID || asked.Title != "Questions from ada" ||
		q.text != "Is the staging database migrated?" || q.from.Event != "question" || q.from.Teammate != "ada" {
		t.Fatalf("the question went to %+v as %+v, %v", asked, q, err)
	}
	m.answer(q.chat, "Yes, since noon.")
	if got := m.wait(2); got.chat != c.ID || got.text != "Yes, since noon." || got.from.Event != "answer" || got.from.Teammate != "bob" || got.from.ChatID != q.chat {
		t.Fatalf("the answer %+v", got)
	}
	m.answer(c.ID, "Good.") // ada's turn with the answer: nobody's question

	if out, msg := f.ask(t, f.api, c.ID, "bob", "And production?"); msg != "" || out.Status != "sent" {
		t.Fatalf("a follow-up: %+v, %q", out, msg)
	}
	if q2 := m.wait(3); q2.chat != q.chat {
		t.Fatalf("the follow-up went to %s, not %s", q2.chat, q.chat)
	}
	m.answer(q.chat, "")
	if got := m.wait(4); got.from.Event != "none" || !strings.Contains(got.text, "ended without an answer") {
		t.Fatalf("no answer: %+v", got)
	}

	src := f.s.GrantSources()[0]
	grants, err := src.Grants(t.Context(), f.ada.EnvironmentID)
	if err != nil || len(grants) != 1 || grants[0].TeammateID != f.ada.ID || grants[0].What != "asking bob" {
		t.Fatalf("kept %+v, %v", grants, err)
	}
	if err := src.RevokeGrant(t.Context(), f.ada.EnvironmentID, grants[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := src.RevokeGrant(t.Context(), f.ada.EnvironmentID, grants[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked twice: %v", err)
	}
	if out, _ := f.ask(t, f.api, c.ID, "bob", "One more?"); out.Status != "awaiting approval" {
		t.Fatalf("after it was taken back: %+v", out)
	}
}

// The user's no reaches the chat, with the note, and stands for a day.
func TestAskDenied(t *testing.T) {
	f, m := newAsking(t)
	c := f.chat(t, f.api, "Release")
	out, _ := f.ask(t, f.api, c.ID, "bob", "May I?")
	f.decide(t, out.Approval, integrations.Deny, "Bob is busy.")
	if got := m.wait(1); got.chat != c.ID || got.from.Event != "none" || !strings.Contains(got.text, "Bob is busy.") {
		t.Fatalf("told %+v", got)
	}
	if _, msg := f.ask(t, f.api, c.ID, "bob", "Please?"); !strings.Contains(msg, "said no") {
		t.Fatalf("asked again: %q", msg)
	}
	f.s.Wait()
	now := time.Now().Add(25 * time.Hour)
	f.s.Now = func() time.Time { return now }
	if out, msg := f.ask(t, f.api, c.ID, "bob", "Now?"); out.Status != "awaiting approval" {
		t.Fatalf("a day later: %+v, %q", out, msg)
	}
}

// A teammate with a freer network level is asked only with the user's answer to each question,
// also once the pair is allowed; asking a stricter one needs it once.
func TestAskFreer(t *testing.T) {
	f, m := newAsking(t)
	levels := map[string]string{f.ada.ID: store.LevelLocked, f.bob.ID: store.LevelOpen}
	f.s.Level = func(_ context.Context, _, id string) (string, error) { return levels[id], nil }
	c := f.chat(t, f.api, "Release")
	if err := f.s.Store.AllowAskPair(t.Context(), f.ada.EnvironmentID, f.ada.ID, f.bob.ID); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		out, msg := f.ask(t, f.api, c.ID, "bob", "Fetch this for me?")
		if out.Status != "awaiting approval" {
			t.Fatalf("question %d: %+v, %q", i, out, msg)
		}
		a, _ := f.s.Store.Approval(t.Context(), f.ada.EnvironmentID, out.Approval)
		if p, _ := ReadAsk(a); !p.Each || p.FromLevel != store.LevelLocked || p.ToLevel != store.LevelOpen {
			t.Fatalf("card %+v", p)
		}
		f.decide(t, out.Approval, integrations.Allow, "")
		q := m.wait(2*i + 1)
		m.answer(q.chat, "Done.")
		m.wait(2*i + 2)
		m.answer(c.ID, "Thanks.")
	}
	bobs := f.chat(t, f.bobs, "Own work")
	out, _ := f.ask(t, f.bobs, bobs.ID, "ada", "Hello?")
	a, _ := f.s.Store.Approval(t.Context(), f.ada.EnvironmentID, out.Approval)
	if p, err := ReadAsk(a); err != nil || p.Each {
		t.Fatalf("asking a stricter teammate: %+v, %v", p, err)
	}
}

// Questions don't go in circles, and a message that can't be written is tried again.
func TestAskLimits(t *testing.T) {
	f, m := newAsking(t)
	ctx, st, env := t.Context(), f.s.Store, f.ada.EnvironmentID
	for _, p := range [][2]string{{f.ada.ID, f.bob.ID}, {f.bob.ID, f.ada.ID}} {
		if err := st.AllowAskPair(ctx, env, p[0], p[1]); err != nil {
			t.Fatal(err)
		}
	}
	c := f.chat(t, f.api, "Release")
	for _, q := range [][3]string{{"ada", "hi", "that's you"}, {"eve", "hi", "there are bob"}, {"bob", "", "what do you want"}, {"bob", strings.Repeat("x", maxQuestion+1), "characters long"}} {
		if _, msg := f.ask(t, f.api, c.ID, q[0], q[1]); !strings.Contains(msg, q[2]) {
			t.Errorf("asking %s %.10q: %q", q[0], q[1], msg)
		}
	}
	if _, msg := f.ask(t, f.api, "", "bob", "hi"); !strings.Contains(msg, "came from none") {
		t.Errorf("from a terminal: %q", msg)
	}

	m.mu.Lock()
	m.fail = errors.New("the computer is full")
	m.mu.Unlock()
	if out, msg := f.ask(t, f.api, c.ID, "bob", "First?"); out.Status != "sent" {
		t.Fatalf("%+v %q", out, msg)
	}
	f.s.Wait()
	m.mu.Lock()
	m.fail = nil
	m.mu.Unlock()
	if err := f.s.sweep(ctx); err != nil { // too soon
		t.Fatal(err)
	}
	f.s.Wait()
	m.mu.Lock()
	n := len(m.list)
	m.mu.Unlock()
	if n != 0 {
		t.Fatal("tried again at once")
	}
	now := time.Now().Add(2 * retryEvery)
	f.s.Now = func() time.Time { return now }
	if err := f.s.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	q := m.wait(1)
	if _, msg := f.ask(t, f.bobs, q.chat, "ada", "What do you mean?"); !strings.Contains(msg, "came from ada") {
		t.Fatalf("asking back: %q", msg)
	}
	for range maxOpen - 1 {
		if out, msg := f.ask(t, f.api, c.ID, "bob", "More?"); out.Status != "sent" {
			t.Fatalf("%+v %q", out, msg)
		}
	}
	if _, msg := f.ask(t, f.api, c.ID, "bob", "And more?"); !strings.Contains(msg, "open already") {
		t.Fatalf("past the limit: %q", msg)
	}
	raw := json.RawMessage(`{}`)
	list, err := f.s.ask(agentproto.WithCallerChat(ctx, c.ID), f.api, raw)
	if out, ok := list.(askOut); err != nil || !ok || len(out.Teammates) != 1 || out.Teammates[0].Allowed != "yes" || len(out.Open) != maxOpen {
		t.Fatalf("the list %+v, %v", list, err)
	}
	f.s.Wait()
}

// A turn that was stopped halfway is no answer, and a chat that answered is free to ask back.
func TestAskCutShort(t *testing.T) {
	f, m := newAsking(t)
	for _, p := range [][2]string{{f.ada.ID, f.bob.ID}, {f.bob.ID, f.ada.ID}} {
		if err := f.s.Store.AllowAskPair(t.Context(), f.ada.EnvironmentID, p[0], p[1]); err != nil {
			t.Fatal(err)
		}
	}
	c := f.chat(t, f.api, "Release")
	f.ask(t, f.api, c.ID, "bob", "Is it deployed?")
	q := m.wait(1)
	m.ends(q.chat, "Let me look at the logs first.", "cancelled")
	if got := m.wait(2); got.from.Event != "none" || !strings.Contains(got.text, "before it was done (cancelled)") || !strings.Contains(got.text, "logs first") {
		t.Fatalf("told %+v", got)
	}
	m.answer(c.ID, "Fine.")
	f.s.Wait()
	if out, msg := f.ask(t, f.bobs, q.chat, "ada", "When is the release?"); out.Status != "sent" {
		t.Fatalf("asking back later: %+v, %q", out, msg)
	}
	m.wait(3)

	// A chat that can't go on, or is of another harness, takes no follow-up.
	if _, err := f.s.Store.SetChatState(t.Context(), f.ada.EnvironmentID, q.chat, store.ChatOrphaned, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	f.ask(t, f.api, c.ID, "bob", "And now?")
	if got := m.wait(4); got.chat == q.chat {
		t.Fatal("the follow-up went into a chat that can't go on")
	}
}

// A question that was written before its state was kept isn't written again.
func TestAskWrittenOnce(t *testing.T) {
	f, m := newAsking(t)
	ctx, env := t.Context(), f.ada.EnvironmentID
	if err := f.s.Store.AllowAskPair(ctx, env, f.ada.ID, f.bob.ID); err != nil {
		t.Fatal(err)
	}
	c := f.chat(t, f.api, "Release")
	f.ask(t, f.api, c.ID, "bob", "Is it deployed?")
	q := m.wait(1)
	f.s.Wait()
	a, err := f.s.Store.Ask(ctx, q.from.ID)
	if err != nil || a.State != store.AskSent {
		t.Fatalf("sent %+v, %v", a, err)
	}
	lost := a
	lost.State, lost.ToChat, lost.SentAt = store.AskQueued, "", time.Time{}
	if ok, err := f.s.Store.MoveAsk(ctx, a.State, lost); err != nil || !ok {
		t.Fatalf("moved %v, %v", ok, err)
	}
	if err := f.s.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	if a, err = f.s.Store.Ask(ctx, a.ID); err != nil || a.State != store.AskSent || a.ToChat != q.chat {
		t.Fatalf("after the sweep %+v, %v", a, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.list) != 1 {
		t.Fatalf("written %d times", len(m.list))
	}
}

// An answer that waits behind a turn goes once, and again after a restart that lost it.
func TestAnswerWaits(t *testing.T) {
	f, m := newAsking(t)
	ctx, env := t.Context(), f.ada.EnvironmentID
	if err := f.s.Store.AllowAskPair(ctx, env, f.ada.ID, f.bob.ID); err != nil {
		t.Fatal(err)
	}
	c := f.chat(t, f.api, "Release")
	f.ask(t, f.api, c.ID, "bob", "Is it deployed?")
	q := m.wait(1)
	f.s.Wait()
	m.queue = true
	m.answer(q.chat, "Yes.")
	again := func(want int) {
		t.Helper()
		f.s.Wait()
		if err := f.s.sweep(ctx); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		if len(m.waits) != want {
			t.Fatalf("written %d times, want %d", len(m.waits), want)
		}
	}
	again(1)
	f.s.told = nil // Studio started again
	again(2)
	m.waits[1]()
	again(2)
	if a, err := f.s.Store.Ask(ctx, q.from.ID); err != nil || !a.Told || a.State != store.AskAnswered {
		t.Fatalf("after it went: %+v, %v", a, err)
	}
}

// The user's no stands for a day from when they gave it, not from when the question was asked.
func TestDeniedLate(t *testing.T) {
	f, m := newAsking(t)
	c := f.chat(t, f.api, "Release")
	out, _ := f.ask(t, f.api, c.ID, "bob", "May I?")
	f.s.Wait()
	now := time.Now().Add(60 * time.Hour)
	f.s.Now = func() time.Time { return now }
	f.decide(t, out.Approval, integrations.Deny, "")
	m.wait(1)
	if _, msg := f.ask(t, f.api, c.ID, "bob", "Please?"); !strings.Contains(msg, "said no") {
		t.Fatalf("asked again: %q", msg)
	}
}
