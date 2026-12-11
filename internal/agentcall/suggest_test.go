package agentcall

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio suggest` makes a suggestion and exits 0: the agent doesn't wait on it. Its tools
// stay out of the MCP list.
func TestCLISuggest(t *testing.T) {
	f := &fakeCaller{reply: func(method string, raw json.RawMessage) (any, error) {
		if strings.HasPrefix(method, "suggest_") {
			return map[string]any{"status": "suggested", "approval": "ap3", "message": "Go on with your work."}, nil
		}
		return nil, errors.New("unexpected " + method)
	}}
	r := runCLI(t, f, "", nil, "suggest", "rule-add", "api.example.com", "--ports", "443", "--for", "teammate", "--reason", "The build waits on it.")
	if r.code != ExitOK || !strings.Contains(r.stdout, "suggested") || strings.Contains(r.stderr, "waiting") {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if c := f.calls[0]; c.Method != agentproto.MethodSuggestRuleAdd {
		t.Fatalf("method %s", c.Method)
	}
	if got := params(t, f.calls[0]); got["host"] != "api.example.com" || got["ports"] != "443" || got["for"] != "teammate" {
		t.Fatalf("params %v", got)
	}
	r = runCLI(t, f, "", nil, "suggest", "tool-policy", "chat", "send_message", "--policy", "allow", "--reason", "x")
	if r.code != ExitOK || f.calls[1].Method != agentproto.MethodSuggestToolPolicy {
		t.Fatalf("tool-policy: code %d, %v", r.code, f.calls)
	}
	if got := params(t, f.calls[1]); got["server"] != "chat" || got["tool"] != "send_message" {
		t.Fatalf("params %v", got)
	}
	r = runCLI(t, f, "", nil, "suggest", "tool-note", "tracker", "create_issue", "always create tickets in English", "--reason", "x")
	if r.code != ExitOK || f.calls[2].Method != agentproto.MethodSuggestToolNote {
		t.Fatalf("tool-note: code %d, %v", r.code, f.calls)
	}
	if got := params(t, f.calls[2]); got["server"] != "tracker" || got["tool"] != "create_issue" || got["note"] != "always create tickets in English" {
		t.Fatalf("params %v", got)
	}
	if r = runCLI(t, f, "", nil, "suggest", "rule-add", "api.example.com", "--action", "proxy", "--reason", "x"); r.code != ExitUsage {
		t.Fatalf("a proxy rule: code %d", r.code)
	}
	if h := runCLI(t, f, "", nil, "suggest"); h.code != ExitUsage || !strings.Contains(h.stderr, "marked\nProposed") || !strings.Contains(h.stderr, "suggest withdraw <approval>") ||
		!strings.Contains(h.stderr, "suggest rule-delete") {
		t.Fatalf("group help: %q", h.stderr)
	}
	if h := runCLI(t, f, "", nil, "--help"); !strings.Contains(h.stdout, "suggest rule-add") {
		t.Fatalf("help doesn't name studio suggest: %q", h.stdout)
	}
	for _, tool := range SuggestTools {
		if slices.ContainsFunc(Tools, func(t Tool) bool { return t.Name == tool.Name }) {
			t.Errorf("%s is an MCP tool", tool.Name)
		}
	}
}
