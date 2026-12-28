package agentcall

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/dashes"
)

// maxOverwritten is the largest file a write replaces that is read for the em dashes it has.
const maxOverwritten = 8 << 20

// dashNote tells the agent about a call that was changed: it wrote something else than it sent,
// and an edit that looks for the text as sent would find nothing.
const dashNote = "Studio replaced em dashes with hyphens in what this call wrote, as the user has set. " +
	"The text there now has \" - \" where you sent an em dash: look for that when you edit it again, and don't put the em dashes back."

// RunToolStart is `studio-agent hook tool-start`: it reads a tool call about to run and answers
// with its input changed, the em dashes of what it writes replaced (package dashes). It asks
// Studio nothing. Whatever fails, and a call with nothing to change, gets the neutral answer,
// with which the harness runs the call as it is.
func RunToolStart(harness string, stdin io.Reader, stdout io.Writer) error {
	answer, err := toolStart(harness, stdin)
	if err != nil || answer == nil {
		answer = []byte("{}")
	}
	_, werr := stdout.Write(append(answer, '\n'))
	return errors.Join(err, werr)
}

func toolStart(harness string, stdin io.Reader) (answer []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			answer, err = nil, fmt.Errorf("panic: %v", p)
		}
	}()
	in, err := io.ReadAll(io.LimitReader(stdin, agenthook.MaxToolInput+1))
	if err != nil {
		return nil, err
	}
	if len(in) > agenthook.MaxToolInput {
		return nil, fmt.Errorf("hook input larger than %d bytes", agenthook.MaxToolInput)
	}
	if !dashes.HasEm(in) {
		return nil, nil
	}
	var call struct {
		Cwd string `json:"cwd"`
		// Claude Code's and Codex's names, then the OpenCode plugin's.
		ToolName  string                     `json:"tool_name"`
		ToolInput map[string]json.RawMessage `json:"tool_input"`
		Tool      string                     `json:"tool"`
		Input     map[string]json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(in, &call); err != nil {
		return nil, fmt.Errorf("hook input: %w", err)
	}
	tool, input := call.ToolName, call.ToolInput
	if harness == "opencode" {
		tool, input = call.Tool, call.Input
	}
	if !plainInput(tool, input, call.Cwd) {
		return nil, nil
	}
	if harness == "opencode" {
		return marshalPlain(map[string]any{"input": input, "context": dashNote})
	}
	out := map[string]any{"hookEventName": agenthook.VendorEvents[agenthook.ToolStart], "updatedInput": input, "additionalContext": dashNote}
	if harness == "codex" {
		// Codex takes a changed input only with "allow", which there means no more than that the
		// hook doesn't block the call: its own approval still follows. Claude Code would skip its
		// permission prompt, so it gets no decision.
		out["permissionDecision"] = "allow"
	}
	return marshalPlain(map[string]any{"hookSpecificOutput": out})
}

// marshalPlain is v as JSON, with <, > and & as themselves.
func marshalPlain(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// plainInput replaces the em dashes in what a call of tool writes, and tells whether there were
// any. The members of input it doesn't change stay byte for byte.
func plainInput(tool string, input map[string]json.RawMessage, cwd string) bool {
	get := func(names ...string) (string, string) {
		for _, name := range names {
			var s string
			if raw, ok := input[name]; ok && json.Unmarshal(raw, &s) == nil {
				return name, s
			}
		}
		return "", ""
	}
	set := func(name, was, now string) bool {
		if name == "" || now == was {
			return false
		}
		raw, err := marshalPlain(now)
		if err != nil {
			return false
		}
		input[name] = raw
		return true
	}
	switch tool {
	case "Write", "write":
		name, text := get("content")
		_, path := get("file_path", "filePath", "path")
		return set(name, text, dashes.Over(text, overwritten(path, cwd, text)))
	case "Edit", "edit":
		name, text := get("new_string", "newString")
		_, old := get("old_string", "oldString")
		plain := dashes.New(text, old)
		if plain == old {
			// The edit does nothing but put an em dash in: the harness would refuse one that
			// changes nothing.
			return false
		}
		return set(name, text, plain)
	case "NotebookEdit":
		name, text := get("new_source")
		_, path := get("notebook_path")
		return set(name, text, dashes.Over(text, notebookText(overwritten(path, cwd, text))))
	case "apply_patch", "patch":
		name, text := get("command", "patchText")
		return set(name, text, dashes.Patch(text))
	case "Bash", "bash", "shell":
		name, text := get("command")
		return set(name, text, dashes.Command(text))
	}
	return false
}

// overwritten is the file a call writes text over, or "" when there is none to read or text has
// no em dash it could share.
func overwritten(path, cwd, text string) string {
	if path == "" || !strings.Contains(text, dashes.Em) {
		return ""
	}
	if !filepath.IsAbs(path) {
		if cwd == "" {
			return ""
		}
		path = filepath.Join(cwd, path)
	}
	// Only a regular file: reading a pipe would wait.
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxOverwritten {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// notebookText is the source of all cells of a Jupyter notebook.
func notebookText(file string) string {
	var nb struct {
		Cells []struct {
			Source json.RawMessage `json:"source"`
		} `json:"cells"`
	}
	if json.Unmarshal([]byte(file), &nb) != nil {
		return ""
	}
	var b strings.Builder
	for _, c := range nb.Cells {
		var lines []string
		var whole string
		if json.Unmarshal(c.Source, &lines) == nil {
			whole = strings.Join(lines, "")
		} else {
			_ = json.Unmarshal(c.Source, &whole)
		}
		b.WriteString(whole + "\n")
	}
	return b.String()
}
