package chat

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
)

// What a tool call's row says. The harnesses title a call their own way, and some titles name
// the tool alone: while the model still writes the call's input ("bash", "Terminal"), when they
// ask ("Run command") or for good (OpenCode's "read"). The row then says what the call's input
// holds: "Run go test ./...".

// Titles of a command nothing more is known about.
const (
	titleCommand   = "Run a command"
	titleUnwritten = "A command it didn't finish writing"
)

// bareTitles are the titles that name a tool but not what it does, in lower case, by kind.
var bareTitles = map[string]map[string]bool{
	"execute": setOf("", "run", "run a command", "run command", "bash", "sh", "shell", "terminal", "command", "exec", "execute", "exec_command", "local_shell"),
	"read":    setOf("", "read", "read a file", "read file"),
	"edit":    setOf("", "edit", "edit a file", "write", "write a file", "multiedit"),
	"search":  setOf("", "search", "grep", "glob"),
	"fetch":   setOf("", "fetch", "fetch a page", "webfetch"),
	"think":   setOf("", "agent:", "start a subagent", "task", "agent", "subagent"),
}

func setOf(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

func bareTitle(title, kind string) bool {
	return bareTitles[kind][strings.ToLower(strings.TrimSpace(title))]
}

// callTitle is the title of a tool call: the harness's own, unless it names the tool alone and
// the input or the locations say more. A call that asks first (asks) is named by its command,
// not by how the agent describes it.
func callTitle(title, kind string, input json.RawMessage, locations []acp.ToolCallLocation, asks bool) string {
	if !bareTitle(title, kind) {
		return title
	}
	var in map[string]json.RawMessage
	_ = json.Unmarshal(input, &in)
	// first is the first of the input's fields that holds text, as one short line.
	first := func(keys ...string) string {
		for _, k := range keys {
			if s := firstLine(commandText(in[k])); s != "" {
				return s
			}
		}
		return ""
	}
	path := first("file_path", "filePath", "path")
	if path == "" && len(locations) > 0 {
		path = firstLine(locations[0].Path)
	}
	verb, what := "", ""
	switch kind {
	case "execute":
		verb, what = "Run", first("description", "command", "cmd")
		if asks {
			what = first("command", "cmd")
		}
		if what == "" {
			return titleCommand
		}
	case "read":
		verb, what = "Read", path
	case "edit":
		verb, what = "Edit", path
		if strings.HasPrefix(strings.ToLower(title), "write") {
			verb = "Write"
		}
	case "search":
		verb, what = "Search", first("pattern", "query")
	case "fetch":
		verb, what = "Fetch", first("url")
	case "think":
		verb, what = "Agent:", first("description", "prompt")
	}
	if what == "" {
		return title
	}
	return verb + " " + what
}

// shellFlag is how Codex runs a script: a shell, -c or -lc, and the script.
var shellFlag = regexp.MustCompile(`^-l?c$`)

// commandText is a field of a call's input as text: a string, or a command's words, whose
// script alone counts when a shell runs one.
func commandText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var words []string
	if json.Unmarshal(raw, &words) != nil {
		return ""
	}
	if len(words) == 3 && shellFlag.MatchString(words[1]) {
		return words[2]
	}
	return strings.Join(words, " ")
}

// maxTitle bounds a title made from a call's input.
const maxTitle = 200

// firstLine is the first line of s that isn't blank, shortened.
func firstLine(s string) string {
	line, rest, _ := strings.Cut(strings.TrimSpace(s), "\n")
	line = strings.TrimSpace(line)
	if len(line) > maxTitle {
		return clip(line, maxTitle) + "…"
	}
	if strings.TrimSpace(rest) != "" {
		return line + " …"
	}
	return line
}

// unwritten says whether a call ended before the model finished writing its input, so nothing is
// known about it and it never ran.
func (b *ToolBody) unwritten() bool {
	in := strings.TrimSpace(string(b.Input))
	return b.Kind == "execute" && b.Status == "pending" && b.Title == titleCommand && (in == "" || in == "{}" || in == "null")
}
