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
	if len(got) != 1 || got[0].Kind != acp.UpdateToolCall || got[0].Status != "pending" || *got[0].Title != "Write" || got[0].ToolKind != "edit" {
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
