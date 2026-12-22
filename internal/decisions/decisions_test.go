package decisions

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type fixture struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	s     *Service
	now   time.Time
	env   string
	sb    store.Sandbox
	out   map[string]map[string]any // what became of an approval, by its ID; none while it runs
	notes chan string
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
	f := &fixture{t: t, ctx: ctx, st: st, env: env.ID, now: time.Now(), out: map[string]map[string]any{}, notes: make(chan string, 4)}
	if f.sb, err = st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev"}); err != nil {
		t.Fatal(err)
	}
	f.s = &Service{Store: st, Waiters: &approvals.Waiters{}, Now: func() time.Time { return f.now },
		Kinds: func(kind string) (integrations.ApprovalKind, bool) {
			return integrations.ApprovalKind{Kind: kind, Outcome: func(_ context.Context, a store.Approval) (map[string]any, bool, error) {
				out, ok := f.out[a.ID]
				return out, ok, nil
			}}, true
		},
		SendNote: func(_ context.Context, _, chatID, note, _, title string) error {
			f.notes <- chatID + ": " + title + ": " + note
			return nil
		}}
	return f
}

func (f *fixture) chat() string {
	f.t.Helper()
	c, err := f.st.CreateChat(f.ctx, store.Chat{EnvironmentID: f.env, SandboxID: f.sb.ID, Harness: "claude", Title: "Work", State: store.ChatIdle})
	if err != nil {
		f.t.Fatal(err)
	}
	return c.ID
}

// answer asks for kind in a chat, and answers it with d while waited or not.
func (f *fixture) answer(kind, chatID string, payload map[string]any, d integrations.Decision, waited bool) store.Approval {
	f.t.Helper()
	payload["chatId"] = chatID
	raw, err := json.Marshal(payload)
	if err != nil {
		f.t.Fatal(err)
	}
	a, _, err := f.st.RequestApproval(f.ctx, store.Approval{EnvironmentID: f.env, SandboxID: f.sb.ID, Kind: kind, Subject: store.NewID(), Payload: raw})
	if err != nil {
		f.t.Fatal(err)
	}
	status := map[string]string{integrations.Allow: store.StatusApproved, integrations.Deny: store.StatusDenied, integrations.Dismiss: store.StatusDismissed}[d.Action]
	if err := f.st.DecideApproval(f.ctx, f.env, a.ID, status, ""); err != nil {
		f.t.Fatal(err)
	}
	if waited {
		_, stop := f.s.Waiters.Watch(a.ID)
		defer stop()
	}
	f.s.Decided(f.ctx, a, d, f.s.Waited(a.ID))
	return a
}

// prompt is what chatID's next prompt starts with, which goes out.
func (f *fixture) prompt(chatID string) string {
	f.t.Helper()
	text, sent, err := f.s.PromptNote(f.ctx, f.env, f.sb.ID, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	sent()
	return text
}

var (
	allow = integrations.Decision{Action: integrations.Allow}
	deny  = integrations.Decision{Action: integrations.Deny}
)

func TestTheNextPromptSaysTheAnswer(t *testing.T) {
	f := newFixture(t)
	c, other := f.chat(), f.chat()
	pr := map[string]any{"owner": "acme", "repo": "app", "number": 3}
	posted := f.answer(gitreview.KindComment, c, pr, allow, false)
	f.out[posted.ID] = map[string]any{"status": "posted", "url": "https://git.example.com/acme/app/pull/3#c1"}
	call := f.answer(mcp.KindCall, c, map[string]any{"tool": "create_page", "title": "Wiki"}, deny, false)
	f.out[call.ID] = map[string]any{"status": "denied"}

	if got := f.prompt(other); got != "" {
		t.Errorf("another chat was told %q", got)
	}
	got := f.prompt(c)
	for _, want := range []string{"the comment on acme/app#3 (" + posted.ID + "): posted, https://git.example.com/acme/app/pull/3#c1", "the MCP call create_page on Wiki (" + call.ID + "): denied"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if got := f.prompt(c); got != "" {
		t.Errorf("told twice: %q", got)
	}
}

func TestACallThatRunsIsToldLater(t *testing.T) {
	f := newFixture(t)
	c := f.chat()
	a := f.answer(mcp.KindCall, c, map[string]any{"tool": "sync", "title": "Wiki"}, allow, false)
	if got := f.prompt(c); got != "" {
		t.Errorf("told %q while it runs", got)
	}
	f.out[a.ID] = map[string]any{"status": "failed", "error": "timed\nout"}
	if got := f.prompt(c); !strings.Contains(got, `failed, because "timed out"`) || !strings.Contains(got, "`studio wait "+a.ID+"`") {
		t.Errorf("told %q", got)
	}
}

func TestNotToldTwice(t *testing.T) {
	f := newFixture(t)
	c := f.chat()
	pr := map[string]any{"owner": "acme", "repo": "app", "number": 3}
	waited := f.answer(gitreview.KindResolve, c, pr, allow, true)
	f.out[waited.ID] = map[string]any{"status": "resolved"}
	read := f.answer(gitreview.KindResolve, c, pr, allow, false)
	f.out[read.ID] = map[string]any{"status": "resolved"}
	f.s.Told(f.ctx, read.ID)
	old := f.answer(gitreview.KindResolve, c, pr, allow, false)
	f.out[old.ID] = map[string]any{"status": "resolved"}
	f.now = f.now.Add(keepFor + time.Hour)
	if got := f.prompt(c); got != "" {
		t.Errorf("told %q", got)
	}
	if list, err := f.st.Untold(f.ctx, f.env, f.sb.ID); err != nil || len(list) != 0 {
		t.Errorf("left %+v, %v", list, err)
	}
}

func TestADenialWithANoteGoesAtOnce(t *testing.T) {
	f := newFixture(t)
	c := f.chat()
	d := deny
	d.Note = "Say it shorter."
	f.answer(gitreview.KindComment, c, map[string]any{"owner": "acme", "repo": "app", "number": 3}, d, false)
	select {
	case got := <-f.notes:
		if got != c+": the comment on acme/app#3: Say it shorter." {
			t.Errorf("sent %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no note was sent")
	}
	f.answer(mcp.KindCall, c, map[string]any{"tool": "sync"}, d, false) // the MCP service sends that one
	if got := f.prompt(c); got != "" {
		t.Errorf("told again: %q", got)
	}
}

func TestAnAnswerWhoseChatIsGoneGoesToAnother(t *testing.T) {
	f := newFixture(t)
	a := f.answer(gitreview.KindComment, "gone", map[string]any{"owner": "acme", "repo": "app", "number": 3}, allow, false)
	f.out[a.ID] = map[string]any{"status": "posted"}
	if got := f.prompt(f.chat()); !strings.Contains(got, "posted") {
		t.Errorf("told %q", got)
	}
}

// A command that waits asks every few seconds, which nothing of Studio's watches: it reads a
// denial's note before the note goes to the chat, and that is enough.
func TestANoteTheAgentReadIsNotSent(t *testing.T) {
	f := newFixture(t)
	f.s.NoteAfter = 200 * time.Millisecond
	c := f.chat()
	d := deny
	d.Note = "Say it shorter."
	a := f.answer(gitreview.KindComment, c, map[string]any{"owner": "acme", "repo": "app", "number": 3}, d, false)
	f.s.Told(f.ctx, a.ID)
	select {
	case got := <-f.notes:
		t.Errorf("sent %q", got)
	case <-time.After(500 * time.Millisecond):
	}
	if got := f.prompt(c); got != "" {
		t.Errorf("told again: %q", got)
	}
}

func TestANoteThatWasNotSentGoesWithTheNextPrompt(t *testing.T) {
	f := newFixture(t)
	f.s.NoteAfter = time.Hour // as when Studio stops before
	c := f.chat()
	d := deny
	d.Note = "Say it shorter."
	a := f.answer(gitreview.KindComment, c, map[string]any{"owner": "acme", "repo": "app", "number": 3}, d, false)
	f.out[a.ID] = map[string]any{"status": "denied", "note": d.Note}
	if got := f.prompt(c); !strings.Contains(got, d.Note) {
		t.Errorf("told %q", got)
	}
}

// The agent may read a push's result while its pull request still opens, before the answer is kept.
func TestAnAnswerReadBeforeItIsKept(t *testing.T) {
	f := newFixture(t)
	c := f.chat()
	raw, _ := json.Marshal(map[string]any{"owner": "acme", "repo": "app", "number": 3, "chatId": c})
	a, _, err := f.st.RequestApproval(f.ctx, store.Approval{EnvironmentID: f.env, SandboxID: f.sb.ID, Kind: gitreview.KindComment, Subject: "s", Payload: raw})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.DecideApproval(f.ctx, f.env, a.ID, store.StatusApproved, ""); err != nil {
		t.Fatal(err)
	}
	f.out[a.ID] = map[string]any{"status": "posted"}
	f.s.Told(f.ctx, a.ID)
	f.s.Decided(f.ctx, a, allow, false)
	if got := f.prompt(c); got != "" {
		t.Errorf("told again: %q", got)
	}
}
