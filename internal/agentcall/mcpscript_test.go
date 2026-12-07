package agentcall

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// fakeTools is what mcp_tools answers for the server "jira": a tool whose schema has every
// kind of argument, as a server's JSON has it.
const fakeTools = `{"server":{"slug":"jira","title":"Jira","status":"ready","scripting":true,"tools":2},
"tools":[
 {"name":"search","description":"Searches issues.\nMore lines.","readOnly":true,"policy":"allow","inputSchema":{"type":"object",
  "required":["query"],"properties":{
   "query":{"type":"string","description":"JQL"},
   "maxResults":{"type":"integer"},
   "score":{"type":"number"},
   "exact":{"type":"boolean"},
   "order":{"type":["string","null"],"enum":["asc","desc"]},
   "fields":{"type":"array"},
   "filter":{"type":"object"},
   "issue_key":{"type":"string"}}}},
 {"name":"create_issue","description":"Creates an issue.","readOnly":false,"policy":"review","inputSchema":{"type":"object","properties":{"summary":{"type":"string"}}}}
]}`

// mcpCaller answers the mcp tools; call says what mcp_call answers each time.
func mcpCaller(call func(n int, params map[string]any) (any, error)) *fakeCaller {
	n := 0
	return &fakeCaller{reply: func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case agentproto.MethodMCPServers:
			return json.RawMessage(`{"servers":[{"slug":"jira","title":"Jira","status":"ready","scripting":false,"tools":2,"limits":{"reads":30,"writes":5,"day":1000}}]}`), nil
		case agentproto.MethodMCPTools:
			var p map[string]any
			_ = json.Unmarshal(raw, &p)
			if p["server"] != "jira" && p["server"] != "watch" {
				return nil, errors.New("Studio has no MCP server for this computer")
			}
			return json.RawMessage(fakeTools), nil
		case agentproto.MethodMCPCall:
			var p map[string]any
			_ = json.Unmarshal(raw, &p)
			n++
			return call(n, p)
		case agentproto.MethodApprovalStatus:
			return json.RawMessage(`{"approval":"a1","kind":"mcp.scripting","status":"approved","settled":true,"result":{"status":"allowed"}}`), nil
		}
		return nil, errors.New("unexpected " + method)
	}}
}

func done(text string) (any, error) {
	return json.RawMessage(`{"status":"done","result":{"content":[{"type":"text","text":` + quote(text) + `}]}}`), nil
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestMCPFlags makes a tool's flags from its schema: each type converted, -- or _ in a name,
// --json for nested arguments with the flags winning, and the required ones checked.
func TestMCPFlags(t *testing.T) {
	var got map[string]any
	f := mcpCaller(func(_ int, p map[string]any) (any, error) {
		got = p
		return done("found 2")
	})
	r := runCLI(t, f, `{"filter":{"project":"ATLAS"},"query":"from json"}`, nil, "mcp", "jira", "search", "--query", "status = open",
		"--maxResults=5", "--score", "0.5", "--exact", "--order", "desc", "--fields", `["key","summary"]`, "--issue-key", "AT-1", "--json", "-")
	if r.code != ExitOK || r.stdout != "found 2\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if got["server"] != "jira" || got["tool"] != "search" {
		t.Fatalf("call %v", got)
	}
	args := got["arguments"].(map[string]any)
	want := map[string]any{"query": "status = open", "maxResults": float64(5), "score": 0.5, "exact": true, "order": "desc",
		"fields": []any{"key", "summary"}, "issue_key": "AT-1", "filter": map[string]any{"project": "ATLAS"}}
	gotJSON, _ := json.Marshal(args)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("arguments %s, want %s", gotJSON, wantJSON)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--maxResults", "5"}, "give --query"},
		{[]string{"--query", "x", "--order", "sideways"}, "--order is one of asc, desc"},
		{[]string{"--query", "x", "--maxResults", "many"}, "--maxResults is a number"},
		{[]string{"--query", "x", "--nope", "1"}, "unknown flag --nope"},
		{[]string{"loose"}, "a tool takes flags"},
	} {
		r := runCLI(t, f, "", nil, append([]string{"mcp", "jira", "search"}, c.args...)...)
		if r.code != ExitUsage || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%v: code %d, stderr %q, want %q", c.args, r.code, r.stderr, c.want)
		}
	}
	if r := runCLI(t, f, "", nil, "mcp", "jira", "nope"); r.code != ExitUsage || !strings.Contains(r.stderr, `jira has no tool "nope"`) {
		t.Fatalf("unknown tool: code %d, stderr %q", r.code, r.stderr)
	}
}

func TestMCPListsAndHelp(t *testing.T) {
	f := mcpCaller(func(int, map[string]any) (any, error) { return nil, errors.New("no call while listing") })
	r := runCLI(t, f, "", nil, "mcp")
	if r.code != ExitOK || !strings.Contains(r.stdout, "jira") || !strings.Contains(r.stdout, "off") {
		t.Fatalf("servers: code %d, stdout %q", r.code, r.stdout)
	}
	r = runCLI(t, f, "", nil, "mcp", "jira")
	for _, want := range []string{"search", "read", "allow", "Searches issues.", "create_issue", "write", "review"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("tools: missing %q in %q", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "More lines") {
		t.Fatalf("tools: a description's later lines are listed: %q", r.stdout)
	}
	r = runCLI(t, f, "", nil, "mcp", "jira", "search", "--help")
	for _, want := range []string{"--query", "required", "--maxResults", "--issue-key", "integer", "asc|desc", "--json", "--raw", "a read"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("help: missing %q in %q", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "default: this repository") {
		t.Fatalf("help: Studio's own conventions in an MCP tool's help: %q", r.stdout)
	}
	if r := runCLI(t, f, "", nil, "mcp", "--help"); r.code != ExitOK || !strings.Contains(r.stdout, "Exit codes") {
		t.Fatalf("mcp help: %q", r.stdout)
	}
	if r := runCLI(t, f, "", nil, "--help"); !strings.Contains(r.stdout, "mcp <server> <tool>") || !strings.Contains(r.stdout, "mcp request") {
		t.Fatalf("studio help lacks the mcp commands: %q", r.stdout)
	}
	// A server named like a subcommand is reached with --server.
	if r := runCLI(t, f, "", nil, "mcp", "--server", "watch"); r.code != ExitOK || !strings.Contains(r.stdout, "search") {
		t.Fatalf("--server: code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	for _, c := range f.calls {
		if c.Method == agentproto.MethodMCPCall {
			t.Fatal("listing made a call")
		}
	}
}

func TestMCPOutcomes(t *testing.T) {
	answer := func(raw string) *fakeCaller {
		return mcpCaller(func(int, map[string]any) (any, error) { return json.RawMessage(raw), nil })
	}
	run := func(f *fakeCaller, extra ...string) cliRun {
		return runCLI(t, f, "", nil, append([]string{"mcp", "jira", "search", "--query", "x"}, extra...)...)
	}
	r := run(answer(`{"status":"done","result":{"content":[{"type":"text","text":"ignored"}],"structuredContent":{"issues":[{"key":"AT-1"}]}}}`))
	if r.code != ExitOK || !strings.Contains(r.stdout, `"key": "AT-1"`) || strings.Contains(r.stdout, "ignored") {
		t.Fatalf("structured: code %d, stdout %q", r.code, r.stdout)
	}
	r = run(answer(`{"status":"done","result":{"content":[{"type":"text","text":"t"}],"structuredContent":{"a":1}}}`), "--raw")
	if r.code != ExitOK || !strings.Contains(r.stdout, `"structuredContent":{"a":1}`) {
		t.Fatalf("raw: code %d, stdout %q", r.code, r.stdout)
	}
	r = run(answer(`{"status":"done","result":{"content":[{"type":"text","text":"no such project"}],"isError":true}}`))
	if r.code != ExitFailed || r.stdout != "" || !strings.Contains(r.stderr, "no such project") {
		t.Fatalf("tool error: code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	r = run(answer(`{"status":"limited","retryAfter":12,"message":"Studio's limit: 30 reads a minute to jira from this computer. Try again in 12 s."}`))
	if r.code != ExitLimited || !strings.Contains(r.stderr, "Try again in 12 s") {
		t.Fatalf("limited: code %d, stderr %q", r.code, r.stderr)
	}
	r = run(answer(`{"status":"awaiting approval","approval":"a1","message":"Waiting for the user: Scripting is off for jira"}`))
	if r.code != ExitWaiting || !strings.Contains(r.stderr, "studio wait a1") {
		t.Fatalf("waiting: code %d, stderr %q", r.code, r.stderr)
	}
	// --wait waits for the user's answer, then makes the call.
	f := mcpCaller(func(n int, _ map[string]any) (any, error) {
		if n == 1 {
			return json.RawMessage(`{"status":"awaiting approval","approval":"a1","message":"waiting"}`), nil
		}
		return done("after the answer")
	})
	r = run(f, "--wait")
	if r.code != ExitOK || r.stdout != "after the answer\n" {
		t.Fatalf("--wait: code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	// A refusal of Studio's is an error, exit 1.
	f = mcpCaller(func(int, map[string]any) (any, error) {
		return nil, errors.New("The user said not now to scripting jira")
	})
	if r := run(f); r.code != ExitFailed || !strings.Contains(r.stderr, "not now") {
		t.Fatalf("refused: code %d, stderr %q", r.code, r.stderr)
	}
}

// TestMCPSubcommandsReserved keeps the subcommands in the list Studio refuses as servers' names.
func TestMCPSubcommandsReserved(t *testing.T) {
	for _, w := range []string{"request", "help"} {
		found := false
		for _, s := range MCPSubcommands {
			found = found || s == w
		}
		if !found {
			t.Errorf("%s isn't reserved", w)
		}
	}
}
