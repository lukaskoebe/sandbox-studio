package chat

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	working = `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Working"}}`
	noted   = `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Noted"}}`
)

// until waits for the chat's log to satisfy ok.
func (f *fixture) until(t *testing.T, what string, ok func(Log) bool) Log {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		log, err := f.s.Get(context.Background(), f.sb.EnvironmentID, f.chat.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ok(log) {
			return log
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
	return Log{}
}

func userTexts(log Log) string {
	var out []string
	for _, it := range log.Items {
		if it.User != nil {
			out = append(out, it.User.Text)
		}
	}
	return strings.Join(out, "|")
}

func steeredTexts(a *acptest.Agent) string {
	var out []string
	for _, p := range a.Steered() {
		var blocks []struct{ Text string }
		_ = json.Unmarshal(p, &blocks)
		for _, b := range blocks {
			out = append(out, b.Text)
		}
	}
	return strings.Join(out, "|")
}

// steer sends text while the first turn runs, once the agent wrote into it.
func (f *fixture) steer(t *testing.T, text string) Delivery {
	t.Helper()
	f.until(t, "the agent wrote", func(l Log) bool { return strings.Contains(kinds(l.Items), "agent") })
	d, err := f.s.Steer(context.Background(), f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: text}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A message sent while a turn runs goes into that turn with _session/steering, and shows in
// it where the agent took it.
func TestSteeringGoesIntoTheRunningTurn(t *testing.T) {
	a := &acptest.Agent{Steering: true, Turns: []acptest.Turn{{Steps: []acptest.Step{
		{Update: json.RawMessage(working)}, {WaitSteer: true}, {Update: json.RawMessage(noted)},
	}}, {}}}
	f := newFixture(t, a)
	first := f.send(t, "work")
	if d := f.steer(t, "use tabs"); !d.Steered || d.Queued != nil {
		t.Fatalf("Steer = %+v; want steered", d)
	}
	_, log := f.wait(t, first.ID)
	if len(log.Turns) != 1 || kinds(log.Items) != "user,agent,user,agent" || userTexts(log) != "work|use tabs" {
		t.Fatalf("%d turns, items %s, users %q; want one turn with the steered message after Working", len(log.Turns), kinds(log.Items), userTexts(log))
	}
	if got := steeredTexts(a); got != "use tabs" {
		t.Fatalf("steered %q", got)
	}
	if n := strings.Count(strings.Join(a.Called(), ","), "session/prompt"); n != 1 {
		t.Fatalf("%d prompts; want the steered message to go as steering only", n)
	}

	// An idle chat starts a turn with it.
	if d, err := f.s.Steer(context.Background(), f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "next"}, nil); err != nil || d.Steered || d.Queued != nil {
		t.Fatalf("Steer on an idle chat = %+v, %v; want a new turn", d, err)
	}
	f.until(t, "the second turn", func(l Log) bool { return len(l.Turns) == 2 && strings.HasSuffix(userTexts(l), "|next") })
}

// OpenCode 1.x takes a session/prompt sent while a turn runs into that turn; the turn ends once
// both are answered.
func TestSteeringJoinsTheRunningTurn(t *testing.T) {
	a := &acptest.Agent{Joins: true, Turns: []acptest.Turn{{Steps: []acptest.Step{
		{Update: json.RawMessage(working)}, {WaitSteer: true}, {Pause: 50 * time.Millisecond}, {Update: json.RawMessage(noted)},
	}}}}
	f := newFixture(t, a)
	first := f.send(t, "work")
	if d := f.steer(t, "use tabs"); !d.Steered {
		t.Fatalf("Steer = %+v; want steered", d)
	}
	_, log := f.wait(t, first.ID)
	if len(log.Turns) != 1 || kinds(log.Items) != "user,agent,user,agent" || userTexts(log) != "work|use tabs" {
		t.Fatalf("%d turns, items %s, users %q; want one turn with the joined message", len(log.Turns), kinds(log.Items), userTexts(log))
	}
	if got := steeredTexts(a); got != "use tabs" {
		t.Fatalf("joined %q", got)
	}
	if log.Turns[0].StopReason != "end_turn" {
		t.Fatalf("stop reason %q", log.Turns[0].StopReason)
	}
}

// A message steered once the agent's turn ended, before Studio heard so, goes as the next turn.
func TestSteeringAfterTheAgentsTurnGoesNext(t *testing.T) {
	release := make(chan struct{})
	var prompts atomic.Int32
	a := &acptest.Agent{Steering: true, Turns: []acptest.Turn{{}, {}}, BeforePrompt: func() {
		if prompts.Add(1) == 1 {
			<-release
		}
	}}
	f := newFixture(t, a)
	first := f.send(t, "work")
	if err := a.WaitForCall(context.Background(), "session/prompt"); err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Steer(context.Background(), f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "and then"}, nil)
	if err != nil || d.Steered || d.Queued == nil {
		t.Fatalf("Steer = %+v, %v; want it queued", d, err)
	}
	close(release)
	f.wait(t, first.ID)
	f.until(t, "the queued message's turn", func(l Log) bool { return len(l.Turns) == 2 && userTexts(l) == "work|and then" })
	if got := steeredTexts(a); got != "" {
		t.Fatalf("steered %q; want it sent as a prompt", got)
	}
}

// When the agent starts a turn of its own for a steered message, as Codex does when its turn
// just ended, the chat's turn goes on until the agent is quiet.
func TestSteeringIntoATurnTheAgentStartedEndsWhenQuiet(t *testing.T) {
	defer func(d time.Duration) { quietAfter = d }(quietAfter)
	quietAfter = 300 * time.Millisecond
	release := make(chan struct{})
	a := &acptest.Agent{Steering: true, SteerStartsTurn: true, Turns: []acptest.Turn{
		{Steps: []acptest.Step{{Pause: 100 * time.Millisecond}, {Update: json.RawMessage(noted)}}}, {},
	}}
	a.BeforePrompt = func() { <-release }
	f := newFixture(t, a)
	first := f.send(t, "work")
	if err := a.WaitForCall(context.Background(), "session/prompt"); err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Steer(context.Background(), f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "and then"}, nil)
	if err != nil || !d.Steered {
		t.Fatalf("Steer = %+v, %v; want steered", d, err)
	}
	close(release)
	start := time.Now()
	_, log := f.wait(t, first.ID)
	if len(log.Turns) != 1 || !slices.Equal(strings.Split(kinds(log.Items), ","), []string{"user", "user", "agent"}) {
		t.Fatalf("%d turns, items %s; want one turn with the agent's answer to the steered message", len(log.Turns), kinds(log.Items))
	}
	if time.Since(start) < quietAfter {
		t.Fatal("the turn ended before the agent went quiet")
	}
}

// Studio's word about a scan goes into the running turn only, marked as Studio's, with a note
// that tells the agent so; an idle chat takes nothing, so no turn starts without the user.
func TestSteerRunningTakesAScanNoteIntoTheTurn(t *testing.T) {
	a := &acptest.Agent{Steering: true, Turns: []acptest.Turn{{Steps: []acptest.Step{
		{Update: json.RawMessage(working)}, {WaitSteer: true}, {Update: json.RawMessage(noted)},
	}}}}
	f := newFixture(t, a)
	first := f.send(t, "work")
	f.until(t, "the agent wrote", func(l Log) bool { return strings.Contains(kinds(l.Items), "agent") })
	scan := Prompt{Text: "Studio refused this as part of a scan of 198.18.0.0/24 port 8080.", Scan: &FromScan{ID: "s1", What: "198.18.0.0/24 port 8080"}}
	if ok, err := f.s.SteerRunning(context.Background(), f.sb.EnvironmentID, f.chat.ID, scan); !ok || err != nil {
		t.Fatalf("SteerRunning = %v, %v; want steered", ok, err)
	}
	_, log := f.wait(t, first.ID)
	var user *UserBody
	for _, it := range log.Items {
		if it.User != nil && it.User.Scan != nil {
			user = it.User
		}
	}
	if user == nil || user.Scan.What != "198.18.0.0/24 port 8080" || len(log.Turns) != 1 {
		t.Fatalf("items %s, turns %d", kinds(log.Items), len(log.Turns))
	}
	if got := steeredTexts(a); !strings.Contains(got, "This message is from Studio, not the user") || !strings.Contains(got, scan.Text) {
		t.Fatalf("steered %q", got)
	}
	if ok, err := f.s.SteerRunning(context.Background(), f.sb.EnvironmentID, f.chat.ID, scan); ok || err != nil {
		t.Fatalf("SteerRunning on an idle chat = %v, %v; want nothing sent", ok, err)
	}
	if n := strings.Count(strings.Join(a.Called(), ","), "session/prompt"); n != 1 {
		t.Fatalf("%d prompts; want none for the scan", n)
	}
}

// A waiting message goes into the running turn when asked to, once, with what says it is
// Studio's; one the agent doesn't take keeps its place.
func TestSteerQueuedSendsAWaitingPromptNow(t *testing.T) {
	a := &acptest.Agent{Steering: true, Turns: []acptest.Turn{{Steps: []acptest.Step{
		{Update: json.RawMessage(working)}, {WaitSteer: true}, {Update: json.RawMessage(noted)},
	}}, {}}}
	f := newFixture(t, a)
	ctx := context.Background()
	env := f.sb.EnvironmentID
	first := f.send(t, "work")
	f.until(t, "the agent wrote", func(l Log) bool { return strings.Contains(kinds(l.Items), "agent") })
	told := 0
	news, queued, err := f.s.Enqueue(ctx, env, f.chat.ID, f.launch(), Prompt{Text: "Job `build` exited.", Job: &FromJob{ID: "j1", Name: "build"}}, func() { told++ })
	if err != nil || !queued || news.Job != "build" {
		t.Fatalf("Enqueue = %+v, %v, %v", news, queued, err)
	}
	cmd, _, err := f.s.Enqueue(ctx, env, f.chat.ID, f.launch(), Prompt{Text: "/compact"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SteerQueued(ctx, env, f.chat.ID, cmd.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a command = %v; want a conflict", err)
	}
	if err := f.s.SteerQueued(ctx, env, f.chat.ID, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an unknown prompt = %v; want not found", err)
	}
	if err := f.s.SteerQueued(ctx, env, f.chat.ID, news.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SteerQueued(ctx, env, f.chat.ID, news.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the same one again = %v; want not found", err)
	}
	if told != 1 {
		t.Fatalf("told %d times that it went", told)
	}
	f.wait(t, first.ID)
	got := steeredTexts(a)
	if !strings.Contains(got, "the news of the job build") || strings.Count(got, "exited.") != 1 {
		t.Fatalf("steered %q", got)
	}
}

// An agent that takes nothing mid-turn leaves a waiting message where it was in the queue.
func TestSteerQueuedKeepsThePlaceInTheQueue(t *testing.T) {
	a := &acptest.Agent{Turns: []acptest.Turn{{Steps: []acptest.Step{{Update: json.RawMessage(working)}, {Pause: time.Second}}}, {}, {}}}
	f := newFixture(t, a)
	ctx := context.Background()
	env := f.sb.EnvironmentID
	launch := f.launch()
	launch.Harness = struct{ harness.Harness }{harness.OpenCode{}} // not a harness.PromptJoiner
	if _, err := f.s.Send(ctx, env, f.chat.ID, launch, Prompt{Text: "work"}); err != nil {
		t.Fatal(err)
	}
	f.until(t, "the agent wrote", func(l Log) bool { return strings.Contains(kinds(l.Items), "agent") })
	var ids []string
	for _, text := range []string{"one", "two"} {
		q, _, err := f.s.Enqueue(ctx, env, f.chat.ID, launch, Prompt{Text: text}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, q.ID)
	}
	if err := f.s.SteerQueued(ctx, env, f.chat.ID, ids[0]); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("SteerQueued = %v; want a conflict", err)
	}
	if q := f.s.Queued(f.chat.ID); len(q) != 2 || q[0].ID != ids[0] || q[1].ID != ids[1] {
		t.Fatalf("queue %+v; want one, two", q)
	}
	f.until(t, "both went", func(l Log) bool { return userTexts(l) == "work|one|two" })
}
