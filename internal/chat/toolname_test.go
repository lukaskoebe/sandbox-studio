package chat

import (
	"encoding/json"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestCallTitle(t *testing.T) {
	for _, tc := range []struct {
		title, kind, input string
		path               string
		asks               bool
		want               string
	}{
		// The harness's own title stays.
		{title: "Run the tests", kind: "execute", input: `{"command":"go test"}`, want: "Run the tests"},
		{title: "mcp__tracker__get", kind: "other", input: `{"id":1}`, want: "mcp__tracker__get"},
		// Claude Code's, from before the shim named them.
		{title: "Run", kind: "execute", want: "Run a command"},
		{title: "Run", kind: "execute", input: `{"command":"go vet","description":"Vet the code"}`, want: "Run Vet the code"},
		// claude-agent-acp's and OpenCode's, while the input is on its way and once it is there.
		{title: "Terminal", kind: "execute", input: `{}`, want: "Run a command"},
		{title: "bash", kind: "execute", input: `{"command":"\n\ngo build\ngo test"}`, want: "Run go build …"},
		// Codex's, whose asks and unparsed commands say no more.
		{title: "", kind: "execute", input: `{"command":["/bin/bash","-lc","make all"]}`, want: "Run make all"},
		{title: "", kind: "execute", input: `{"command":["git","status"]}`, want: "Run git status"},
		{title: "Run command", kind: "execute", input: `{"command":"rm -r x","description":"Tidy up"}`, asks: true, want: "Run rm -r x"},
		// OpenCode names its other tools alone, too.
		{title: "read", kind: "read", path: "/workspace/a.go", want: "Read /workspace/a.go"},
		{title: "write", kind: "edit", input: `{"filePath":"b.go"}`, want: "Write b.go"},
		{title: "grep", kind: "search", input: `{"pattern":"TODO","path":"src"}`, want: "Search TODO"},
		{title: "webfetch", kind: "fetch", input: `{"url":"https://example.com"}`, want: "Fetch https://example.com"},
		{title: "task", kind: "think", input: `{"description":"Find retries"}`, want: "Agent: Find retries"},
		{title: "read", kind: "read", want: "read"},
	} {
		var locations []acp.ToolCallLocation
		if tc.path != "" {
			locations = []acp.ToolCallLocation{{Path: tc.path}}
		}
		if got := callTitle(tc.title, tc.kind, json.RawMessage(tc.input), locations, tc.asks); got != tc.want {
			t.Errorf("%q %s %s: %q, want %q", tc.title, tc.kind, tc.input, got, tc.want)
		}
	}
}

// A call's row keeps saying what ran, whichever order its title and input come in.
func TestToolCallKeepsItsName(t *testing.T) {
	f := newFolder(func() string { return "i" })
	apply := func(title, status, input string) string {
		u := acp.SessionUpdate{Kind: acp.UpdateToolCallUpdate, ToolCallID: "a", Status: status, ToolKind: "execute"}
		if title != "" {
			u.Title = &title
		}
		if input != "" {
			u.RawInput = json.RawMessage(input)
		}
		f.apply(u)
		return f.tools["a"].body.(*ToolBody).Title
	}
	for _, step := range []struct{ title, status, input, want string }{
		{"bash", "pending", "{}", "Run a command"},
		{"", "", `{"command":"go test ./..."}`, "Run go test ./..."},
		{"Run command", "in_progress", "", "Run go test ./..."},
		{"go test ./...", "", "", "go test ./..."},
		{"", "completed", "", "go test ./..."},
	} {
		if got := apply(step.title, step.status, step.input); got != step.want {
			t.Fatalf("after %+v: %q", step, got)
		}
	}
}

// A command the turn's end cut off while the model still wrote it never ran, and says so.
func TestUnwrittenCommand(t *testing.T) {
	f := newFolder(func() string { return "i" })
	title := "Run a command"
	f.apply(acp.SessionUpdate{Kind: acp.UpdateToolCall, ToolCallID: "a", Title: &title, ToolKind: "execute", Status: "pending"})
	f.finish()
	if b := f.tools["a"].body.(*ToolBody); b.Title != titleUnwritten || b.Status != ToolStopped {
		t.Fatalf("%+v", b)
	}
}

// Items stored before calls were named are named as they are read.
func TestStoredCallIsNamed(t *testing.T) {
	v := ItemView(store.ChatItem{Kind: KindTool, Body: json.RawMessage(`{"title":"Run","kind":"execute","status":"stopped"}`)})
	if v.Tool == nil || v.Tool.Title != "Run a command" {
		t.Fatalf("%+v", v.Tool)
	}
}
