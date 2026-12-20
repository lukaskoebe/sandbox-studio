package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// news is a watch's news as the fake messenger got it.
type news struct {
	env, chat, text string
	from            WatchFrom
}

// fakeMessenger stands in for the API's, which writes into chats.
type fakeMessenger struct {
	mu   sync.Mutex
	sent []news
	err  error
}

func (m *fakeMessenger) SendWatchNews(_ context.Context, env, chatID, text string, from WatchFrom) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, news{env, chatID, text, from})
	return nil
}

// SendDeniedNote keeps a denied call's note as news of the watch "denied".
func (m *fakeMessenger) SendDeniedNote(_ context.Context, env, chatID, note, approval, title string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, news{env, chatID, note, WatchFrom{ID: approval, Tool: title, Event: "denied"}})
	return nil
}

// SendDeclinedNote keeps a declined proposal's note as news of the event "declined".
func (m *fakeMessenger) SendDeclinedNote(_ context.Context, env, chatID, note, approval, title string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, news{env, chatID, note, WatchFrom{ID: approval, Tool: title, Event: "declined"}})
	return nil
}

func (m *fakeMessenger) all() []news {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]news(nil), m.sent...)
}

// watchFixture is a fixture whose server has Scripting on, a clock of the test's and a fake
// messenger; echo answers with the JSON of state.
type watchFixture struct {
	*fixture
	up    *fakeUpstream
	clock *fakeClock
	msgs  *fakeMessenger
	m     store.MCPServer

	mu    sync.Mutex
	state map[string]any
}

func newWatchFixture(t *testing.T) *watchFixture {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	w := &watchFixture{fixture: f, up: up, clock: newClock(f), msgs: &fakeMessenger{}, state: map[string]any{"state": "open", "at": 1}}
	f.svc.limitsOf = func(store.MCPServer) Limits { // the watches' own tests don't test the limits
		return Limits{Reads: 1 << 20, ReadBurst: 1 << 20, Writes: 1 << 20, WriteBurst: 1 << 20, Day: 1 << 30}
	}
	f.svc.watches.newsGrace, f.svc.watches.waitFor = 20*time.Millisecond, 5*time.Second
	f.svc.ConnectHold, f.svc.Hold = 50*time.Millisecond, 50*time.Millisecond
	f.svc.SetMessenger(w.msgs)
	w.m = f.setLimits(f.create(up), true, store.MCPLimits{})
	up.set(func(u *fakeUpstream) {
		u.echo = func(map[string]any) *sdk.CallToolResult {
			w.mu.Lock()
			defer w.mu.Unlock()
			b, _ := json.Marshal(w.state)
			return textResult(string(b))
		}
	})
	return w
}

func (w *watchFixture) set(k string, v any) {
	w.mu.Lock()
	w.state[k] = v
	w.mu.Unlock()
}

// start is `studio mcp watch` from the chat chat ("" for a terminal).
func (w *watchFixture) start(sb store.Sandbox, chat, params string) (WatchAnswer, error) {
	w.t.Helper()
	ctx := w.ctx
	if chat != "" {
		ctx = agentproto.WithCallerChat(ctx, chat)
	}
	out, err := w.svc.scriptWatch(ctx, sb, json.RawMessage(params))
	if err != nil {
		return WatchAnswer{}, err
	}
	return out.(WatchAnswer), nil
}

func (w *watchFixture) mustStart(chat, params string) store.MCPWatch {
	w.t.Helper()
	ans, err := w.start(w.sb, chat, params)
	if err != nil || ans.Status != "watching" || ans.Watch == nil {
		w.t.Fatalf("start %s: %+v, %v", params, ans, err)
	}
	return ans.Watch.MCPWatch
}

// run runs the job once and waits for its calls and the news they send.
func (w *watchFixture) run() {
	w.t.Helper()
	if err := w.svc.runWatches(w.ctx); err != nil {
		w.t.Fatal(err)
	}
	w.svc.watches.wg.Wait()
}

func (w *watchFixture) watch(id string) store.MCPWatch {
	w.t.Helper()
	got, err := w.st.MCPWatch(w.ctx, w.sb.EnvironmentID, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

// events are the watch's Activity records, oldest first.
func (w *watchFixture) events(id string) []string {
	w.t.Helper()
	var out []string
	for _, status := range []string{store.StatusApproved, store.StatusDismissed, store.StatusDenied, store.StatusPending} {
		list, err := w.st.ApprovalsByKind(w.ctx, KindWatched, status, 100)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, a := range list {
			if p, _ := ReadWatch(a); p != nil && p.WatchID == id {
				out = append(out, p.Event)
			}
		}
	}
	return out
}

func hasAll(list []string, want ...string) bool {
	for _, x := range want {
		found := false
		for _, y := range list {
			found = found || x == y
		}
		if !found {
			return false
		}
	}
	return true
}

// TestWatchConditions: a watch compares the whole answer by default, what --select picks with
// it, and fires on --until's truth instead; jq reads structuredContent, else text that is JSON,
// else the text as a string.
func TestWatchConditions(t *testing.T) {
	ctx := t.Context()
	structured := &sdk.CallToolResult{StructuredContent: map[string]any{"state": "open", "items": []any{map[string]any{"id": 7}}, "at": 12.5}}
	jsonText := textResult(`{"state":"done","n":3}`)
	plain := textResult("deploy 41 finished: deployed")
	judge := func(sel, until string, res *sdk.CallToolResult) verdict {
		t.Helper()
		c, err := compileCondition(sel, until)
		if err != nil {
			t.Fatal(err)
		}
		v, err := jqInput(res)
		if err != nil {
			t.Fatal(err)
		}
		d, err := c.judge(ctx, v)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := judge("", "", structured); d.key != `{"at":12.5,"items":[{"id":7}],"state":"open"}` || d.fired {
		t.Fatalf("the whole answer: %+v", d)
	}
	if d := judge(".items[0].id", "", structured); d.key != "7" || shown(d.value) != "7" {
		t.Fatalf("--select: %+v", d)
	}
	if d := judge(".state", "", jsonText); d.key != `"done"` || shown(d.value) != "done" {
		t.Fatalf("--select on text that is JSON: %+v", d)
	}
	if d := judge("", `.state == "done"`, jsonText); !d.fired {
		t.Fatalf("--until true: %+v", d)
	}
	if d := judge("", `.state == "done"`, structured); d.fired {
		t.Fatalf("--until false: %+v", d)
	}
	if d := judge(".n", ". > 2", jsonText); !d.fired || d.key != "3" {
		t.Fatalf("--until reads what --select picked: %+v", d)
	}
	if d := judge("", `test("deployed")`, plain); !d.fired {
		t.Fatalf("test() on a text answer: %+v", d)
	}
	if d := judge("", `.missing`, structured); d.fired {
		t.Fatalf("null doesn't fire: %+v", d)
	}
	if d := judge(".items[]", "", structured); d.key != `{"id":7}` {
		t.Fatalf("one output is itself: %+v", d)
	}
	if d := judge(".items[], .state", "", structured); d.key != `[{"id":7},"open"]` {
		t.Fatalf("several outputs are an array: %+v", d)
	}
	if d := judge("empty", "", structured); d.key != `[]` {
		t.Fatalf("no output is an empty array: %+v", d)
	}
	for _, c := range []struct{ sel, until, want string }{
		{".[", "", "--select doesn't parse"},
		{"", "nosuchfunc(1)", "--until doesn't compile"},
		{strings.Repeat(".a", maxJQExpr), "", "longer than Studio takes"},
	} {
		if _, err := compileCondition(c.sel, c.until); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q %q: %v", c.sel, c.until, err)
		}
	}
}

// TestWatchJQSandbox: jq runs in Studio's process, so it reads nothing but the answer: no
// environment, no modules, no inputs; and its time and its output are bounded.
func TestWatchJQSandbox(t *testing.T) {
	t.Setenv("STUDIO_WATCH_TEST_SECRET", "hunter2")
	run := func(expr string) ([]any, error) {
		t.Helper()
		code, err := compileJQ("until", expr)
		if err != nil {
			return nil, err
		}
		return runJQ(t.Context(), code, map[string]any{"a": 1})
	}
	for _, expr := range []string{`$ENV`, `env`, `$ENV.STUDIO_WATCH_TEST_SECRET`, `env.STUDIO_WATCH_TEST_SECRET`, `$ENV | length`, `[env[]] | length`} {
		out, err := run(expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		b, _ := json.Marshal(out)
		switch s := string(b); {
		case strings.Contains(s, "hunter2"), s != "[{}]" && s != "[null]" && s != "[0]":
			t.Fatalf("%s reads the environment: %s", expr, b)
		}
	}
	for _, expr := range []string{`input`, `inputs`, `[inputs]`, `first(inputs)`, `import "x" as x; .`, `include "x"; .`,
		`import "/etc/passwd" as $p; $p`, `include "../../etc/x"; .`} {
		if out, err := run(expr); err == nil {
			t.Fatalf("%s ran: %v", expr, out)
		}
	}
	// input_filename doesn't exist without inputs.
	if out, err := run(`input_filename`); err == nil && (len(out) != 1 || out[0] != nil) {
		t.Fatalf("input_filename: %v", out)
	}
	// Endless and large ones stop.
	start := time.Now()
	if _, err := run(`last(range(1e15))`); err == nil || !strings.Contains(err.Error(), "ran longer than") {
		t.Fatalf("an endless loop: %v", err)
	}
	if d := time.Since(start); d > jqTimeout+2*time.Second {
		t.Fatalf("the timeout took %s", d)
	}
	if _, err := run(`"x" * 100000`); !errors.Is(err, errJQOutput) {
		t.Fatalf("a large output: %v", err)
	}
	if _, err := run(`range(1000)`); !errors.Is(err, errJQOutput) {
		t.Fatalf("many outputs: %v", err)
	}
	if out, err := run(`halt`); err != nil || len(out) != 0 {
		t.Fatalf("halt: %v, %v", out, err)
	}
	if _, err := run(`"no" | halt_error`); err == nil {
		t.Fatal("halt_error is an error")
	}
}

// TestWatchJQChild: a condition runs in a process of its own, which sees none of Studio's
// environment, and which ends when it takes too much memory or time, while Studio's own heap
// stays as it was; the watch counts it as an error.
func TestWatchJQChild(t *testing.T) {
	t.Setenv("STUDIO_WATCH_TEST_SECRET", "hunter2")
	// A child's start is the busy host's to slow down, which TestWatchSlowChild covers: here
	// each one gets the time a loaded machine running every package's tests may need.
	old := jqSpawn
	jqSpawn = 30 * time.Second
	defer func() { jqSpawn = old }()
	ctx := t.Context()
	res := textResult(`{"state":"done","items":[1,2]}`)
	r, err := judgeAnswer(ctx, ".items", ".[1] == 2", res)
	if err != nil || !r.Fired || r.Key != hashKey("[1,2]") || r.Shown != "[\n  1,\n  2\n]" {
		t.Fatalf("a condition: %+v, %v", r, err)
	}
	if r, err := judgeAnswer(ctx, "", "", res); err != nil || r.Key != hashKey(`{"items":[1,2],"state":"done"}`) {
		t.Fatalf("no condition: %+v, %v", r, err)
	}
	if r, err := judgeAnswer(ctx, "[$ENV, env] | tostring", "", res); err != nil || strings.Contains(r.Shown, "hunter2") || r.Shown != "[{},{}]" {
		t.Fatalf("the environment: %+v, %v", r, err)
	}
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	for _, expr := range []string{
		`("x" * 2000000000) | length > 0`,       // one 2 GB string
		`[] | setpath([134217726]; 1) | length`, // a 1 GB array
		`[range(30000000)] | length`,            // many small ones
		`reduce range(40) as $i (3; . * .)`,     // a number of gigabytes
	} {
		start := time.Now()
		_, err := judgeAnswer(ctx, expr, "", res)
		if !errors.Is(err, errJQMemory) && (err == nil || !strings.Contains(err.Error(), "ran longer than")) {
			t.Fatalf("%s: %v", expr, err)
		}
		if took := time.Since(start); took > jqTimeout+time.Second {
			t.Fatalf("%s took %s", expr, took)
		}
		t.Logf("%s: %v in %s", expr, err, time.Since(start).Round(time.Millisecond))
	}
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	if grew := int64(after.HeapSys) - int64(before.HeapSys); grew > 64<<20 {
		t.Fatalf("Studio's heap grew by %d MB", grew>>20)
	}
	// In a watch, it is an error with a reason: the memory cap's, or on a slow machine the
	// second's, whichever the condition reaches first.
	w := newWatchFixture(t)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","arguments":{"text":"x"},"select":"(\"x\" * 2000000000) | length","everySeconds":60}`)
	w.run()
	if got := w.watch(started.ID); got.Errors != 1 || (got.LastError != errJQMemory.Error() && got.LastError != errJQTime.Error()) {
		t.Fatalf("after the call: %+v", got)
	}
}

// TestWatchRoundCounts: a round counts as an error before its call, so a Studio that dies in
// it finds the watch one error nearer its end, and not due at once; the third ends it.
func TestWatchRoundCounts(t *testing.T) {
	w := newWatchFixture(t)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","arguments":{"text":"x"},"everySeconds":60}`)
	w.run()
	got := w.watch(started.ID)
	if got.Errors != 0 || got.Calls != 1 {
		t.Fatalf("after a round: %+v", got)
	}
	// Studio dies in the middle of three rounds: what each left behind is the round recorded
	// ahead of its call.
	for i := 1; i <= watchErrorsToStop; i++ {
		run := runOf(got)
		run.Calls, run.Errors, run.LastError = got.Calls+1, got.Errors+1, errDiedInRound
		run.LastAt, run.NextAt = w.clock.now(), w.clock.now().Add(time.Minute)
		if err := w.st.RecordMCPWatchRun(w.ctx, got.ID, run); err != nil {
			t.Fatal(err)
		}
		got = w.watch(started.ID)
		w.run() // not due: the round moved its next call
		if again := w.watch(started.ID); again.Calls != got.Calls {
			t.Fatalf("round %d ran again at once: %+v", i, again)
		}
		w.clock.add(time.Minute)
		if i < watchErrorsToStop {
			got = w.watch(started.ID)
		}
	}
	w.run()
	if got := w.watch(started.ID); got.State != store.WatchFailed || !strings.Contains(got.Reason, errDiedInRound) {
		t.Fatalf("after three rounds Studio died in: %+v", got)
	}
}

// TestWatchFires: a watch calls its tool every --every, on the host, compares what --select
// picks with the first answer's, and fires on a change: its news goes into the chat that
// started it, with the note and the answer, and Activity records it.
func TestWatchFires(t *testing.T) {
	w := newWatchFixture(t)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","arguments":{"text":"x"},"select":".state","note":"the deploy","everySeconds":60}`)
	if started.ChatID != "chat-1" || started.State != store.WatchActive || started.EverySeconds != 60 {
		t.Fatalf("started %+v", started)
	}
	w.run() // the baseline
	if got := w.watch(started.ID); got.Calls != 1 || got.Baseline != hashKey(`"open"`) || got.State != store.WatchActive {
		t.Fatalf("after the first call: %+v", got)
	}
	w.run() // not due yet
	if n := len(w.up.callLog()); n != 1 {
		t.Fatalf("%d calls before the next is due", n)
	}
	// What --select doesn't pick changes: no news.
	w.set("at", 2)
	w.clock.add(time.Minute)
	w.run()
	if got := w.watch(started.ID); got.Calls != 2 || got.State != store.WatchActive {
		t.Fatalf("a change --select doesn't pick: %+v", got)
	}
	w.set("state", "done")
	w.clock.add(time.Minute)
	w.run()
	got := w.watch(started.ID)
	if got.State != store.WatchFired || got.Result != "done" || got.Delivered != store.WatchToChat || got.Calls != 3 {
		t.Fatalf("fired: %+v", got)
	}
	sent := w.msgs.all()
	if len(sent) != 1 || sent[0].chat != "chat-1" || sent[0].from.ID != started.ID || sent[0].from.Event != WatchFiredEv ||
		!strings.Contains(sent[0].text, "the deploy") || !strings.Contains(sent[0].text, "\ndone\n") || !strings.Contains(sent[0].text, "fired") {
		t.Fatalf("news %+v", sent)
	}
	if ev := w.events(started.ID); !hasAll(ev, WatchStarted, WatchFiredEv) || len(ev) != 2 {
		t.Fatalf("Activity %v", ev)
	}
	// Its calls are in the server's log, decided by the watch.
	calls, _ := w.st.MCPCalls(w.ctx, w.m.ID, 10)
	if len(calls) != 3 || calls[0].DecidedBy != "watch" {
		t.Fatalf("calls %+v", calls)
	}
	w.clock.add(time.Minute)
	w.run()
	if n := len(w.up.callLog()); n != 3 {
		t.Fatalf("a fired watch called again: %d", n)
	}
}

// TestWatchWait: with --wait the command that waits takes the news, and the chat gets none;
// --until fires on the first answer that makes it true.
func TestWatchWait(t *testing.T) {
	w := newWatchFixture(t)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","until":".state == \"done\"","everySeconds":30}`)
	type status struct {
		v   ScriptWatch
		err error
	}
	done := make(chan status, 1)
	go func() {
		out, err := w.svc.scriptWatchStatus(w.ctx, w.sb, json.RawMessage(`{"watch":"`+started.ID+`","wait":true}`))
		v, _ := out.(ScriptWatch)
		done <- status{v, err}
	}()
	// Wait for the command to wait.
	for !w.svc.watches.waiting(started.ID, 0) {
		time.Sleep(5 * time.Millisecond)
	}
	w.run()
	if got := w.watch(started.ID); got.State != store.WatchActive || got.Baseline != "" {
		t.Fatalf("--until false keeps no baseline: %+v", got)
	}
	w.set("state", "done")
	w.clock.add(30 * time.Second)
	w.run()
	st := <-done
	if st.err != nil || st.v.State != store.WatchFired || st.v.Delivered != store.WatchToWait || !strings.Contains(st.v.Result, `"state": "done"`) ||
		st.v.Server != "fake" {
		t.Fatalf("the waiting command got %+v, %v", st.v, st.err)
	}
	if sent := w.msgs.all(); len(sent) != 0 {
		t.Fatalf("the chat got news the command took: %+v", sent)
	}
	if ev := w.events(started.ID); !hasAll(ev, WatchFiredEv) {
		t.Fatalf("Activity %v", ev)
	}
	// Asked again, it says the same.
	out, err := w.svc.scriptWatchStatus(w.ctx, w.sb, json.RawMessage(`{"watch":"`+started.ID+`","wait":true}`))
	if err != nil || out.(ScriptWatch).State != store.WatchFired {
		t.Fatalf("asked again: %+v, %v", out, err)
	}
}

// TestWatchHome: a watch no chat started shows its news on Home, as a card the user closes;
// one whose chat Studio can't write into too.
func TestWatchHome(t *testing.T) {
	w := newWatchFixture(t)
	started := w.mustStart("", `{"server":"fake","tool":"echo"}`)
	w.run()
	w.set("state", "done")
	w.clock.add(2 * time.Minute)
	w.run()
	if got := w.watch(started.ID); got.State != store.WatchFired || got.Delivered != store.WatchToHome {
		t.Fatalf("fired %+v", got)
	}
	card := w.pending(KindWatched)
	if p, _ := ReadWatch(card); p.Event != WatchFiredEv || p.Delivered != store.WatchToHome || !strings.Contains(p.Result, "done") {
		t.Fatalf("card %+v", p)
	}
	w.decide(KindWatched, card, Decision{Action: Dismiss})
	if a := mustApproval(w.fixture, card.ID); a.Status != store.StatusDismissed {
		t.Fatalf("Seen: %s", a.Status)
	}

	w.msgs.err = errors.New("the chat is gone")
	w.set("state", "open")
	second := w.mustStart("chat-2", `{"server":"fake","tool":"echo"}`)
	w.run()
	w.set("state", "done")
	w.clock.add(2 * time.Minute)
	w.run()
	if got := w.watch(second.ID); got.Delivered != store.WatchToHome {
		t.Fatalf("a chat Studio couldn't write into: %+v", got)
	}
	if p, _ := ReadWatch(w.pending(KindWatched)); !strings.Contains(p.Reason, "the chat is gone") {
		t.Fatalf("the card doesn't say why: %+v", p)
	}
}

// TestWatchExpires: a watch that doesn't fire in --for ends quietly: Activity records it,
// no chat hears of it, and a waiting command learns it expired.
func TestWatchExpires(t *testing.T) {
	w := newWatchFixture(t)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","everySeconds":30,"forSeconds":60}`)
	w.run()
	w.clock.add(30 * time.Second)
	w.run()
	w.clock.add(31 * time.Second)
	w.run()
	got := w.watch(started.ID)
	if got.State != store.WatchExpired || got.Calls != 2 || got.Reason == "" {
		t.Fatalf("expired %+v", got)
	}
	if len(w.msgs.all()) != 0 {
		t.Fatal("an expired watch told the chat")
	}
	if ev := w.events(started.ID); !hasAll(ev, WatchStarted, WatchExpEv) {
		t.Fatalf("Activity %v", ev)
	}
	out, err := w.svc.scriptWatchStatus(w.ctx, w.sb, json.RawMessage(`{"watch":"`+started.ID+`","wait":true}`))
	if err != nil || out.(ScriptWatch).State != store.WatchExpired {
		t.Fatalf("status %+v, %v", out, err)
	}
}

// TestWatchErrors: three tool errors in a row end a watch and tell its chat why; an answer
// between them starts the count again.
func TestWatchErrors(t *testing.T) {
	w := newWatchFixture(t)
	failing := true
	w.up.set(func(u *fakeUpstream) {
		u.echo = func(map[string]any) *sdk.CallToolResult {
			w.mu.Lock()
			defer w.mu.Unlock()
			if failing {
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "the tracker is down"}}}
			}
			return textResult(`{"state":"open"}`)
		}
	})
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","everySeconds":30}`)
	step := func() {
		w.run()
		w.clock.add(30 * time.Second)
	}
	step()
	step()
	if got := w.watch(started.ID); got.Errors != 2 || got.LastError != "the tracker is down" || got.State != store.WatchActive {
		t.Fatalf("two errors: %+v", got)
	}
	w.mu.Lock()
	failing = false
	w.mu.Unlock()
	step()
	if got := w.watch(started.ID); got.Errors != 0 || got.Baseline == "" {
		t.Fatalf("an answer: %+v", got)
	}
	w.mu.Lock()
	failing = true
	w.mu.Unlock()
	step()
	step()
	step()
	got := w.watch(started.ID)
	if got.State != store.WatchFailed || !strings.Contains(got.Reason, "3 errors in a row") || !strings.Contains(got.Reason, "the tracker is down") {
		t.Fatalf("failed %+v", got)
	}
	sent := w.msgs.all()
	if len(sent) != 1 || sent[0].from.Event != WatchFailEv || !strings.Contains(sent[0].text, "Watch stopped: echo on fake") {
		t.Fatalf("news %+v", sent)
	}
	if ev := w.events(started.ID); !hasAll(ev, WatchFailEv) {
		t.Fatalf("Activity %v", ev)
	}
}

// TestWatchRules: only read tools at Allow or Review, sane times, a jq that compiles, Scripting
// on, and at most 5 live watches per computer and 20 per environment.
func TestWatchRules(t *testing.T) {
	w := newWatchFixture(t)
	if _, err := w.start(w.sb, "", `{"server":"fake","tool":"create_issue"}`); err == nil || !strings.Contains(err.Error(), "Only read tools") {
		t.Fatalf("a write tool: %v", err)
	}
	if err := w.st.SetMCPToolPolicy(w.ctx, w.m.ID, "leak", store.MCPOff); err != nil {
		t.Fatal(err)
	}
	if _, err := w.start(w.sb, "", `{"server":"fake","tool":"leak"}`); err == nil {
		t.Fatal("an Off tool was watched")
	}
	for params, want := range map[string]string{
		`{"server":"fake","tool":"echo","everySeconds":10}`:                          "--every is at least",
		`{"server":"fake","tool":"echo","forSeconds":90000}`:                         "--for is at most",
		`{"server":"fake","tool":"echo","everySeconds":600,"forSeconds":300}`:        "--for is shorter than --every",
		`{"server":"fake","tool":"echo","until":".state =="}`:                        "--until doesn't parse",
		`{"server":"fake","tool":"echo","select":"input"}`:                           "--select doesn't compile",
		`{"server":"fake","tool":"echo","note":"` + strings.Repeat("n", 1001) + `"}`: "--note is longer",
	} {
		ans, err := w.start(w.sb, "", params)
		if err != nil || ans.Status != "invalid" || !strings.Contains(ans.Message, want) {
			t.Fatalf("%s: %+v, %v", params, ans, err)
		}
	}
	// 5 per computer.
	for i := range WatchesPerComputer {
		w.mustStart("", fmt.Sprintf(`{"server":"fake","tool":"echo","note":"%d"}`, i))
	}
	if _, err := w.start(w.sb, "", `{"server":"fake","tool":"echo"}`); err == nil || !strings.Contains(err.Error(), "this computer has 5 watches") {
		t.Fatalf("a sixth: %v", err)
	}
	// 20 per environment.
	for i := 1; i < WatchesPerEnvironment/WatchesPerComputer; i++ {
		sb, err := w.st.CreateSandbox(w.ctx, store.Sandbox{EnvironmentID: w.sb.EnvironmentID, Name: fmt.Sprintf("atlas-%d", i), CPUs: 1, MemoryMiB: 512,
			WorkspaceMiB: 1024, DockerMiB: 1024})
		if err != nil {
			t.Fatal(err)
		}
		for range WatchesPerComputer {
			if ans, err := w.start(sb, "", `{"server":"fake","tool":"echo"}`); err != nil || ans.Status != "watching" {
				t.Fatalf("%s: %+v, %v", sb.Name, ans, err)
			}
		}
	}
	other, err := w.st.CreateSandbox(w.ctx, store.Sandbox{EnvironmentID: w.sb.EnvironmentID, Name: "atlas-last", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.start(other, "", `{"server":"fake","tool":"echo"}`); err == nil || !strings.Contains(err.Error(), "this environment has 20 watches") {
		t.Fatalf("a 21st: %v", err)
	}
	// A watch that ended makes room.
	list, _ := w.st.MCPWatches(w.ctx, w.sb.EnvironmentID, store.WatchFilter{SandboxID: w.sb.ID}, 10)
	if _, err := w.svc.scriptWatchStop(w.ctx, w.sb, json.RawMessage(`{"watch":"`+list[0].ID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if ans, err := w.start(other, "", `{"server":"fake","tool":"echo"}`); err != nil || ans.Status != "watching" {
		t.Fatalf("after a stop: %+v, %v", ans, err)
	}
}

// TestWatchScripting: with Scripting off a watch asks the user once, as a command's call does,
// and starts nothing.
func TestWatchScripting(t *testing.T) {
	w := newWatchFixture(t)
	w.m = w.setLimits(w.m, false, store.MCPLimits{})
	ans, err := w.start(w.sb, "chat-1", `{"server":"fake","tool":"echo"}`)
	if err != nil || ans.Status != "awaiting approval" || ans.Watch != nil || ans.Approval == "" {
		t.Fatalf("Scripting off: %+v, %v", ans, err)
	}
	card := w.pending(KindScripting)
	if p, _ := ReadScripting(card); p == nil || p.Slug != "fake" {
		t.Fatalf("card %+v", p)
	}
	if list, _ := w.st.MCPWatches(w.ctx, w.sb.EnvironmentID, store.WatchFilter{}, 10); len(list) != 0 {
		t.Fatalf("a watch started without Scripting: %+v", list)
	}
	w.decide(KindScripting, card, Decision{Action: Allow})
	w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
}

// TestWatchReview: a read tool at Review asks the user once for the whole watch; once allowed
// its calls run without cards of their own. Deny ends it.
func TestWatchReview(t *testing.T) {
	w := newWatchFixture(t)
	if err := w.st.SetMCPToolPolicy(w.ctx, w.m.ID, "echo", store.MCPReview); err != nil {
		t.Fatal(err)
	}
	ans, err := w.start(w.sb, "chat-1", `{"server":"fake","tool":"echo","arguments":{"text":"PROJ-1"},"note":"the review"}`)
	if err != nil || ans.Status != "awaiting approval" || ans.Watch == nil || ans.Watch.State != store.WatchPending {
		t.Fatalf("at Review: %+v, %v", ans, err)
	}
	card := w.pending(KindWatch)
	p, _ := ReadWatch(card)
	if p.WatchID != ans.Watch.ID || p.Tool != "echo" || string(p.Arguments) != `{"text":"PROJ-1"}` || p.EverySeconds != 120 || p.ForSeconds != 3600 || p.Note != "the review" {
		t.Fatalf("card %+v", p)
	}
	w.run()
	if n := len(w.up.callLog()); n != 0 {
		t.Fatalf("a pending watch called %d times", n)
	}
	// Allowed late, it still runs its whole hour: its time starts with the Allow.
	w.clock.add(55 * time.Minute)
	w.decide(KindWatch, card, Decision{Action: Allow})
	if res, settled, err := w.svc.watchResult(w.ctx, mustApproval(w.fixture, card.ID)); err != nil || !settled || res["status"] != WatchAllowed {
		t.Fatalf("outcome %v %v %v", res, settled, err)
	}
	if got := w.watch(ans.Watch.ID); !got.EndsAt.Equal(w.clock.now().Add(time.Hour).Truncate(time.Second)) {
		t.Fatalf("allowed 55 min late, it ends at %s, an hour after %s", got.EndsAt, w.clock.now())
	}
	w.run()
	w.clock.add(2 * time.Minute)
	w.run()
	if got := w.watch(ans.Watch.ID); got.State != store.WatchActive || got.Calls != 2 {
		t.Fatalf("allowed: %+v", got)
	}
	if list, _ := w.st.ApprovalsByKind(w.ctx, KindCall, store.StatusPending, 10); len(list) != 0 {
		t.Fatalf("its calls raised %d cards", len(list))
	}
	if ev := w.events(ans.Watch.ID); !hasAll(ev, WatchStarted) {
		t.Fatalf("Activity %v", ev)
	}

	second, err := w.start(w.sb, "chat-1", `{"server":"fake","tool":"echo"}`)
	if err != nil || second.Status != "awaiting approval" {
		t.Fatalf("second %+v, %v", second, err)
	}
	w.decide(KindWatch, w.pending(KindWatch), Decision{Action: Deny, Note: "not that one"})
	if got := w.watch(second.Watch.ID); got.State != store.WatchStopped || got.Cause != store.CauseRefused || !strings.Contains(got.Reason, "not that one") {
		t.Fatalf("denied: %+v", got)
	}
	// Not now stands for an hour: no new card meanwhile.
	if _, err := w.start(w.sb, "chat-1", `{"server":"fake","tool":"echo"}`); err == nil || !strings.Contains(err.Error(), "not now") ||
		!strings.Contains(err.Error(), "not that one") {
		t.Fatalf("asked again at once: %v", err)
	}
	if list, _ := w.st.ApprovalsByKind(w.ctx, KindWatch, store.StatusPending, 10); len(list) != 0 {
		t.Fatalf("%d cards after Not now", len(list))
	}
	w.clock.add(notNowFor + time.Minute)
	// A pending one whose card waits too long ends, and its card closes.
	third, _ := w.start(w.sb, "chat-1", `{"server":"fake","tool":"echo","forSeconds":60,"everySeconds":30}`)
	thirdCard := w.pending(KindWatch)
	w.clock.add(61 * time.Second)
	w.run()
	if got := w.watch(third.Watch.ID); got.State != store.WatchPending {
		t.Fatalf("a pending watch ended before its card did: %+v", got)
	}
	w.clock.add(watchCardFor)
	w.run()
	if got := w.watch(third.Watch.ID); got.State != store.WatchExpired || got.Cause != store.CauseUnanswered {
		t.Fatalf("a pending watch past its card's time: %+v", got)
	}
	if a := mustApproval(w.fixture, thirdCard.ID); a.Status != store.StatusDismissed {
		t.Fatalf("its card: %s", a.Status)
	}
}

// TestWatchTreatAsRead: a tool the server doesn't mark read-only can be watched once the user
// treats it as a read; at Review it still asks once. Taking the word back ends the watch.
func TestWatchTreatAsRead(t *testing.T) {
	w := newWatchFixture(t)
	if _, err := w.start(w.sb, "", `{"server":"fake","tool":"create_issue"}`); err == nil || !strings.Contains(err.Error(), "Treat as read") {
		t.Fatalf("a write tool: %v", err)
	}
	if err := w.st.SetMCPToolTreatAsRead(w.ctx, w.m.ID, "create_issue", true); err != nil {
		t.Fatal(err)
	}
	ans, err := w.start(w.sb, "chat-1", `{"server":"fake","tool":"create_issue","arguments":{"text":"x"}}`)
	if err != nil || ans.Status != "awaiting approval" || ans.Watch == nil {
		t.Fatalf("treated as read, at Review: %+v, %v", ans, err)
	}
	w.decide(KindWatch, w.pending(KindWatch), Decision{Action: Allow})
	w.run()
	if got := w.watch(ans.Watch.ID); got.State != store.WatchActive || got.Calls != 1 {
		t.Fatalf("allowed: %+v", got)
	}
	if err := w.st.SetMCPToolTreatAsRead(w.ctx, w.m.ID, "create_issue", false); err != nil {
		t.Fatal(err)
	}
	w.svc.Changed(w.sb.EnvironmentID, w.m.ID)
	w.svc.watches.wg.Wait()
	if got := w.watch(ans.Watch.ID); got.State != store.WatchStopped || got.Cause != store.CauseNotRead {
		t.Fatalf("no longer treated as read: %+v", got)
	}
}

// TestWatchEnds: a watch ends when Scripting goes off, its computer loses the server, its tool
// goes off or to Review, the server is deleted, or the computer is.
func TestWatchEnds(t *testing.T) {
	w := newWatchFixture(t)
	first := w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
	w.m = w.setLimits(w.m, false, store.MCPLimits{})
	if got := w.watch(first.ID); got.State != store.WatchStopped || !strings.Contains(got.Reason, "CLI usage was turned off") {
		t.Fatalf("Scripting off: %+v", got)
	}
	if ev := w.events(first.ID); !hasAll(ev, WatchStopEv) {
		t.Fatalf("Activity %v", ev)
	}
	w.m = w.setLimits(w.m, true, store.MCPLimits{})

	second := w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
	if err := w.st.SetMCPAssignments(w.ctx, w.sb.EnvironmentID, w.m.ID, false, nil); err != nil {
		t.Fatal(err)
	}
	w.svc.Changed(w.sb.EnvironmentID, w.m.ID)
	w.svc.watches.wg.Wait()
	if got := w.watch(second.ID); got.State != store.WatchStopped || !strings.Contains(got.Reason, "taken from this computer") {
		t.Fatalf("unassigned: %+v", got)
	}
	if err := w.st.SetMCPAssignments(w.ctx, w.sb.EnvironmentID, w.m.ID, true, nil); err != nil {
		t.Fatal(err)
	}

	third := w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
	if err := w.st.SetMCPToolPolicy(w.ctx, w.m.ID, "echo", store.MCPOff); err != nil {
		t.Fatal(err)
	}
	w.svc.Changed(w.sb.EnvironmentID, w.m.ID)
	w.svc.watches.wg.Wait()
	if got := w.watch(third.ID); got.State != store.WatchStopped || !strings.Contains(got.Reason, "turned echo off") {
		t.Fatalf("tool off: %+v", got)
	}
	if err := w.st.SetMCPToolPolicy(w.ctx, w.m.ID, "echo", store.MCPAllow); err != nil {
		t.Fatal(err)
	}

	// The call at its next round finds the change too.
	fourth := w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
	if err := w.st.SetMCPToolPolicy(w.ctx, w.m.ID, "echo", store.MCPReview); err != nil {
		t.Fatal(err)
	}
	w.run()
	if got := w.watch(fourth.ID); got.State != store.WatchStopped || !strings.Contains(got.Reason, "at Review") || got.Calls != 0 {
		t.Fatalf("tool to Review: %+v", got)
	}
	if err := w.st.SetMCPToolPolicy(w.ctx, w.m.ID, "echo", store.MCPAllow); err != nil {
		t.Fatal(err)
	}

	// The server goes off: the reason says so, not that the computer lost it.
	offWatch := w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
	if err := w.st.SetMCPServerStatus(w.ctx, w.sb.EnvironmentID, w.m.ID, "off", ""); err != nil {
		t.Fatal(err)
	}
	w.svc.Changed(w.sb.EnvironmentID, w.m.ID)
	w.svc.watches.wg.Wait()
	if got := w.watch(offWatch.ID); got.State != store.WatchStopped || got.Cause != store.CauseServerOff || got.Reason != "the user turned fake off" {
		t.Fatalf("server off: %+v", got)
	}
	if err := w.st.SetMCPServerStatus(w.ctx, w.sb.EnvironmentID, w.m.ID, "ready", ""); err != nil {
		t.Fatal(err)
	}

	// The computer goes: its watches with it.
	other, err := w.st.CreateSandbox(w.ctx, store.Sandbox{EnvironmentID: w.sb.EnvironmentID, Name: "atlas", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	ans, err := w.start(other, "", `{"server":"fake","tool":"echo"}`)
	if err != nil || ans.Status != "watching" {
		t.Fatalf("on atlas: %+v, %v", ans, err)
	}
	if err := w.st.DeleteSandbox(w.ctx, other.EnvironmentID, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.MCPWatch(w.ctx, other.EnvironmentID, ans.Watch.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a deleted computer's watch: %v", err)
	}
	w.run()

	// The server goes.
	fifth := w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
	if err := w.svc.Delete(w.ctx, w.vault, w.m); err != nil {
		t.Fatal(err)
	}
	if ev := w.events(fifth.ID); !hasAll(ev, WatchStopEv) {
		t.Fatalf("a deleted server's watch: %v", ev)
	}
	if _, err := w.st.MCPWatch(w.ctx, w.sb.EnvironmentID, fifth.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("its row: %v", err)
	}
	w.run()
	if len(w.msgs.all()) != 0 {
		t.Fatalf("stops told the chat: %+v", w.msgs.all())
	}
}

// TestWatchResume: watches live in the database, so another Studio picks them up where they
// were, baseline and all.
func TestWatchResume(t *testing.T) {
	w := newWatchFixture(t)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","select":".state"}`)
	w.run()
	again := &Service{Store: w.st, Vault: w.vault, HTTPClient: w.up.srv.Client(), clock: w.clock.now, limitsOf: w.svc.limitsOf}
	t.Cleanup(again.Close)
	msgs := &fakeMessenger{}
	again.SetMessenger(msgs)
	w.set("state", "done")
	w.clock.add(2 * time.Minute)
	if err := again.runWatches(w.ctx); err != nil {
		t.Fatal(err)
	}
	again.watches.wg.Wait()
	if got := w.watch(started.ID); got.State != store.WatchFired || got.Calls != 2 {
		t.Fatalf("after a restart: %+v", got)
	}
	if sent := msgs.all(); len(sent) != 1 || sent[0].chat != "chat-1" {
		t.Fatalf("news after a restart: %+v", sent)
	}
}

// TestWatchCommands: `studio mcp watches` lists the computer's own, `watch stop` stops one of
// them and no other computer's, and the user's Stop works the same.
func TestWatchCommands(t *testing.T) {
	w := newWatchFixture(t)
	a := w.mustStart("chat-1", `{"server":"fake","tool":"echo","note":"first"}`)
	b := w.mustStart("chat-1", `{"server":"fake","tool":"echo","note":"second"}`)
	out, err := w.svc.scriptWatches(w.ctx, w.sb, nil)
	if err != nil || !strings.Contains(mustJSON(t, out), `"note":"first"`) || !strings.Contains(mustJSON(t, out), `"server":"fake"`) {
		t.Fatalf("watches %s, %v", mustJSON(t, out), err)
	}
	other, err := w.st.CreateSandbox(w.ctx, store.Sandbox{EnvironmentID: w.sb.EnvironmentID, Name: "atlas", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.scriptWatchStop(w.ctx, other, json.RawMessage(`{"watch":"`+a.ID+`"}`)); err == nil || !strings.Contains(err.Error(), "has no watch") {
		t.Fatalf("another computer's stop: %v", err)
	}
	if out, _ := w.svc.scriptWatches(w.ctx, other, nil); strings.Contains(mustJSON(t, out), a.ID) {
		t.Fatal("another computer lists the watch")
	}
	if _, err := w.svc.scriptWatchStop(w.ctx, w.sb, json.RawMessage(`{"watch":"`+a.ID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if got := w.watch(a.ID); got.State != store.WatchStopped || got.Reason != "the agent stopped it" {
		t.Fatalf("stopped %+v", got)
	}
	if _, err := w.svc.scriptWatchStop(w.ctx, w.sb, json.RawMessage(`{"watch":"`+a.ID+`"}`)); err == nil || !strings.Contains(err.Error(), "ended already") {
		t.Fatalf("stopped twice: %v", err)
	}
	got, err := w.svc.StopWatch(w.ctx, w.sb.EnvironmentID, b.ID)
	if err != nil || got.State != store.WatchStopped || got.Reason != "the user stopped it" {
		t.Fatalf("the user's stop: %+v, %v", got, err)
	}
	list, err := w.svc.Watches(w.ctx, w.sb.EnvironmentID, store.WatchFilter{MCPID: w.m.ID}, 10)
	if err != nil || len(list) != 2 || list[0].Computer != "blub" {
		t.Fatalf("the server's watches %+v, %v", list, err)
	}
	if len(w.msgs.all()) != 0 {
		t.Fatal("a stop told the chat")
	}
}

// TestWatchLimits: a watch's calls count toward the limits; a limited round is skipped, not an
// error.
func TestWatchLimits(t *testing.T) {
	w := newWatchFixture(t)
	w.svc.limitsOf = nil
	w.m = w.setLimits(w.m, true, store.MCPLimits{Reads: 1})
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","everySeconds":30}`)
	cs := w.connect("fake", "")
	if res := call(t, cs, "echo", map[string]any{"text": "harness"}); res.IsError {
		t.Fatalf("the harness's call: %q", text(res))
	}
	w.run()
	got := w.watch(started.ID)
	if got.Calls != 0 || got.Errors != 0 || got.State != store.WatchActive || !got.NextAt.After(w.clock.now()) {
		t.Fatalf("a limited round: %+v", got)
	}
	w.clock.add(time.Minute)
	w.run()
	if got := w.watch(started.ID); got.Calls != 1 {
		t.Fatalf("the next round: %+v", got)
	}
}

// TestWatchNewsOnce: a --wait command that asks again just after its watch fired, between two
// of its waits, takes the news; the chat doesn't get it too. It keeps the real grace: the round
// and the command both fit into it on a busy host.
func TestWatchNewsOnce(t *testing.T) {
	w := newWatchFixture(t)
	w.svc.watches.newsGrace = 3 * time.Second
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","until":".state == \"done\"","everySeconds":30}`)
	w.run()
	// The command's wait just ran out: it left and is about to ask again.
	w.svc.watches.join(started.ID)
	w.svc.watches.leave(started.ID)
	w.set("state", "done")
	w.clock.add(30 * time.Second)
	if err := w.svc.runWatches(w.ctx); err != nil {
		t.Fatal(err)
	}
	for w.watch(started.ID).State != store.WatchFired {
		time.Sleep(5 * time.Millisecond)
	}
	out, err := w.svc.scriptWatchStatus(w.ctx, w.sb, json.RawMessage(`{"watch":"`+started.ID+`","wait":true}`))
	if err != nil {
		t.Fatal(err)
	}
	w.svc.watches.wg.Wait()
	if v := out.(ScriptWatch); v.State != store.WatchFired || v.Delivered != store.WatchToWait {
		t.Fatalf("the command got %+v", v)
	}
	if sent := w.msgs.all(); len(sent) != 0 {
		t.Fatalf("the chat got the news too: %+v", sent)
	}
	if got := w.watch(started.ID); got.Delivered != store.WatchToWait {
		t.Fatalf("delivered %q", got.Delivered)
	}
	if ev := w.events(started.ID); !hasAll(ev, WatchFiredEv) {
		t.Fatalf("Activity %v", ev)
	}
}

// slowMessenger holds each message until the test lets it go.
type slowMessenger struct {
	fakeMessenger
	entered, release chan struct{}
}

func (m *slowMessenger) SendWatchNews(ctx context.Context, env, chatID, text string, from WatchFrom) error {
	m.entered <- struct{}{}
	<-m.release
	return m.fakeMessenger.SendWatchNews(ctx, env, chatID, text, from)
}

// TestWatchNewsAfterSend: the news counts as delivered once it went, not before: a --wait
// command that asks while Studio sends it leaves it to the chat, and news that went nowhere
// before Studio stopped goes after the next start, once.
func TestWatchNewsAfterSend(t *testing.T) {
	w := newWatchFixture(t)
	slow := &slowMessenger{entered: make(chan struct{}), release: make(chan struct{})}
	w.svc.SetMessenger(slow)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","until":".state == \"done\""}`)
	w.set("state", "done")
	if err := w.svc.runWatches(w.ctx); err != nil {
		t.Fatal(err)
	}
	<-slow.entered
	if got := w.watch(started.ID); got.State != store.WatchFired || got.Delivered != "" {
		t.Fatalf("while it sends: %+v", got)
	}
	out, err := w.svc.scriptWatchStatus(w.ctx, w.sb, json.RawMessage(`{"watch":"`+started.ID+`","wait":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if v := out.(ScriptWatch); v.Delivered != store.WatchToChat {
		t.Fatalf("a command while Studio sends: %+v", v)
	}
	close(slow.release)
	w.svc.watches.wg.Wait()
	if got := w.watch(started.ID); got.Delivered != store.WatchToChat || len(slow.all()) != 1 {
		t.Fatalf("after: %+v, %d messages", got, len(slow.all()))
	}

	// Studio stopped after the watch fired and before its news went.
	lost := w.mustStart("chat-2", `{"server":"fake","tool":"echo"}`)
	if _, err := w.st.EndMCPWatch(w.ctx, lost.ID, store.WatchEnd{State: store.WatchFired, Result: `{"state":"done"}`}, store.WatchRun{Calls: 2}, w.clock.now()); err != nil {
		t.Fatal(err)
	}
	again := &Service{Store: w.st, Vault: w.vault, HTTPClient: w.up.srv.Client(), clock: w.clock.now, limitsOf: w.svc.limitsOf}
	t.Cleanup(again.Close)
	again.watches.newsGrace = time.Millisecond
	msgs := &fakeMessenger{}
	again.SetMessenger(msgs)
	for range 2 {
		if err := again.runWatches(w.ctx); err != nil {
			t.Fatal(err)
		}
		again.watches.wg.Wait()
	}
	if sent := msgs.all(); len(sent) != 1 || sent[0].chat != "chat-2" || !strings.Contains(sent[0].text, "done") {
		t.Fatalf("news after a restart: %+v", sent)
	}
	if got := w.watch(lost.ID); got.Delivered != store.WatchToChat {
		t.Fatalf("delivered %q", got.Delivered)
	}
}

// TestWatchHomeNews: a computer's news on Home is one card that gathers, newest first, until
// the user has seen it.
func TestWatchHomeNews(t *testing.T) {
	w := newWatchFixture(t)
	var ids []string
	for i := range 3 {
		ids = append(ids, w.mustStart("", fmt.Sprintf(`{"server":"fake","tool":"echo","until":"true","note":"n%d"}`, i)).ID)
		w.run()
	}
	list, _ := w.st.ApprovalsByKind(w.ctx, KindWatched, store.StatusPending, 10)
	if len(list) != 1 {
		t.Fatalf("%d cards on Home", len(list))
	}
	p, _ := ReadWatch(list[0])
	if p.WatchID != ids[2] || len(p.Earlier) != 2 || p.Earlier[0].WatchID != ids[1] || p.Earlier[1].WatchID != ids[0] || p.Earlier[0].Earlier != nil {
		t.Fatalf("the card %+v", p)
	}
	w.decide(KindWatched, list[0], Decision{Action: Dismiss})
	next := w.mustStart("", `{"server":"fake","tool":"echo","until":"true"}`)
	w.run()
	if p, _ := ReadWatch(w.pending(KindWatched)); p.WatchID != next.ID || len(p.Earlier) != 0 {
		t.Fatalf("after Seen: %+v", p)
	}
}

// TestWatchStartsAnHour: a computer starts at most WatchesPerHour watches an hour, live or not.
func TestWatchStartsAnHour(t *testing.T) {
	w := newWatchFixture(t)
	for i := range WatchesPerHour {
		started := w.mustStart("", fmt.Sprintf(`{"server":"fake","tool":"echo","note":"%d"}`, i))
		if _, err := w.svc.scriptWatchStop(w.ctx, w.sb, json.RawMessage(`{"watch":"`+started.ID+`"}`)); err != nil {
			t.Fatal(err)
		}
		w.clock.add(time.Second)
	}
	ans, err := w.start(w.sb, "", `{"server":"fake","tool":"echo"}`)
	if err != nil || ans.Status != "limited" || !strings.Contains(ans.Message, "started 30 watches in the last hour") {
		t.Fatalf("one more: %+v, %v", ans, err)
	}
	w.clock.add(time.Hour)
	w.mustStart("", `{"server":"fake","tool":"echo"}`)
}
