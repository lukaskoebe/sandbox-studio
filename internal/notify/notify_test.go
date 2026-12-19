package notify

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestFill(t *testing.T) {
	tmpl := json.RawMessage(`{"to":"me","message":"{text}\nOpen: {link}","n":12345678901234567890,"tags":["{text}",true],"nested":{"url":"{link}"}}`)
	out, err := Fill(tmpl, `Iris (web-app) wants to push "x"`, "https://studio.example:7881/e/env1")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["message"] != "Iris (web-app) wants to push \"x\"\nOpen: https://studio.example:7881/e/env1" || got["to"] != "me" {
		t.Errorf("message: %s", out)
	}
	if got["nested"].(map[string]any)["url"] != "https://studio.example:7881/e/env1" || got["tags"].([]any)[0] != `Iris (web-app) wants to push "x"` {
		t.Errorf("nested: %s", out)
	}
	if !strings.Contains(string(out), "12345678901234567890") {
		t.Errorf("a big number changed: %s", out)
	}
}

func TestCheck(t *testing.T) {
	for _, c := range []struct {
		st Settings
		ok bool
	}{
		{Settings{}, true},
		{Settings{MCPID: "m", Tool: "send", Arguments: json.RawMessage(`{"message":"{text}"}`)}, true},
		{Settings{MCPID: "m", Tool: "send", Arguments: json.RawMessage(`{"message":"hello"}`)}, false},
		{Settings{MCPID: "m", Tool: "send", Arguments: json.RawMessage(`["{text}"]`)}, false},
		{Settings{What: "everything"}, false},
	} {
		if err := Check(c.st); (err == nil) != c.ok {
			t.Errorf("Check(%+v) = %v", c.st, err)
		}
	}
}

func TestTells(t *testing.T) {
	needs, props, fin := Settings{What: WhatNeeds}, Settings{What: WhatProposals}, Settings{What: WhatFinished}
	if !needs.Tells(KindRequest) || needs.Tells(KindProposal) || needs.Tells(KindFinished) {
		t.Error("needs")
	}
	if !props.Tells(KindProposal) || props.Tells(KindFinished) {
		t.Error("proposals")
	}
	if !fin.Tells(KindProposal) || !fin.Tells(KindFinished) || !fin.Tells(KindRequest) {
		t.Error("finished")
	}
}

func TestBatch(t *testing.T) {
	one := Item{Kind: KindRequest, Text: "Iris (web-app) wants to push 3 commits to main on github/acme/web.", Link: "/e/e1/git/reviews/a1"}
	if text, path := Batch([]Item{one}, "/e/e1"); text != one.Text || path != one.Link {
		t.Errorf("one: %q %q", text, path)
	}
	text, path := Batch([]Item{one, {Kind: KindRequest, Text: "b"}, {Kind: KindProposal, Text: "c"}, {Kind: KindRequest, Text: "d"}}, "/e/e1")
	if text != one.Text+" 3 more requests wait." || path != "/e/e1" {
		t.Errorf("four: %q %q", text, path)
	}
	if text, _ := Batch([]Item{one, {Kind: KindRequest}}, "/e/e1"); !strings.HasSuffix(text, " 1 more request waits.") {
		t.Errorf("two: %q", text)
	}
	if text, _ := Batch([]Item{one, {Kind: KindFinished}, {Kind: KindRequest}}, "/e/e1"); !strings.HasSuffix(text, " 2 more things to see.") {
		t.Errorf("mixed: %q", text)
	}
}

func TestFinishedLine(t *testing.T) {
	if got := FinishedLine("Iris (web-app)", "Fix  coupon\nrounding"); got != "Iris (web-app) finished: “Fix coupon rounding”." {
		t.Errorf("%q", got)
	}
	if got := FinishedLine("", ""); got != "A chat finished its turn." {
		t.Errorf("%q", got)
	}
}

func TestRoom(t *testing.T) {
	now := time.Now()
	q := &queue{sent: []time.Time{now.Add(-70 * time.Second), now.Add(-50 * time.Second), now.Add(-10 * time.Second)}}
	if wait := q.room(now, 3); wait != 0 || len(q.sent) != 2 {
		t.Fatalf("room with one gone: %v %d", wait, len(q.sent))
	}
	q.sent = append(q.sent, now)
	if wait := q.room(now, 3); wait != 10*time.Second {
		t.Fatalf("full: %v", wait)
	}
}

// fakeCalls records Studio's calls and answers as told.
type fakeCalls struct {
	mu    sync.Mutex
	calls []json.RawMessage
	fail  bool
}

func (f *fakeCalls) call(_ context.Context, env, mcpID, tool string, args json.RawMessage) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, args)
	if f.fail {
		return Result{Error: "the server is off"}, nil
	}
	return Result{OK: true, Answer: "sent"}, nil
}

func (f *fakeCalls) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		var v struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(c, &v)
		out = append(out, v.Message)
	}
	return out
}

func newService(t *testing.T) (*Service, *fakeCalls, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "Test")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeCalls{}
	s := &Service{Store: st, Bus: &events.Bus{}, Call: f.call, Origin: func() string { return "https://studio.example:7881" },
		Describe: func(_ context.Context, a store.Approval) (string, string, bool) {
			return "web-app wants to reach " + a.Subject + ".", "/e/" + a.EnvironmentID, a.Kind == "suggest.createRule"
		},
		Who:    func(context.Context, string, string) string { return "Iris (web-app)" },
		Gather: 50 * time.Millisecond, PerMinute: 2, RetryAfter: 100 * time.Millisecond}
	if err := s.SetSettings(ctx, env.ID, Settings{MCPID: "m1", Tool: "send", What: WhatNeeds,
		Arguments: json.RawMessage(`{"to":"me","message":"{text} Open: {link}"}`)}); err != nil {
		t.Fatal(err)
	}
	return s, f, env.ID
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestApprovalsAreToldBatchedAndLimited(t *testing.T) {
	s, f, env := newService(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	time.Sleep(20 * time.Millisecond) // subscribed
	raise := func(subject, kind string) {
		a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env, Kind: kind, Subject: subject, Payload: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: env, ID: a.ID})
	}
	// Three at once go as one message, with the first one's line.
	raise("a.example:443", "network")
	raise("b.example:443", "network")
	raise("c.example:443", "network")
	// A proposal isn't told with "What needs me".
	raise("rule", "suggest.createRule")
	// Neither are a next step an agent proposed, nor what was refused while it worked alone.
	raise("step", "chat.next")
	if _, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env, Kind: "network", Subject: "alone.example:443", Alone: true, Payload: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first message", func() bool { return len(f.messages()) == 1 })
	// Raised within a second, they come in any order.
	if got := f.messages()[0]; !regexp.MustCompile(`^web-app wants to reach [abc]\.example:443\. 2 more requests wait\. Open: https://studio\.example:7881/e/` + env + `$`).MatchString(got) {
		t.Errorf("batched: %q", got)
	}
	// The same approval announced again isn't told again.
	s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: env})
	// Asked again with the user there, it is told.
	raise("alone.example:443", "network")
	waitFor(t, "the second message", func() bool { return len(f.messages()) == 2 })
	if got := f.messages()[1]; !strings.HasPrefix(got, "web-app wants to reach alone.example:443.") || strings.Contains(got, "more") {
		t.Errorf("second: %q", got)
	}
	// Two a minute: the third waits for room, and goes with what came meanwhile.
	raise("e.example:443", "network")
	time.Sleep(300 * time.Millisecond)
	if n := len(f.messages()); n != 2 {
		t.Fatalf("past the limit: %d messages", n)
	}
	if st := s.Status(ctx, env); st.Held != 1 || !st.OK || st.LastAt == nil {
		t.Errorf("status while held: %+v", st)
	}
}

func TestAFailedMessageIsTriedOnceMore(t *testing.T) {
	s, f, env := newService(t)
	f.fail = true
	s.Add(env, Item{Kind: KindRequest, Text: "x", Link: "/e/" + env})
	waitFor(t, "the retry", func() bool { return len(f.messages()) == 2 })
	time.Sleep(300 * time.Millisecond)
	if n := len(f.messages()); n != 2 {
		t.Errorf("tried %d times", n)
	}
	st := s.Status(context.Background(), env)
	if st.OK || st.Error != "the server is off" {
		t.Errorf("status: %+v", st)
	}
	// The status is kept for the next start.
	s2 := &Service{Store: s.Store}
	if st := s2.Status(context.Background(), env); st.Error != "the server is off" || st.LastAt == nil {
		t.Errorf("kept status: %+v", st)
	}
}

func TestTestSend(t *testing.T) {
	s, f, env := newService(t)
	ctx := context.Background()
	st, _ := s.Settings(ctx, env)
	res, err := s.Test(ctx, env, st)
	if err != nil || !res.OK {
		t.Fatalf("test: %+v %v", res, err)
	}
	if got := f.messages()[0]; got != TestText+" Open: https://studio.example:7881/e/"+env {
		t.Errorf("test message: %q", got)
	}
	if st := s.Status(ctx, env); !st.OK || !st.Test {
		t.Errorf("status: %+v", st)
	}
	// It counts toward the limit: two a minute.
	if _, err := s.Test(ctx, env, st); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Test(ctx, env, st); !errors.Is(err, ErrTooMany) {
		t.Errorf("third test: %v", err)
	}
	f.fail = true
	s.mu.Lock()
	s.queues[env].sent = nil
	s.mu.Unlock()
	res, err = s.Test(ctx, env, st)
	if err != nil || res.OK || res.Error != "the server is off" {
		t.Errorf("failed test: %+v %v", res, err)
	}
	if _, err := s.Test(ctx, env, Settings{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("test while off: %v", err)
	}
}

func TestFinishedWorkIsToldWhenAsked(t *testing.T) {
	s, f, env := newService(t)
	c := store.Chat{ID: "c1", EnvironmentID: env, SandboxID: "sb1", Title: "Fix coupon rounding"}
	s.TurnEnded(c, store.ChatTurn{StopReason: acp.StopEndTurn}, true)
	time.Sleep(150 * time.Millisecond)
	if n := len(f.messages()); n != 0 {
		t.Fatalf("told with What needs me: %d", n)
	}
	st, _ := s.Settings(context.Background(), env)
	st.What = WhatFinished
	if err := s.SetSettings(context.Background(), env, st); err != nil {
		t.Fatal(err)
	}
	s.TurnEnded(store.Chat{ID: "c2", EnvironmentID: env, Heartbeat: true}, store.ChatTurn{StopReason: acp.StopEndTurn}, false)
	s.TurnEnded(c, store.ChatTurn{StopReason: "cancelled"}, false)
	s.TurnEnded(c, store.ChatTurn{StopReason: acp.StopEndTurn}, true)
	waitFor(t, "the message", func() bool { return len(f.messages()) == 1 })
	if got := f.messages()[0]; got != "Iris (web-app) finished: “Fix coupon rounding”. Open: https://studio.example:7881/e/"+env+"/chats/c1" {
		t.Errorf("finished: %q", got)
	}
}

// In the check-in thread the user's turns are told as a chat's; the check-ins' aren't.
func TestFinishedWorkInTheCheckInThread(t *testing.T) {
	s, f, env := newService(t)
	ctx := context.Background()
	st, _ := s.Settings(ctx, env)
	st.What = WhatFinished
	if err := s.SetSettings(ctx, env, st); err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env, Name: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env, SandboxID: sb.ID, Harness: "claude", Heartbeat: true, Title: "Check-ins", TitleSet: true})
	if err != nil {
		t.Fatal(err)
	}
	turn := func(body string) store.ChatTurn {
		tr, err := s.Store.StartChatTurn(ctx, thread.ID, store.OriginChat, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Store.AddChatItem(ctx, store.ChatItem{ChatID: thread.ID, TurnID: tr.ID, Kind: "user", Body: []byte(body)}); err != nil {
			t.Fatal(err)
		}
		tr.StopReason = acp.StopEndTurn
		return tr
	}
	s.TurnEnded(thread, turn(`{"text":"Heartbeat","run":{"taskId":"","checkIn":true,"runId":"b1","at":"2026-12-12T09:00:00Z"}}`), false)
	s.TurnEnded(thread, turn(`{"text":"Heartbeat","run":{"taskId":"","checkIn":true,"runId":"b2","at":"2026-12-12T13:00:00Z"}}`), false)
	time.Sleep(150 * time.Millisecond)
	if n := len(f.messages()); n != 0 {
		t.Fatalf("check-ins told: %d", n)
	}
	s.TurnEnded(thread, turn(`{"text":"What did you find?"}`), false)
	waitFor(t, "the message", func() bool { return len(f.messages()) == 1 })
	if got := f.messages(); len(got) != 1 || !strings.Contains(got[0], "finished: “Check-ins”") {
		t.Errorf("told: %q", got)
	}
}

// In a task's thread every turn is told: the user's as a chat's, and its runs', Run now's too,
// as in a run's chat of its own. A quiet run isn't, as main's OnTurnEnd asks
// heartbeat.Service.TurnEnded first.
func TestFinishedWorkInATaskThread(t *testing.T) {
	s, f, env := newService(t)
	ctx := context.Background()
	st, _ := s.Settings(ctx, env)
	st.What = WhatFinished
	if err := s.SetSettings(ctx, env, st); err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env, Name: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env, SandboxID: sb.ID, Harness: "claude", TaskID: "task1", Title: "Inbox sweep", TitleSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if !thread.RoutineThread() {
		t.Fatal("no thread")
	}
	turn := func(body string) store.ChatTurn {
		tr, err := s.Store.StartChatTurn(ctx, thread.ID, store.OriginChat, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Store.AddChatItem(ctx, store.ChatItem{ChatID: thread.ID, TurnID: tr.ID, Kind: "user", Body: []byte(body)}); err != nil {
			t.Fatal(err)
		}
		tr.StopReason = acp.StopEndTurn
		return tr
	}
	told := func() int { return strings.Count(strings.Join(f.messages(), "\n"), "finished: “Inbox sweep”") }
	s.TurnEnded(thread, turn(`{"text":"Scheduled run","run":{"taskId":"task1","runId":"r1","at":"2026-12-12T09:00:00Z"}}`), false)
	waitFor(t, "the run's message", func() bool { return told() == 1 })
	s.TurnEnded(thread, turn(`{"text":"What did you find?"}`), false)
	waitFor(t, "the user's turn's message", func() bool { return told() == 2 })
}
