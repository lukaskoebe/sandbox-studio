package agentcall

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
)

// runToolStart is the hook's answer to a call.
func runToolStart(t *testing.T, harness, stdin string) string {
	t.Helper()
	var out bytes.Buffer
	_ = RunToolStart(harness, strings.NewReader(stdin), &out)
	return strings.TrimSpace(out.String())
}

func TestToolStartAnswers(t *testing.T) {
	note, _ := json.Marshal(dashNote)
	edit := `{"hook_event_name":"PreToolUse","tool_name":"Edit","tool_input":{"file_path":"/w/a — b.md","old_string":"a — b","new_string":"a — b, c — d <x>","replace_all":false}}`
	want := `{"hookSpecificOutput":{"additionalContext":` + string(note) + `,"hookEventName":"PreToolUse",` +
		`"updatedInput":{"file_path":"/w/a — b.md","new_string":"a — b, c - d <x>","old_string":"a — b","replace_all":false}}}`
	// No permissionDecision for Claude Code: it would skip its permission prompt.
	if got := runToolStart(t, "claude", edit); got != want {
		t.Errorf("claude: got\n%s\nwant\n%s", got, want)
	}
	// Codex takes updatedInput only with "allow".
	want = `{"hookSpecificOutput":{"additionalContext":` + string(note) + `,"hookEventName":"PreToolUse","permissionDecision":"allow",` +
		`"updatedInput":{"command":"*** Begin Patch\n*** Add File: x\n+a - b\n*** End Patch"}}}`
	if got := runToolStart(t, "codex", `{"tool_name":"apply_patch","tool_input":{"command":"*** Begin Patch\n*** Add File: x\n+a — b\n*** End Patch"}}`); got != want {
		t.Errorf("codex: got\n%s\nwant\n%s", got, want)
	}
	want = `{"context":` + string(note) + `,"input":{"content":"a - b","path":"x"}}`
	if got := runToolStart(t, "opencode", `{"tool":"write","input":{"path":"x","content":"a \u2014 b"}}`); got != want {
		t.Errorf("opencode: got\n%s\nwant\n%s", got, want)
	}
}

// What needs no change, and what can't be read, runs as it is.
func TestToolStartNeutral(t *testing.T) {
	for _, in := range []string{
		``, `not json —`, `{"tool_name":"Write"}`, `{"tool_name":"Write","tool_input":"—"}`,
		`{"tool_name":"Write","tool_input":{"file_path":"/x","content":"plain"}}`,
		`{"tool_name":"Write","tool_input":{"file_path":"/x — y","content":7}}`,
		`{"tool_name":"Bash","tool_input":{"command":"grep — a"}}`,
		`{"tool_name":"Grep","tool_input":{"pattern":"a — b"}}`,
		`{"tool_name":"Edit","tool_input":{"file_path":"/x","old_string":"a — b","new_string":"a — c"}}`,
		// Nothing but the dash changes: replaced, the edit would be one the harness refuses.
		`{"tool_name":"Edit","tool_input":{"file_path":"/x","old_string":"a - b","new_string":"a — b"}}`,
		strings.Repeat(" ", agenthook.MaxToolInput+1),
	} {
		if got := runToolStart(t, "claude", in); got != "{}" {
			t.Errorf("%.80q answered %s", in, got)
		}
	}
}

// A write over a file keeps the em dashes the file has.
func TestToolStartOverwrite(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"a.md":    "The fox — brown.\n",
		"n.ipynb": `{"cells":[{"source":["one — two\n","three"]},{"source":"four — five"}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ tool, path, pathKey, key, text, want string }{
		{"Write", filepath.Join(dir, "a.md"), "file_path", "content", "The fox — brown.\nNew — line.\n", "The fox — brown.\nNew - line.\n"},
		{"Write", "a.md", "file_path", "content", "The fox — brown.\nNew — line.\n", "The fox — brown.\nNew - line.\n"},
		{"Write", filepath.Join(dir, "none.md"), "file_path", "content", "The fox — brown.\n", "The fox - brown.\n"},
		{"Write", dir, "file_path", "content", "The fox — brown.\n", "The fox - brown.\n"},
		{"NotebookEdit", filepath.Join(dir, "n.ipynb"), "notebook_path", "new_source", "one — two\nfour — five\nsix — seven", "one — two\nfour — five\nsix - seven"},
	} {
		in, _ := json.Marshal(map[string]any{"tool_name": c.tool, "cwd": dir, "tool_input": map[string]string{c.pathKey: c.path, c.key: c.text}})
		var out struct {
			H struct {
				UpdatedInput map[string]string `json:"updatedInput"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(runToolStart(t, "claude", string(in))), &out); err != nil {
			t.Fatal(err)
		}
		if got := out.H.UpdatedInput[c.key]; got != c.want || out.H.UpdatedInput[c.pathKey] != c.path {
			t.Errorf("%s %s: %v, want %q", c.tool, c.path, out.H.UpdatedInput, c.want)
		}
	}
}
