package claudeacp

import (
	"encoding/json"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
)

func TestToolCallShowsAsItsBlockStarts(t *testing.T) {
	m := newMapper()
	m.stream(json.RawMessage(`{"type":"message_start","message":{"id":"msg_1"}}`))
	got := m.stream(json.RawMessage(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"Write","input":{}}}`))
	if len(got) != 1 || got[0].Kind != acp.UpdateToolCall || got[0].Status != "pending" || *got[0].Title != "Write a file" || got[0].ToolKind != "edit" {
		t.Fatalf("start: %+v", got)
	}
	// TodoWrite is the plan, which shows once its input is complete.
	if got := m.stream(json.RawMessage(`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_2","name":"TodoWrite","input":{}}}`)); len(got) != 0 {
		t.Fatalf("todo: %+v", got)
	}
	got = m.assistant(json.RawMessage(`{"id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Write","input":{"file_path":"/workspace/a.go","content":"package a"}}]}`))
	if len(got) != 1 || got[0].Kind != acp.UpdateToolCallUpdate || got[0].Status != "in_progress" || *got[0].Title != "Write /workspace/a.go" ||
		len(got[0].Locations) != 1 || len(got[0].RawInput) == 0 {
		t.Fatalf("complete: %+v", got)
	}
	// The complete message comes once; a repeat shows nothing again.
	if got := m.assistant(json.RawMessage(`{"id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Write","input":{"file_path":"/workspace/a.go"}}]}`)); len(got) != 0 {
		t.Fatalf("repeat: %+v", got)
	}
	// Without stream events, the complete block shows the call.
	got = m.assistant(json.RawMessage(`{"id":"msg_2","content":[{"type":"tool_use","id":"toolu_3","name":"Bash","input":{"command":"ls"}}]}`))
	if len(got) != 1 || got[0].Kind != acp.UpdateToolCall || *got[0].Title != "Run ls" {
		t.Fatalf("unstreamed: %+v", got)
	}
	if got := m.user(json.RawMessage(`{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}`)); len(got) != 1 || got[0].Status != "completed" {
		t.Fatalf("result: %+v", got)
	}
}

// A call is named while the model still writes its input, as soon as that says what it does: a
// turn stopped meanwhile never brings the complete message.
func TestToolCallIsNamedWhileItsInputStreams(t *testing.T) {
	for _, tc := range []struct {
		tool, bare string
		deltas     []string
		want       string // "" for no name before the complete message
	}{
		{"Bash", "Run a command", []string{`{"comm`, `and": "go te`, `st ./..."`, `, "description": "Run the tests"}`}, "Run go test ./..."},
		{"Bash", "Run a command", []string{`{"description":"Run the tests"`, `,"command":"go test"}`}, "Run Run the tests"},
		// The first line of a long script names it before the script is complete.
		{"Bash", "Run a command", []string{`{"command": "cat > a.txt <<'EOF'`, `\none\ntw`}, "Run cat > a.txt <<'EOF' …"},
		{"Bash", "Run a command", []string{`{"command": "\n`, `  make`, ` all\n`}, "Run make all"},
		{"Bash", "Run a command", []string{`{"command": "printf 'a\\n`, `b'`}, ""},
		{"Bash", "Run a command", []string{`{"command": "go te`}, ""},
		{"Bash", "Run a command", []string{`{}`}, ""},
		{"Write", "Write a file", []string{`{"file_path":"/workspace/a.go","content":"pack`}, "Write /workspace/a.go"},
		{"Agent", "Start a subagent", []string{`{"description":"Find retries",`}, "Agent: Find retries"},
	} {
		m := newMapper()
		m.stream(json.RawMessage(`{"type":"message_start","message":{"id":"msg_1"}}`))
		got := m.stream(json.RawMessage(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"` + tc.tool + `","input":{}}}`))
		if len(got) != 1 || *got[0].Title != tc.bare {
			t.Fatalf("%s: start %+v", tc.tool, got)
		}
		var names []string
		for _, d := range tc.deltas {
			ev, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]string{"type": "input_json_delta", "partial_json": d}})
			for _, u := range m.stream(ev) {
				if u.Kind != acp.UpdateToolCallUpdate || u.ToolCallID != "t1" || u.Status != "" {
					t.Fatalf("%s %q: %+v", tc.tool, d, u)
				}
				names = append(names, *u.Title)
			}
		}
		if tc.want == "" && len(names) != 0 || tc.want != "" && (len(names) != 1 || names[0] != tc.want) {
			t.Errorf("%s %q: named %q, want %q", tc.tool, tc.deltas, names, tc.want)
		}
	}
}

func TestToolCallTitles(t *testing.T) {
	for _, tc := range []struct{ tool, input, want string }{
		{"Bash", `{}`, "Run a command"},
		{"Bash", `{"command":" ","description":""}`, "Run a command"},
		{"Bash", `{"command":"cd web\npnpm build","run_in_background":true}`, "Run cd web …"},
		{"Bash", `{"command":"ls","description":"List files"}`, "Run List files"},
		{"Read", `{}`, "Read a file"},
		{"WebSearch", `{"query":"go"}`, "Search the web for go"},
	} {
		if got, _, _ := toolCall(tc.tool, json.RawMessage(tc.input)); got != tc.want {
			t.Errorf("%s %s: %q, want %q", tc.tool, tc.input, got, tc.want)
		}
	}
}
