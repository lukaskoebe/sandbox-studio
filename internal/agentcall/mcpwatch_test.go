package agentcall

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// watchCaller answers the watch methods: watch says what mcp_watch answers, status what
// mcp_watch_status answers on its nth call.
func watchCaller(watch func(params map[string]any) (any, error), status func(n int) (any, error)) *fakeCaller {
	tools := mcpCaller(nil)
	n := 0
	return &fakeCaller{reply: func(method string, raw json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		switch method {
		case agentproto.MethodMCPWatch:
			return watch(p)
		case agentproto.MethodMCPWatchStatus:
			n++
			return status(n)
		case agentproto.MethodMCPWatches:
			return json.RawMessage(`{"watches":[{"id":"w1","server":"jira","tool":"search","state":"active","everySeconds":120,
				"endsAt":"2026-11-12T10:30:00Z","calls":3,"note":"the release"}]}`), nil
		case agentproto.MethodMCPWatchStop:
			if p["watch"] != "w1" {
				return nil, errors.New(`this computer has no watch "` + p["watch"].(string) + `"`)
			}
			return json.RawMessage(`{"stopped":"w1"}`), nil
		}
		return tools.reply(method, raw)
	}}
}

func watching(id string) (any, error) {
	return json.RawMessage(`{"status":"watching","watch":{"id":"` + id + `","state":"active"},"message":"Watch ` + id + `: Studio calls search."}`), nil
}

// TestMCPWatchFlags splits a watch's own flags from the tool's: a tool flag's value stays the
// tool's even when it looks like a watch flag, and durations take Go's form or seconds.
func TestMCPWatchFlags(t *testing.T) {
	var got map[string]any
	f := watchCaller(func(p map[string]any) (any, error) {
		got = p
		return watching("w1")
	}, nil)
	r := runCLI(t, f, "", nil, "mcp", "watch", "jira", "search", "--query", "--note", "--every", "90s", "--for=2h", "--exact",
		"--select", ".issues[0].key", "--until", `test("done")`, "--note", "the release", "--maxResults", "3")
	if r.code != ExitOK || !strings.Contains(r.stdout, "Watch w1") {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	args := got["arguments"].(map[string]any)
	if got["server"] != "jira" || got["tool"] != "search" || got["everySeconds"] != 90.0 || got["forSeconds"] != 7200.0 ||
		got["select"] != ".issues[0].key" || got["until"] != `test("done")` || got["note"] != "the release" {
		t.Fatalf("watch %v", got)
	}
	if args["query"] != "--note" || args["exact"] != true || args["maxResults"] != 3.0 {
		t.Fatalf("the tool's arguments %v", args)
	}
	// Defaults are Studio's: nothing sent.
	r = runCLI(t, f, "", nil, "mcp", "watch", "jira", "search", "--query", "x", "--every", "120")
	if r.code != ExitOK || got["everySeconds"] != 120.0 || got["forSeconds"] != nil || got["select"] != nil {
		t.Fatalf("defaults: %v (%s)", got, r.stderr)
	}
	// --wait=false doesn't wait (this caller has no status answer to wait with), and the
	// watch's own flags go before the server too.
	r = runCLI(t, f, "", nil, "mcp", "watch", "--every", "5m", "jira", "search", "--query", "x", "--wait=false")
	if r.code != ExitOK || got["everySeconds"] != 300.0 || got["wait"] != nil {
		t.Fatalf("--wait=false and --every before the server: %v (%d %s)", got, r.code, r.stderr)
	}
	for _, c := range [][]string{
		{"mcp", "watch", "jira", "search", "--query", "x", "--every", "soon"},
		{"mcp", "watch", "jira", "search", "--query", "x", "--every", "0"},
		{"mcp", "watch", "jira", "search", "--query", "x", "--every", "29s"},
		{"mcp", "watch", "jira", "search", "--query", "x", "--every", "45.5s"},
		{"mcp", "watch", "jira", "search", "--query", "x", "--every", "-60"},
		{"mcp", "watch", "jira", "search", "--query", "x", "--for", "0"},
		{"mcp", "watch", "jira", "search", "--query", "x", "--for", "25h"},
		{"mcp", "watch", "jira", "search", "--query", "x", "--for"},
		{"mcp", "watch", "jira"},
		{"mcp", "watch", "jira", "search"}, // --query is required
		{"mcp", "watch", "jira", "search", "--query", "x", "--nope", "1"},
	} {
		if r := runCLI(t, f, "", nil, c...); r.code != ExitUsage {
			t.Fatalf("%v: code %d, stderr %q", c, r.code, r.stderr)
		}
	}
	if r := runCLI(t, f, "", nil, "mcp", "watch", "jira", "nope"); r.code != ExitUsage || !strings.Contains(r.stderr, `no tool "nope"`) {
		t.Fatalf("an unknown tool: %d %q", r.code, r.stderr)
	}
	for _, c := range [][]string{{"mcp", "watch", "--help"}, {"mcp", "watch"}, {"mcp", "watch", "jira", "search", "--help"}} {
		if r := runCLI(t, f, "", nil, c...); r.code != ExitOK || !strings.Contains(r.stdout, "--until JQ") {
			t.Fatalf("%v: %d %q", c, r.code, r.stdout)
		}
	}
	if r := runCLI(t, f, "", nil, "mcp", "watch", "jira", "search", "--help"); !strings.Contains(r.stdout, "--max-results") && !strings.Contains(r.stdout, "--maxResults") {
		t.Fatalf("the tool's flags are missing: %q", r.stdout)
	}
}

// TestMCPWatchOutcomes: a bad jq is a usage mistake; Scripting off waits for the user (75);
// --wait waits for the watch and prints what it fired with, exits 124 when it ran out of time
// and 1 when it failed.
func TestMCPWatchOutcomes(t *testing.T) {
	invalid := watchCaller(func(map[string]any) (any, error) {
		return json.RawMessage(`{"status":"invalid","message":"--until doesn't parse: unexpected EOF"}`), nil
	}, nil)
	if r := runCLI(t, invalid, "", nil, "mcp", "watch", "jira", "search", "--query", "x", "--until", ".a =="); r.code != ExitUsage ||
		!strings.Contains(r.stderr, "--until doesn't parse") {
		t.Fatalf("a bad jq: %d %q", r.code, r.stderr)
	}
	scripting := watchCaller(func(map[string]any) (any, error) {
		return json.RawMessage(`{"status":"awaiting approval","approval":"a1","message":"Scripting is off for jira."}`), nil
	}, nil)
	if r := runCLI(t, scripting, "", nil, "mcp", "watch", "jira", "search", "--query", "x"); r.code != ExitWaiting || !strings.Contains(r.stderr, "studio wait a1") {
		t.Fatalf("Scripting off: %d %q", r.code, r.stderr)
	}
	// --wait: Scripting allowed, then the watch, which fires.
	asked := 0
	fires := watchCaller(func(map[string]any) (any, error) {
		asked++
		if asked == 1 {
			return json.RawMessage(`{"status":"awaiting approval","approval":"a1","message":"Scripting is off for jira."}`), nil
		}
		return watching("w2")
	}, func(n int) (any, error) {
		if n < 3 {
			return json.RawMessage(`{"id":"w2","state":"active"}`), nil
		}
		return json.RawMessage(`{"id":"w2","state":"fired","result":"AT-7","delivered":"wait"}`), nil
	})
	if r := runCLI(t, fires, "", nil, "mcp", "watch", "jira", "search", "--query", "x", "--wait"); r.code != ExitOK || r.stdout != "AT-7\n" || asked != 2 {
		t.Fatalf("--wait fired: %d %q %q (asked %d)", r.code, r.stdout, r.stderr, asked)
	}
	expires := watchCaller(func(map[string]any) (any, error) { return watching("w3") }, func(int) (any, error) {
		return json.RawMessage(`{"id":"w3","state":"expired","reason":"its time ran out","calls":30}`), nil
	})
	if r := runCLI(t, expires, "", nil, "mcp", "watch", "jira", "search", "--query", "x", "--wait"); r.code != ExitExpired ||
		!strings.Contains(r.stderr, "ended without firing") {
		t.Fatalf("--wait expired: %d %q", r.code, r.stderr)
	}
	fails := watchCaller(func(map[string]any) (any, error) { return watching("w4") }, func(int) (any, error) {
		return json.RawMessage(`{"id":"w4","state":"failed","reason":"3 errors in a row, the last: down"}`), nil
	})
	if r := runCLI(t, fails, "", nil, "mcp", "watch", "jira", "search", "--query", "x", "--wait"); r.code != ExitFailed || !strings.Contains(r.stderr, "3 errors") {
		t.Fatalf("--wait failed: %d %q", r.code, r.stderr)
	}
	// A tool at Review: the watch's card, then the watch.
	review := watchCaller(func(map[string]any) (any, error) {
		return json.RawMessage(`{"status":"awaiting approval","approval":"a1","watch":{"id":"w5","state":"pending"},"message":"Waiting for the user."}`), nil
	}, func(int) (any, error) {
		return json.RawMessage(`{"id":"w5","state":"fired","result":"AT-9","delivered":"wait"}`), nil
	})
	if r := runCLI(t, review, "", nil, "mcp", "watch", "jira", "search", "--query", "x"); r.code != ExitWaiting {
		t.Fatalf("at Review: %d %q", r.code, r.stderr)
	}
	if r := runCLI(t, review, "", nil, "mcp", "watch", "jira", "search", "--query", "x", "--wait"); r.code != ExitOK || r.stdout != "AT-9\n" {
		t.Fatalf("at Review with --wait: %d %q %q", r.code, r.stdout, r.stderr)
	}
}

// TestMCPWatchesAndStop lists the computer's watches and stops one.
func TestMCPWatchesAndStop(t *testing.T) {
	f := watchCaller(nil, nil)
	r := runCLI(t, f, "", nil, "mcp", "watches")
	if r.code != ExitOK || !strings.Contains(r.stdout, "w1") || !strings.Contains(r.stdout, "the release") || !strings.Contains(r.stdout, "2 min") {
		t.Fatalf("watches: %d %q", r.code, r.stdout)
	}
	if r := runCLI(t, f, "", nil, "mcp", "watches", "--json"); r.code != ExitOK || !strings.HasPrefix(r.stdout, `{"watches"`) {
		t.Fatalf("--json: %q", r.stdout)
	}
	if r := runCLI(t, f, "", nil, "mcp", "watch", "stop", "w1"); r.code != ExitOK || r.stdout != "Stopped watch w1.\n" {
		t.Fatalf("stop: %d %q %q", r.code, r.stdout, r.stderr)
	}
	if r := runCLI(t, f, "", nil, "mcp", "watch", "stop", "w9"); r.code != ExitFailed || !strings.Contains(r.stderr, "has no watch") {
		t.Fatalf("stop another: %d %q", r.code, r.stderr)
	}
	if r := runCLI(t, f, "", nil, "mcp", "watch", "stop"); r.code != ExitUsage {
		t.Fatalf("stop without an ID: %d", r.code)
	}
	if r := runCLI(t, f, "", nil, "mcp", "--help"); !strings.Contains(r.stdout, "studio mcp watch <server> <tool>") || !strings.Contains(r.stdout, "124") {
		t.Fatalf("the help: %q", r.stdout)
	}
}
