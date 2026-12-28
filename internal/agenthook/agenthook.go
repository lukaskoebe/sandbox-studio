// Package agenthook is the hook format of each harness as the guest agent sees it: the
// neutral events, how each harness's hook stdin parses into them and how answers render.
// It has no dependencies, so `studio-agent hook` stays small; package harness writes the
// configs that run it.
package agenthook

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// handoff is what Studio tells an agent a chat was moved to of the conversation so far: not what the
// user asks, which memory is recalled for.
var handoff = regexp.MustCompile(`(?s)<studio-handoff>.*?</studio-handoff>`)

// The harness-neutral hook events, as `studio-agent hook <event>` takes them.
const (
	SessionStart = "session-start" // also on resume, clear and after compaction (Source)
	UserPrompt   = "user-prompt"
	PreCompact   = "pre-compact"
	Stop         = "stop" // the end of a turn
	SessionEnd   = "session-end"
	// ToolEnd is the end of one tool call (Claude Code's and Codex's PostToolUse, OpenCode's
	// tool.execute.after), and ToolError one that failed (Claude Code's PostToolUseFailure).
	// They carry no memory: Studio answers them with a note when the host slept while the
	// tool ran (internal/hostsleep).
	ToolEnd   = "tool-end"
	ToolError = "tool-error"
	// ToolStart is a tool call about to run (Claude Code's and Codex's PreToolUse, OpenCode's
	// tool.execute.before). A harness sends it only while the user has Studio replace em dashes,
	// and studio-agent answers it alone, without asking Studio (agentcall.RunToolStart).
	ToolStart = "tool-start"
)

// Events lists the hook events of memory, which every harness runs.
var Events = []string{SessionStart, UserPrompt, PreCompact, Stop, SessionEnd}

// ToolEvents lists the events of single tool calls.
var ToolEvents = []string{ToolEnd, ToolError}

// IsTool reports whether event is one of ToolEvents.
func IsTool(event string) bool { return slices.Contains(ToolEvents, event) }

// known reports whether event is any hook event.
func known(event string) bool { return slices.Contains(Events, event) || IsTool(event) }

// HarnessEvents are the events a harness sends: memory's, plus the tool events it has.
// Codex has no failure event: its PostToolUse also fires after a command that failed.
// OpenCode's plugin sends tool-error for a call that threw, which tool.execute.after skips.
func HarnessEvents(harness string) []string {
	if harness == "codex" {
		return append(slices.Clone(Events), ToolEnd)
	}
	return append(slices.Clone(Events), ToolEvents...)
}

// Extracts reports whether event sends the transcript to extraction.
func Extracts(event string) bool {
	return event == PreCompact || event == Stop || event == SessionEnd
}

// Limits of a hook's input.
const (
	MaxInput = 1 << 20 // stdin
	// MaxToolInput bounds the stdin of a tool event, which carries the tool's input and
	// output: a long file read is more than MaxInput.
	MaxToolInput = 16 << 20
	// MaxDuration is the longest tool call a duration is believed for: 30 days.
	MaxDuration  = 30 * 24 * 3600 * 1000
	MaxPrompt    = 8000 // characters of a prompt that are searched
	MaxSessionID = 128
	MaxString    = 4096
)

// Event is a harness's hook payload in neutral form. It names no sandbox, teammate or
// environment: Studio knows the sandbox from the channel the event arrives on.
type Event struct {
	Harness   string `json:"harness"`
	Event     string `json:"event"`
	SessionID string `json:"sessionId,omitempty"`
	// Source says why a session-start fired: startup, resume, clear or compact.
	Source string `json:"source,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	Cwd    string `json:"cwd,omitempty"`
	// GitRemote is the normalized origin of the repository in Cwd, set by the guest agent.
	GitRemote string `json:"gitRemote,omitempty"`
	// Chat is the Studio chat the session runs for ($STUDIO_CHAT), set by the guest agent at
	// session start; empty for a session started by hand. Studio checks it is the sandbox's.
	Chat string `json:"chat,omitempty"`
	// TranscriptPath is where the harness keeps the session's transcript. The guest agent
	// reads it and sends only the part since the last extraction as Transcript; the path
	// never leaves the guest.
	TranscriptPath string `json:"-"`
	// Transcript is the text of the session since the last extraction, condensed to the
	// messages. OpenCode's plugin sends it inline, starting at TranscriptOffset.
	Transcript       string `json:"transcript,omitempty"`
	TranscriptOffset int64  `json:"transcriptOffset,omitempty"`
	// TranscriptSkipped counts bytes of a long delta that were dropped to bound the size.
	TranscriptSkipped int64 `json:"transcriptSkipped,omitempty"`
	// Ephemeral is a session the harness keeps no transcript of: codex app-server's thread
	// that titles a chat sends its hooks with transcript_path null. The guest agent answers
	// its hooks without asking Studio.
	Ephemeral bool `json:"-"`
	// DurationMs is how long a tool call ran, in milliseconds, as the harness measured it
	// (Claude Code's duration_ms, OpenCode's plugin); 0 when it didn't say. It is a
	// difference within the guest's clock, so it means the same on the host.
	DurationMs int64 `json:"durationMs,omitempty"`
	// Pictures are what a tool call showed the agent or wrote, and what the user put in a
	// prompt. As parsed they are what the hook names; the guest agent keeps those that are
	// files, and only in a terminal, for the user to look at beside it (Terminal).
	Pictures []Picture `json:"pictures,omitempty"`
	// Terminal is the tmux session the harness runs in, set with Pictures.
	Terminal string `json:"terminal,omitempty"`
}

// InputLimit is the most stdin a hook of event reads.
func InputLimit(event string) int {
	if IsTool(event) {
		return MaxToolInput
	}
	return MaxInput
}

// Result is Studio's answer to a hook: context to add to the conversation, if any.
type Result struct {
	Event   string `json:"event"`
	Context string `json:"context,omitempty"`
}

// ErrUnknownEvent is returned for an event a harness doesn't have.
var ErrUnknownEvent = errors.New("unknown hook event")

// claudeStyle is the hook stdin of Claude Code and Codex: both use the same field names
// for the events Studio uses (https://code.claude.com/docs/en/hooks,
// https://learn.chatgpt.com/docs/hooks; recorded from Claude Code 2.1.287 and Codex 0.162.1).
type claudeStyle struct {
	SessionID      string  `json:"session_id"`
	TranscriptPath *string `json:"transcript_path"` // null for an ephemeral session
	Cwd            string  `json:"cwd"`
	HookEventName  string  `json:"hook_event_name"`
	Source         string  `json:"source"`
	Prompt         string  `json:"prompt"`
	// DurationMs is Claude Code's tool time (recorded from 2.1.337); Codex 0.162.1 sends none.
	DurationMs   float64         `json:"duration_ms"`
	ToolName     string          `json:"tool_name"`
	ToolInput    json.RawMessage `json:"tool_input"`
	ToolResponse json.RawMessage `json:"tool_response"`
	// Attachments are a prompt's pictures, from Claude Code 2.1.348 on.
	Attachments []attachment `json:"attachments"`
}

// VendorEvents maps the neutral events to the event names of Claude Code and Codex.
var VendorEvents = map[string]string{
	SessionStart: "SessionStart",
	UserPrompt:   "UserPromptSubmit",
	PreCompact:   "PreCompact",
	Stop:         "Stop",
	SessionEnd:   "SessionEnd",
	ToolEnd:      "PostToolUse",
	ToolError:    "PostToolUseFailure",
	ToolStart:    "PreToolUse",
}

func parseClaudeStyle(harness, event string, stdin []byte) (Event, error) {
	if !known(event) {
		return Event{}, fmt.Errorf("%w %q", ErrUnknownEvent, event)
	}
	if len(stdin) > InputLimit(event) {
		return Event{}, fmt.Errorf("hook input larger than %d bytes", InputLimit(event))
	}
	in := claudeStyle{TranscriptPath: new(string)}
	if err := json.Unmarshal(stdin, &in); err != nil {
		return Event{}, fmt.Errorf("hook input: %w", err)
	}
	if in.HookEventName != "" && in.HookEventName != VendorEvents[event] {
		return Event{}, fmt.Errorf("hook %s got a %s payload", event, in.HookEventName)
	}
	ev := Event{Harness: harness, Event: event, SessionID: in.SessionID, Source: in.Source, Cwd: in.Cwd}
	if in.TranscriptPath == nil {
		ev.Ephemeral = true
	} else {
		ev.TranscriptPath = *in.TranscriptPath
	}
	if event == UserPrompt {
		ev.Prompt = strings.TrimSpace(handoff.ReplaceAllString(in.Prompt, ""))
		ev.Pictures = promptPictures(in.Prompt, in.Attachments)
	}
	if IsTool(event) {
		ev.DurationMs = millis(in.DurationMs)
	}
	if event == ToolEnd {
		ev.Pictures = toolPictures(in.ToolName, in.ToolInput, in.ToolResponse)
	}
	return ev.clean()
}

// clean bounds and checks the fields of an event; it doesn't trust the harness's input.
func (ev Event) clean() (Event, error) {
	if len(ev.SessionID) > MaxSessionID || strings.ContainsFunc(ev.SessionID, isControl) {
		return ev, errors.New("invalid session ID")
	}
	switch ev.Source {
	case "", "startup", "resume", "clear", "compact", "fork":
	default:
		ev.Source = "other"
	}
	if utf8.RuneCountInString(ev.Prompt) > MaxPrompt {
		ev.Prompt = string([]rune(ev.Prompt)[:MaxPrompt])
	}
	if len(ev.Cwd) > MaxString || strings.ContainsFunc(ev.Cwd, isControl) {
		ev.Cwd = ""
	}
	if len(ev.TranscriptPath) > MaxString || strings.ContainsFunc(ev.TranscriptPath, isControl) {
		ev.TranscriptPath = ""
	}
	if ev.TranscriptOffset < 0 {
		ev.TranscriptOffset = 0
	}
	ev.DurationMs = millis(float64(ev.DurationMs))
	return ev, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// millis is a duration a harness sent, or 0 when it is out of bounds.
func millis(f float64) int64 {
	if !(f > 0 && f <= MaxDuration) {
		return 0
	}
	return int64(f)
}

// renderClaudeStyle answers Claude Code and Codex: hookSpecificOutput.additionalContext on
// session-start, user-prompt and the tool events, an empty JSON object otherwise. Both
// accept {} as "no decision"; Codex refuses plain text on Stop, so the neutral answer is
// JSON too. Claude Code puts a tool event's context next to the tool's result (2.1.337), and
// Codex 0.162.1's PostToolUse output schema takes it as developer context.
func renderClaudeStyle(r Result) []byte {
	if r.Context == "" || (r.Event != SessionStart && r.Event != UserPrompt && !IsTool(r.Event)) {
		return []byte("{}\n")
	}
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":     VendorEvents[r.Event],
		"additionalContext": r.Context,
	}})
	return append(b, '\n')
}

// opencodeHook is the stdin the OpenCode plugin writes; the plugin is Studio's own, so the
// format is too.
type opencodeHook struct {
	SessionID        string  `json:"sessionID"`
	Source           string  `json:"source"`
	Prompt           string  `json:"prompt"`
	Cwd              string  `json:"cwd"`
	Transcript       string  `json:"transcript"`
	TranscriptOffset int64   `json:"transcriptOffset"`
	DurationMs       float64 `json:"durationMs"`
}

func parseOpenCode(event string, stdin []byte) (Event, error) {
	if !known(event) {
		return Event{}, fmt.Errorf("%w %q", ErrUnknownEvent, event)
	}
	if len(stdin) > InputLimit(event) {
		return Event{}, fmt.Errorf("hook input larger than %d bytes", InputLimit(event))
	}
	var in opencodeHook
	if err := json.Unmarshal(stdin, &in); err != nil {
		return Event{}, fmt.Errorf("hook input: %w", err)
	}
	ev := Event{Harness: "opencode", Event: event, SessionID: in.SessionID, Source: in.Source, Cwd: in.Cwd}
	if event == UserPrompt {
		ev.Prompt = strings.TrimSpace(handoff.ReplaceAllString(in.Prompt, ""))
	}
	if Extracts(event) {
		ev.Transcript, ev.TranscriptOffset = in.Transcript, in.TranscriptOffset
	}
	if IsTool(event) {
		ev.DurationMs = millis(in.DurationMs)
	}
	return ev.clean()
}

func renderOpenCode(r Result) []byte {
	b, _ := json.Marshal(map[string]string{"context": r.Context})
	return append(b, '\n')
}

// Format is one harness's hook format.
type Format struct {
	Name string
	// StateDirs are where the harness keeps sessions, relative to the home; hooks read
	// transcripts only inside them.
	StateDirs []string
	Parse     func(event string, stdin []byte) (Event, error)
	Render    func(Result) []byte
}

// The formats, by harness name.
var formats = map[string]Format{
	"claude": {
		Name: "claude", StateDirs: []string{".claude"},
		Parse:  func(e string, b []byte) (Event, error) { return parseClaudeStyle("claude", e, b) },
		Render: renderClaudeStyle,
	},
	"codex": {
		Name: "codex", StateDirs: []string{".codex"},
		Parse:  func(e string, b []byte) (Event, error) { return parseClaudeStyle("codex", e, b) },
		Render: renderClaudeStyle,
	},
	"opencode": {
		Name: "opencode", StateDirs: []string{".local/share/opencode", ".local/state/opencode"},
		Parse:  parseOpenCode,
		Render: renderOpenCode,
	},
}

// Lookup returns the hook format of a harness.
func Lookup(name string) (Format, bool) {
	f, ok := formats[name]
	return f, ok
}

var remoteUnsafe = regexp.MustCompile(`[^a-z0-9._/-]+`)

// NormalizeRemote turns a git remote URL into host/path, without scheme, credentials,
// port or ".git": https://user:tok@GitHub.com/a/b.git and git@github.com:a/b both become
// github.com/a/b. It returns "" for anything it can't read.
func NormalizeRemote(remote string) string {
	r := strings.TrimSpace(remote)
	if r == "" || len(r) > 1024 {
		return ""
	}
	var host, path string
	if strings.Contains(r, "://") {
		u, err := url.Parse(r)
		if err != nil {
			return ""
		}
		host, path = u.Hostname(), u.Path
	} else if at, rest, ok := strings.Cut(r, ":"); ok && !strings.Contains(at, "/") {
		// scp-like: [user@]host:path
		if i := strings.LastIndex(at, "@"); i >= 0 {
			at = at[i+1:]
		}
		host, path = at, rest
	} else {
		return "" // a local path
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	out := strings.ToLower(host + "/" + path)
	out = remoteUnsafe.ReplaceAllString(out, "-")
	out = strings.Trim(out, "/-.")
	if host == "" || path == "" || strings.Contains(out, "..") {
		return ""
	}
	return out
}
