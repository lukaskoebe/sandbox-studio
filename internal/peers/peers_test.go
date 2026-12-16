package peers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type fixture struct {
	s        *Service
	ada, bob store.Teammate
	api, web store.Sandbox // ada's computers
	bobs     store.Sandbox
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProvider(ctx, store.Provider{ID: "sub", EnvironmentID: env.ID, Name: "sub", Kind: "claude_subscription"}, nil); err != nil {
		t.Fatal(err)
	}
	f := &fixture{s: &Service{Store: st}}
	mate := func(name string) store.Teammate {
		tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: name, Harness: "claude", ProviderID: "sub", GitName: name, GitEmail: name + "@agents.invalid"})
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	box := func(name string, tm store.Teammate) store.Sandbox {
		sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: name, TeammateID: tm.ID})
		if err != nil {
			t.Fatal(err)
		}
		return sb
	}
	f.ada, f.bob = mate("ada"), mate("bob")
	f.api, f.web, f.bobs = box("api", f.ada), box("web", f.ada), box("bobs", f.bob)
	return f
}

func (f *fixture) chat(t *testing.T, sb store.Sandbox, title string) store.Chat {
	t.Helper()
	c, err := f.s.Store.CreateChat(t.Context(), store.Chat{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, TeammateID: sb.TeammateID, Harness: "claude", Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// turn runs a turn in c, which ends unless answer is "".
func (f *fixture) turn(t *testing.T, c store.Chat, prompt, answer string, tools ...string) {
	t.Helper()
	ctx, st := t.Context(), f.s.Store
	turn, err := st.StartChatTurn(ctx, c.ID, store.OriginChat, "")
	if err != nil {
		t.Fatal(err)
	}
	add := func(kind string, body map[string]any) {
		raw, _ := json.Marshal(body)
		if _, err := st.AddChatItem(ctx, store.ChatItem{ChatID: c.ID, TurnID: turn.ID, Kind: kind, Body: raw}); err != nil {
			t.Fatal(err)
		}
	}
	add("user", map[string]any{"text": prompt})
	for _, title := range tools {
		add("tool", map[string]any{"title": title, "kind": "execute", "status": "completed"})
	}
	if answer == "" {
		return
	}
	add("agent", map[string]any{"text": answer})
	if _, err := st.EndChatTurn(ctx, c.ID, turn.ID, "end_turn", nil); err != nil {
		t.Fatal(err)
	}
}

// A chat sees its teammate's other chats with something going on, on every computer of the
// teammate's, and neither itself nor another teammate's.
func TestListShowsTheOtherChats(t *testing.T) {
	f := newFixture(t)
	ctx, st := t.Context(), f.s.Store
	self := f.chat(t, f.api, "This one")
	errand := f.chat(t, f.api, "Birthday")
	build := f.chat(t, f.web, "Build")
	f.chat(t, f.api, "Never used")
	theirs := f.chat(t, f.bobs, "Secret plans")
	f.turn(t, self, "hello", "hi")
	f.turn(t, errand, "Wish Sam a happy birthday", "Sent it to Sam at 10:00.")
	f.turn(t, build, "Build it", "")
	f.turn(t, theirs, "Plan", "Planned")
	now := time.Now()
	for _, c := range []store.Chat{build, theirs, self} {
		if err := st.CreateJob(ctx, store.Job{ID: "j" + c.ID, EnvironmentID: c.EnvironmentID, SandboxID: c.SandboxID, Name: "job-" + c.Title[:4], Command: []string{"make"}, ChatID: c.ID, StartedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []store.Chat{errand, theirs} {
		if _, _, err := st.AddReminder(ctx, store.Reminder{ID: "r" + c.ID, EnvironmentID: c.EnvironmentID, SandboxID: c.SandboxID, ChatID: c.ID, Note: "ask Sam", CreatedAt: now, DueAt: now.Add(time.Hour)}, "", 20); err != nil {
			t.Fatal(err)
		}
	}

	res, err := f.s.list(agentproto.WithCallerChat(ctx, self.ID), f.api, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := res.(Chats)
	if len(out.Chats) != 2 {
		t.Fatalf("chats %+v", out.Chats)
	}
	// The working one first.
	b, e := out.Chats[0], out.Chats[1]
	if b.ID != build.ID || b.Computer != "web" || !strings.HasPrefix(b.State, "working since ") || b.Asked != "Build it" || len(b.Jobs) != 1 || !strings.Contains(b.Jobs[0], "job-Buil") {
		t.Errorf("build %+v", b)
	}
	if e.ID != errand.ID || e.State != "idle" || e.Answered != "Sent it to Sam at 10:00." || len(e.Reminders) != 1 || !strings.HasSuffix(e.Reminders[0], ": ask Sam") {
		t.Errorf("errand %+v", e)
	}

	// From a terminal it lists all of them; a computer of nobody has none.
	if res, err = f.s.list(ctx, f.api, nil); err != nil || len(res.(Chats).Chats) != 3 {
		t.Errorf("from a terminal %+v, %v", res, err)
	}
	if _, err := f.s.list(ctx, store.Sandbox{ID: "x", EnvironmentID: f.api.EnvironmentID}, nil); err == nil {
		t.Error("a computer without a teammate listed chats")
	}
}

func TestReadAnotherChat(t *testing.T) {
	f := newFixture(t)
	self, other, theirs := f.chat(t, f.api, "This one"), f.chat(t, f.web, "Build"), f.chat(t, f.bobs, "Secret plans")
	f.turn(t, theirs, "Plan", "Planned")
	var tools []string
	for i := range maxReadTools + 2 {
		tools = append(tools, fmt.Sprintf("run %d", i))
	}
	f.turn(t, other, "one", "1")
	f.turn(t, other, "two", strings.Repeat("é", maxReadText)+" the end", tools...)
	ctx := agentproto.WithCallerChat(context.Background(), self.ID)
	read := func(id string, turns int) (Turns, error) {
		raw, _ := json.Marshal(map[string]any{"chat": id, "turns": turns})
		res, err := f.s.read(ctx, f.api, raw)
		if err != nil {
			return Turns{}, err
		}
		return res.(Turns), nil
	}
	out, err := read(other.ID, 0)
	if err != nil || len(out.Turns) != 2 || out.Turns[0].Asked != "one" || out.Turns[1].Asked != "two" {
		t.Fatalf("read %+v, %v", out, err)
	}
	last := out.Turns[1]
	if last.MoreTools != 2 || len(last.Tools) != maxReadTools || last.Tools[maxReadTools-1] != "run 13" {
		t.Errorf("tools %v, %d more", last.Tools, last.MoreTools)
	}
	if !strings.HasSuffix(last.Answered, " the end") || !strings.HasPrefix(last.Answered, "…é") || len(last.Answered) > maxReadText+4 {
		t.Errorf("answered %d bytes: %.20s", len(last.Answered), last.Answered)
	}
	if out, err := read(other.ID, 1); err != nil || len(out.Turns) != 1 || out.Turns[0].Asked != "two" {
		t.Errorf("one turn %+v, %v", out, err)
	}
	for _, id := range []string{theirs.ID, self.ID, "nope", ""} {
		if out, err := read(id, 1); err == nil {
			t.Errorf("read %q: %+v", id, out)
		}
	}
}
