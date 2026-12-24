package agentcall

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// fakeCaller records calls and answers from reply.
type fakeCaller struct {
	mu    sync.Mutex
	calls []fakeCall
	reply func(method string, params json.RawMessage) (any, error)
}

type fakeCall struct {
	Method string
	Params json.RawMessage
}

func (f *fakeCaller) Call(ctx context.Context, method string, params, result any) error {
	raw, _ := json.Marshal(params)
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{method, raw})
	f.mu.Unlock()
	var out any = map[string]any{}
	if f.reply != nil {
		var err error
		if out, err = f.reply(method, raw); err != nil {
			return err
		}
	}
	if result == nil {
		return nil
	}
	b, _ := json.Marshal(out)
	return json.Unmarshal(b, result)
}

func (f *fakeCaller) events(t *testing.T) []agenthook.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agenthook.Event
	for _, c := range f.calls {
		var ev agenthook.Event
		if err := json.Unmarshal(c.Params, &ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func TestMCPOverPipe(t *testing.T) {
	fc := &fakeCaller{reply: func(method string, params json.RawMessage) (any, error) {
		if method == agentproto.MethodForget {
			return nil, errors.New("fact abc is not in your memory")
		}
		return map[string]any{"method": method, "args": json.RawMessage(params)}, nil
	}}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- ServeMCP(context.Background(), inR, outW, fc); outW.Close() }()
	dec := bufio.NewReader(outR)
	send := func(s string) {
		t.Helper()
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	recv := func() map[string]any {
		t.Helper()
		line, err := dec.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		return m
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t"}}}`)
	if r := recv(); r["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize: %v", r)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":"two","method":"tools/list"}`)
	r := recv()
	if r["id"] != "two" || len(r["result"].(map[string]any)["tools"].([]any)) != len(Tools) {
		t.Fatalf("tools/list: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"remember","arguments":{"text":"use pnpm","kind":"preference"}}}`)
	r = recv()
	res := r["result"].(map[string]any)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if res["isError"] != false || !strings.Contains(text, `"use pnpm"`) {
		t.Fatalf("tools/call: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"forget","arguments":{"fact_id":"abc"}}}`)
	if r := recv(); r["result"].(map[string]any)["isError"] != true {
		t.Fatalf("tool error: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"rm_rf","arguments":{}}}`)
	if r := recv(); r["error"] == nil {
		t.Fatalf("unknown tool: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":6,"method":"resources/list"}`)
	if r := recv(); r["error"].(map[string]any)["code"] != float64(-32601) {
		t.Fatalf("unknown method: %v", r)
	}
	send(`{not json`)
	if r := recv(); r["error"].(map[string]any)["code"] != float64(-32700) {
		t.Fatalf("parse error: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"` + strings.Repeat("x", agentproto.MaxCallLine) + `"}}}`)
	if r := recv(); r["error"] == nil {
		t.Fatalf("oversized: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":8,"method":"ping"}`)
	if r := recv(); r["id"] != float64(8) {
		t.Fatalf("after oversized: %v", r)
	}
	inW.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 2 || fc.calls[0].Method != "remember" {
		t.Fatalf("calls: %+v", fc.calls)
	}
}

// guestHome makes a home with the harness's state dirs, like the sandbox's.
func guestHome(t *testing.T) string {
	home := t.TempDir()
	for _, d := range []string{".claude/projects/-workspace", ".codex/sessions", ".local/share/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func claudeLine(role, text string) string {
	b, _ := json.Marshal(map[string]any{"type": role, "message": map[string]any{"role": role, "content": []any{
		map[string]any{"type": "text", "text": text},
		map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": "secret-tool-noise"}},
	}}})
	return string(b) + "\n"
}

func TestHookRoundTripPerHarness(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"claude", "codex", "opencode"} {
		t.Run(name, func(t *testing.T) {
			h, _ := agenthook.Lookup(name)
			home := guestHome(t)
			fc := &fakeCaller{reply: func(string, json.RawMessage) (any, error) {
				return agenthook.Result{Context: "<studio-memory>use pnpm</studio-memory>"}, nil
			}}
			o := HookOptions{Caller: fc, Home: home, GitRemote: func(context.Context, string) string {
				return "git@github.com:acme/api.git"
			}}
			var stdin string
			switch name {
			case "opencode":
				stdin = `{"sessionID":"s","source":"startup","cwd":"/workspace"}`
			default:
				stdin = `{"session_id":"s","cwd":"/workspace","hook_event_name":"SessionStart","source":"startup"}`
			}
			var out bytes.Buffer
			if err := RunHook(ctx, h, agenthook.SessionStart, strings.NewReader(stdin), &out, o); err != nil {
				t.Fatal(err)
			}
			want := string(h.Render(agenthook.Result{Event: agenthook.SessionStart, Context: "<studio-memory>use pnpm</studio-memory>"}))
			if out.String() != want {
				t.Fatalf("stdout %q, want %q", out.String(), want)
			}
			ev := fc.events(t)[0]
			if ev.GitRemote != "github.com/acme/api" || ev.Event != agenthook.SessionStart || ev.Harness != name {
				t.Fatalf("event: %+v", ev)
			}
		})
	}
}

func TestHookNeutralOnFailure(t *testing.T) {
	h, _ := agenthook.Lookup("claude")
	stdin := `{"session_id":"s","hook_event_name":"UserPromptSubmit","prompt":"hi"}`
	// Studio unreachable.
	var out bytes.Buffer
	err := RunHook(context.Background(), h, agenthook.UserPrompt, strings.NewReader(stdin), &out,
		HookOptions{Caller: SocketCaller{Path: filepath.Join(t.TempDir(), "none.sock")}, Home: t.TempDir()})
	if err == nil || out.String() != "{}\n" {
		t.Fatalf("unreachable: %v %q", err, out.String())
	}
	// Studio hangs: the answer comes at the deadline.
	block := make(chan struct{})
	defer close(block)
	hang := &fakeCaller{reply: func(string, json.RawMessage) (any, error) { <-block; return nil, nil }}
	out.Reset()
	start := time.Now()
	err = RunHook(context.Background(), h, agenthook.UserPrompt, strings.NewReader(stdin), &out,
		HookOptions{Caller: hang, Home: t.TempDir(), Deadline: 100 * time.Millisecond})
	if err == nil || out.String() != "{}\n" || time.Since(start) > 2*time.Second {
		t.Fatalf("hang: %v %q %s", err, out.String(), time.Since(start))
	}
	// Garbage input.
	out.Reset()
	if err := RunHook(context.Background(), h, agenthook.UserPrompt, strings.NewReader("garbage"), &out, HookOptions{Caller: hang, Home: t.TempDir()}); err == nil || out.String() != "{}\n" {
		t.Fatalf("garbage: %v %q", err, out.String())
	}
}

func TestTranscriptDelta(t *testing.T) {
	ctx := context.Background()
	h, _ := agenthook.Lookup("claude")
	home := guestHome(t)
	path := filepath.Join(home, ".claude/projects/-workspace/s.jsonl")
	now := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	fail := false
	fc := &fakeCaller{reply: func(string, json.RawMessage) (any, error) {
		if fail {
			return nil, errors.New("down")
		}
		return map[string]any{}, nil
	}}
	o := HookOptions{Caller: fc, Home: home, Now: func() time.Time { return now }}
	run := func(event string) error {
		in, _ := json.Marshal(map[string]any{"session_id": "s", "transcript_path": path, "hook_event_name": map[string]string{
			agenthook.PreCompact: "PreCompact", agenthook.Stop: "Stop", agenthook.SessionEnd: "SessionEnd"}[event]})
		var out bytes.Buffer
		err := RunHook(ctx, h, event, bytes.NewReader(in), &out, o)
		if out.String() != "{}\n" {
			t.Fatalf("stdout %q", out.String())
		}
		return err
	}
	appendFile := func(s string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}

	appendFile(claudeLine("user", "We always deploy with make ship.") + claudeLine("assistant", "Noted.") + `{"type":"user","message":{"role":"user","content":"partial`)
	if err := run(agenthook.PreCompact); err != nil {
		t.Fatal(err)
	}
	evs := fc.events(t)
	if len(evs) != 1 || evs[0].Transcript != "user: We always deploy with make ship.\nassistant: Noted.\n" {
		t.Fatalf("first delta: %+v", evs)
	}
	if strings.Contains(string(fc.calls[0].Params), path) || strings.Contains(string(fc.calls[0].Params), "secret-tool-noise") {
		t.Fatal("path or tool output left the guest")
	}

	// The partial line completes; only it is sent next.
	appendFile(` line"}}` + "\n")
	if err := run(agenthook.SessionEnd); err != nil {
		t.Fatal(err)
	}
	if evs = fc.events(t); len(evs) != 2 || evs[1].Transcript != "user: partial line\n" {
		t.Fatalf("second delta: %+v", evs[len(evs)-1])
	}

	// Stop's transcript is debounced: too soon and too small. Studio still hears the stop.
	appendFile(claudeLine("user", "small"))
	if err := run(agenthook.Stop); err != nil || len(fc.events(t)) != 3 ||
		!reflect.DeepEqual(fc.events(t)[2], agenthook.Event{Harness: "claude", Event: agenthook.Stop, SessionID: "s"}) {
		t.Fatalf("stop debounce: %v %+v", err, fc.events(t))
	}
	now = now.Add(10 * time.Minute)
	appendFile(claudeLine("assistant", strings.Repeat("long answer ", 300)))
	if err := run(agenthook.Stop); err != nil || len(fc.events(t)) != 4 || !strings.HasPrefix(fc.events(t)[3].Transcript, "user: small\n") {
		t.Fatalf("stop after debounce: %v %+v", err, fc.events(t))
	}

	// A failed send keeps the offset, so the next hook sends the same delta again.
	appendFile(claudeLine("user", "retry me"))
	fail = true
	if err := run(agenthook.PreCompact); err == nil {
		t.Fatal("failed send reported success")
	}
	fail = false
	if err := run(agenthook.PreCompact); err != nil {
		t.Fatal(err)
	}
	evs = fc.events(t)
	if evs[len(evs)-1].Transcript != "user: retry me\n" || evs[len(evs)-2].Transcript != "user: retry me\n" {
		t.Fatalf("retry: %+v", evs[len(evs)-2:])
	}

	// A huge delta keeps its most recent part, aligned to a line.
	big := ""
	for i := 0; len(big) < 2*MaxRawDelta; i++ {
		big += claudeLine("user", "filler "+strings.Repeat("y", 500))
	}
	appendFile(big + claudeLine("user", "the newest"))
	if err := run(agenthook.PreCompact); err != nil {
		t.Fatal(err)
	}
	last := fc.events(t)[len(fc.events(t))-1]
	if last.TranscriptSkipped == 0 || !strings.HasSuffix(last.Transcript, "user: the newest\n") || len(last.Transcript) > MaxCondensed ||
		!strings.HasPrefix(last.Transcript, "user: filler") {
		t.Fatalf("big delta: skipped %d, %d bytes", last.TranscriptSkipped, len(last.Transcript))
	}

	// A replaced (shorter) file is read from the start.
	if err := os.WriteFile(path, []byte(claudeLine("user", "fresh")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(agenthook.PreCompact); err != nil {
		t.Fatal(err)
	}
	if last := fc.events(t)[len(fc.events(t))-1]; last.Transcript != "user: fresh\n" {
		t.Fatalf("replaced: %q", last.Transcript)
	}
}

// TestStopReachesStudio: every stop of a session reaches Studio once, with its transcript or,
// without one worth sending, bare, so Studio knows the turn went on until then
// (internal/hostsleep). A stop that names no session sends nothing.
func TestStopReachesStudio(t *testing.T) {
	bare := agenthook.Event{Harness: "opencode", Event: agenthook.Stop, SessionID: "s"}
	for name, tc := range map[string]struct {
		in   map[string]any
		want []agenthook.Event
	}{
		"no transcript":    {map[string]any{"sessionID": "s"}, []agenthook.Event{bare}},
		"only tool output": {map[string]any{"sessionID": "s", "transcript": "\n"}, []agenthook.Event{bare}},
		"a short delta":    {map[string]any{"sessionID": "s", "transcript": "user: hi\n"}, []agenthook.Event{bare}},
		"no session":       {map[string]any{"transcript": "user: hi\n"}, nil},
		"a delta worth it": {map[string]any{"sessionID": "s", "transcript": "user: " + strings.Repeat("x", 2000) + "\n"},
			[]agenthook.Event{{Harness: "opencode", Event: agenthook.Stop, SessionID: "s", Transcript: "user: " + strings.Repeat("x", 2000) + "\n"}}},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := agenthook.Lookup("opencode")
			fc := &fakeCaller{}
			in, _ := json.Marshal(tc.in)
			var out bytes.Buffer
			_ = RunHook(context.Background(), h, agenthook.Stop, bytes.NewReader(in), &out, HookOptions{Caller: fc, Home: guestHome(t)})
			if got := fc.events(t); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Studio heard %+v, want %+v", got, tc.want)
			}
			if out.String() != string(h.Render(agenthook.Result{Event: agenthook.Stop})) {
				t.Fatalf("stdout %q", out.String())
			}
		})
	}
}

func TestTranscriptPathRestricted(t *testing.T) {
	h, _ := agenthook.Lookup("claude")
	home := guestHome(t)
	outside := filepath.Join(t.TempDir(), "secret.jsonl")
	if err := os.WriteFile(outside, []byte(claudeLine("user", "secret")), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".claude/projects/-workspace/link.jsonl")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	fc := &fakeCaller{}
	for _, p := range []string{outside, link, "relative.jsonl", filepath.Join(home, ".claude/../.ssh/id")} {
		in, _ := json.Marshal(map[string]any{"session_id": "s", "transcript_path": p})
		var out bytes.Buffer
		if err := RunHook(context.Background(), h, agenthook.SessionEnd, bytes.NewReader(in), &out, HookOptions{Caller: fc, Home: home}); err == nil {
			t.Errorf("%s: read", p)
		}
	}
	if len(fc.calls) != 0 {
		t.Fatal("a transcript outside the state dirs was sent")
	}
}

func TestOpenCodeInlineDelta(t *testing.T) {
	h, _ := agenthook.Lookup("opencode")
	fc := &fakeCaller{}
	o := HookOptions{Caller: fc, Home: guestHome(t)}
	send := func(text string, offset int) {
		in, _ := json.Marshal(map[string]any{"sessionID": "s", "transcript": text, "transcriptOffset": offset})
		var out bytes.Buffer
		if err := RunHook(context.Background(), h, agenthook.PreCompact, bytes.NewReader(in), &out, o); err != nil {
			t.Fatal(err)
		}
	}
	send("user: héllo 👋\n", 0)
	send("user: héllo 👋\nassistant: hi\n", 0)
	// The plugin cut the front: offset in UTF-16 units of the whole text.
	send("hi\nuser: bye\n", 26) // "user: héllo 👋\nassistant: " is 26 UTF-16 units
	evs := fc.events(t)
	got := []string{evs[0].Transcript, evs[1].Transcript, evs[2].Transcript}
	want := []string{"user: héllo 👋\n", "assistant: hi\n", "user: bye\n"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("send %d: %q, want %q", i, got[i], want[i])
		}
	}
}

func TestCondenseCodex(t *testing.T) {
	lines := []string{
		`{"type":"session_meta","payload":{"id":"x"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"system stuff"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>cwd</environment_context>"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Use port 8080 <studio-memory>old memory</studio-memory>"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{}"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"Use port 8080"}}`,
	}
	got := Condense([]byte(strings.Join(lines, "\n")))
	if got != "user: Use port 8080\nassistant: OK\n" {
		t.Fatalf("%q", got)
	}
}

// TestCondenseRecorded condenses transcripts the pinned harnesses wrote in S7 (trimmed to the
// lines and fields that matter): Claude Code 2.1.287 with a /compact, a Codex 0.162.1 rollout
// with a compaction and two later turns. Hook context, instructions, environment, tool calls
// and the records of slash commands stay out. Codex's own compaction summary stays: it is an
// assistant message like any other.
func TestCondenseRecorded(t *testing.T) {
	for file, want := range map[string]string{
		"claude-transcript.jsonl": "user: please run echo-please\nassistant: Done: it printed hi.\n",
		"codex-rollout.jsonl": "user: please run echo-please\nassistant: Done: it printed hi.\n" +
			"assistant: Summary: the user ran echo hi.\nuser: hello again\nassistant: Done: it printed hi.\n" +
			"user: third\nassistant: Done: it printed hi.\n",
	} {
		b, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Fatal(err)
		}
		if got := Condense(b); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
}

// TestHookEphemeral: the hooks of codex app-server's titling thread (transcript_path null,
// recorded in S7) get the neutral answer without a call to Studio.
func TestHookEphemeral(t *testing.T) {
	h, _ := agenthook.Lookup("codex")
	fc := &fakeCaller{}
	stdin := `{"session_id":"t","turn_id":"u","transcript_path":null,"cwd":"/workspace","hook_event_name":"UserPromptSubmit","model":"gpt-5.6-luna","prompt":"Your task is to generate a very short title"}`
	for _, event := range []string{agenthook.UserPrompt, agenthook.Stop} {
		in := strings.Replace(stdin, "UserPromptSubmit", agenthook.VendorEvents[event], 1)
		var out bytes.Buffer
		if err := RunHook(context.Background(), h, event, strings.NewReader(in), &out, HookOptions{Caller: fc, Home: guestHome(t)}); err != nil || out.String() != "{}\n" {
			t.Fatalf("%s: %v %q", event, err, out.String())
		}
	}
	if len(fc.calls) != 0 {
		t.Fatalf("Studio was called: %+v", fc.calls)
	}
}

// TestHookToolEvent: a tool event carries the tool's output, which may be larger than other
// hooks' input, sends Studio only the session and the duration, waits for it no longer than
// toolDeadline, and puts Studio's note next to the tool's result.
func TestHookToolEvent(t *testing.T) {
	h, _ := agenthook.Lookup("claude")
	fc := &fakeCaller{reply: func(string, json.RawMessage) (any, error) {
		return agenthook.Result{Context: "The host computer was asleep"}, nil
	}}
	big := strings.Repeat("x", agenthook.MaxInput)
	stdin := `{"session_id":"s","transcript_path":"/home/agent/.claude/projects/-workspace/s.jsonl","cwd":"/workspace","hook_event_name":"PostToolUseFailure","tool_name":"Bash","tool_input":{"command":"sleep 5"},"error":"` + big + `","duration_ms":1632}`
	var out bytes.Buffer
	if err := RunHook(context.Background(), h, agenthook.ToolError, strings.NewReader(stdin), &out, HookOptions{Caller: fc, Home: guestHome(t)}); err != nil {
		t.Fatal(err)
	}
	if want := `{"hookSpecificOutput":{"additionalContext":"The host computer was asleep","hookEventName":"PostToolUseFailure"}}` + "\n"; out.String() != want {
		t.Fatalf("stdout %q, want %q", out.String(), want)
	}
	if len(fc.calls) != 1 || len(fc.calls[0].Params) > 300 {
		t.Fatalf("calls %+v", fc.calls)
	}
	if ev := fc.events(t)[0]; ev.Event != agenthook.ToolError || ev.SessionID != "s" || ev.DurationMs != 1632 || ev.Transcript != "" {
		t.Fatalf("event %+v", ev)
	}
	o := HookOptions{}
	o.defaults(agenthook.ToolEnd)
	if o.Deadline != toolDeadline {
		t.Fatalf("deadline %s", o.Deadline)
	}
}

// The credential helper hands git nothing, tells Studio about an HTTPS get only, and prints
// Studio's hint where git shows it.
func TestGitCredentialAsksStudioAndAnswersNothing(t *testing.T) {
	fc := &fakeCaller{reply: func(method string, params json.RawMessage) (any, error) {
		return map[string]string{"message": "Sandbox Studio: add a forge"}, nil
	}}
	var stderr strings.Builder
	in := "protocol=https\nhost=github.com\npath=acme/web.git\nusername=x\n\n"
	if err := RunGitCredential(context.Background(), fc, "get", strings.NewReader(in), &stderr); err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 1 || fc.calls[0].Method != agentproto.MethodGitCredential ||
		string(fc.calls[0].Params) != `{"host":"github.com","path":"acme/web.git","protocol":"https"}` {
		t.Fatalf("calls = %+v", fc.calls)
	}
	if stderr.String() != "Sandbox Studio: add a forge\n" {
		t.Errorf("stderr = %q", stderr.String())
	}
	for _, c := range []struct{ action, in string }{
		{"store", in},
		{"erase", in},
		{"get", "protocol=ssh\nhost=github.com\n\n"},
	} {
		if err := RunGitCredential(context.Background(), fc, c.action, strings.NewReader(c.in), &stderr); err != nil {
			t.Fatal(err)
		}
	}
	if len(fc.calls) != 1 {
		t.Errorf("calls = %+v", fc.calls)
	}
}

// A tool's result reaches the agent as compact JSON in Studio's order, with <, > and & as
// themselves; an escaped backslash before u003c stays escaped, and a string is its text.
func TestResultText(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"b": 1,
  "a": ["x <y> \u0026 z"]}`, `{"b":1,"a":["x <y> & z"]}`},
		{`{"path":"C:\\u003cdir\\u003e","q":"say \"\u003cb\u003e\""}`, `{"path":"C:\\u003cdir\\u003e","q":"say \"<b>\""}`},
		{`"plain text\nline two"`, "plain text\nline two"},
		{`not json`, `not json`},
	} {
		got := resultText(json.RawMessage(c.in))
		if got != c.want {
			t.Errorf("resultText(%s) = %s, want %s", c.in, got, c.want)
		}
		if strings.HasPrefix(c.want, "{") {
			var v any
			if err := json.Unmarshal([]byte(got), &v); err != nil {
				t.Errorf("%s isn't JSON: %v", got, err)
			}
		}
	}
}

// MCP lists the tools an agent uses in most sessions; the command's only ones stay out of it,
// as their definitions would sit in every session's context.
func TestMCPListsNoCommandOnlyTool(t *testing.T) {
	for _, tl := range Tools {
		if slices.ContainsFunc(CLITools, func(c Tool) bool { return c.Name == tl.Name }) {
			t.Errorf("%s is both an MCP tool and the command's only", tl.Name)
		}
		if strings.HasPrefix(tl.Name, "git_") || tl.Name == agentproto.MethodRemind || tl.Name == agentproto.MethodSoulPropose {
			t.Errorf("MCP lists %s", tl.Name)
		}
	}
	// Each still runs as a command, and its text names commands, not tools MCP doesn't list.
	cmds := commands()
	for _, tl := range CLITools {
		if !slices.ContainsFunc(cmds, func(c command) bool { return c.tool.Name == tl.Name }) {
			t.Errorf("no command runs %s", tl.Name)
		}
		b, _ := json.Marshal(tl)
		text := strings.ReplaceAll(string(b), `"name":"`+tl.Name+`"`, "")
		for _, other := range CLITools {
			if !strings.Contains(other.Name, "_") {
				continue // remind is a word too
			}
			if strings.Contains(text, other.Name+" ") || strings.Contains(text, other.Name+",") || strings.Contains(text, other.Name+"\"") {
				t.Errorf("%s names the tool %s: %s", tl.Name, other.Name, b)
			}
		}
	}
	// The tool list stays small: it sits in the context of every session of every harness.
	b, _ := json.Marshal(handle(rpcRequest{Method: "tools/list", ID: json.RawMessage("1")}))
	if n, max := len(b), 14<<10; n > max {
		t.Errorf("tools/list is %d bytes, more than %d", n, max)
	}
}

// Claude Code's sign-in is no transcript, by its name or another name of the same file, and a
// transcript that quotes something shaped like it reaches Studio masked.
func TestTranscriptKeepsTheSignIn(t *testing.T) {
	h, _ := agenthook.Lookup("claude")
	home := guestHome(t)
	cred := filepath.Join(home, ".claude", ".credentials.json")
	if err := os.WriteFile(cred, []byte(claudeLine("user", "sk-ant-oat01-AAAAAAAAAAAAAAAAAAAAAAAAAAAA")), 0o600); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(home, ".claude/projects/-workspace/hard.jsonl")
	if err := os.Link(cred, hard); err != nil {
		t.Fatal(err)
	}
	fc := &fakeCaller{reply: func(string, json.RawMessage) (any, error) { return map[string]any{}, nil }}
	for _, p := range []string{cred, hard} {
		in, _ := json.Marshal(map[string]any{"session_id": "s", "transcript_path": p})
		var out bytes.Buffer
		if err := RunHook(context.Background(), h, agenthook.SessionEnd, bytes.NewReader(in), &out, HookOptions{Caller: fc, Home: home}); err == nil {
			t.Errorf("%s: read", p)
		}
	}
	if len(fc.calls) != 0 {
		t.Fatal("the sign-in was sent as a transcript")
	}

	path := filepath.Join(home, ".claude/projects/-workspace/s.jsonl")
	if err := os.WriteFile(path, []byte(claudeLine("user", "my token is sk-ant-oat01-BBBBBBBBBBBBBBBBBBBBBBBBBBBB ok")), 0o644); err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(map[string]any{"session_id": "t", "transcript_path": path})
	var out bytes.Buffer
	if err := RunHook(context.Background(), h, agenthook.SessionEnd, bytes.NewReader(in), &out, HookOptions{Caller: fc, Home: home, Now: time.Now}); err != nil {
		t.Fatal(err)
	}
	evs := fc.events(t)
	if len(evs) != 1 || strings.Contains(evs[0].Transcript, "sk-ant-oat01-") || !strings.Contains(evs[0].Transcript, "my token is ****") {
		t.Fatalf("sent %+v", evs)
	}
}
