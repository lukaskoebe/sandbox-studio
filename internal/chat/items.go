package chat

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Item kinds.
const (
	KindUser       = "user"
	KindAgent      = "agent"
	KindThought    = "thought"
	KindTool       = "tool"
	KindPlan       = "plan"
	KindPermission = "permission"
	KindQuestion   = "question"
	KindMarker     = "marker"
)

// Marker kinds.
const (
	MarkerStopped     = "stopped"     // the user stopped the turn
	MarkerInterrupted = "interrupted" // the agent or Studio went away mid-turn
	MarkerError       = "error"       // the turn failed
	MarkerLimit       = "limit"       // max tokens, max turn requests or a refusal
	MarkerNotice      = "notice"      // the agent's own notice
	MarkerCompaction  = "compaction"  // the agent compacted its context
	MarkerTerminal    = "terminal"    // the turn happened in the TUI
	MarkerUndo        = "undo"        // the user undid turns
	MarkerJob         = "job"         // a job the chat's agent started, or its harness's own background task, ended
	MarkerFallback    = "fallback"    // the model failed, and the turn goes on with the teammate's fallback
	MarkerRetry       = "retry"       // the turn failed for its model's limit or outage, and Studio tries it again, or gave up
)

// MaxBody caps an item's stored body. Text beyond it is dropped and the body marked
// truncated.
const MaxBody = 256 << 10

// UserBody is the user's prompt.
type UserBody struct {
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Mentions    []Mention    `json:"mentions,omitempty"`
	// Lead is set on a message Lead sent as a step of a plan: one the user approved, or a
	// follow-up Lead's settings let it send without asking.
	Lead *FromLead `json:"lead,omitempty"`
	// Watch is set on the news of a watch the chat's agent started with `studio mcp watch`,
	// which Studio sends when it fires or fails.
	Watch *FromWatch `json:"watch,omitempty"`
	// Job is set on the news of a job the chat's agent started with `studio job start`, which
	// Studio sends when it exits.
	Job *FromJob `json:"job,omitempty"`
	// Reminder is set on a reminder the chat's agent set with `studio remind`, which Studio
	// writes at its time.
	Reminder *FromReminder `json:"reminder,omitempty"`
	// Suggestion is set on the user's note declining a change the chat's agent suggested with
	// `studio suggest`, which Studio writes into the chat.
	Suggestion *FromSuggestion `json:"suggestion,omitempty"`
	// Scan is set on Studio's word about connections of the computer it refused as part of a
	// network scan, which it writes into the running chat once per scan.
	Scan *FromScan `json:"scan,omitempty"`
	// Peer is set on another teammate's question or answer (`studio ask`), which Studio writes
	// into the chat.
	Peer *FromPeer `json:"peer,omitempty"`
	// Review is set on what the user's review of a push, a pull request or the agent's review of
	// one came to, which Studio writes into the chat.
	Review *FromReview `json:"review,omitempty"`
	// Run is set on the message of a task's scheduled run or a teammate's check-in, which Studio
	// writes into the task's or the check-ins' thread.
	Run *FromRun `json:"run,omitempty"`
	// Next is set on a step the chat's agent set itself with `studio next`, which Studio started
	// after the turn before, or the user did.
	Next *FromNext `json:"next,omitempty"`
	// kept are the attached pictures Studio copied into its chat-images folder for the thread,
	// recorded once the message is (Service.keepAttached).
	kept []store.ChatImage
}

// FromLead says which of Lead's plans a message came from, and when the user approved it.
type FromLead struct {
	Name       string    `json:"name" doc:"Lead's name when it sent the message"`
	PlanID     string    `json:"planId"`
	Plan       string    `json:"plan" doc:"The plan's title"`
	ApprovedAt time.Time `json:"approvedAt" doc:"When the user approved the message; zero for one sent without asking"`
	Auto       bool      `json:"auto,omitempty" doc:"A follow-up Lead sent without asking, in a thread its plan started, as its settings allow"`
}

// FromWatch says which of the agent's MCP watches a message is the news of
// (docs/design/mcp-scripting.md#watches).
type FromWatch struct {
	ID     string `json:"id"`
	Server string `json:"server" doc:"The MCP server's slug"`
	Tool   string `json:"tool"`
	Event  string `json:"event" enum:"fired,failed" doc:"It fired, or three errors in a row ended it"`
}

// FromPeer says which question of another teammate's, or answer to the chat's own, a message is
// (docs/teammates.md#questions-between-teammates).
type FromPeer struct {
	ID       string `json:"id" doc:"The question's"`
	Event    string `json:"event" enum:"question,answer,none" doc:"none: there is no answer, and the message says why"`
	Teammate string `json:"teammate" doc:"The other teammate's name"`
	ChatID   string `json:"chatId,omitempty" doc:"The other teammate's chat, once it has one"`
}

// FromReview says which of the user's reviews a message tells the agent about
// (docs/git-review.md#review-feedback).
type FromReview struct {
	ID      string `json:"id" doc:"The review's approval"`
	Kind    string `json:"kind" enum:"push,pull_request,review" doc:"What was reviewed: a push, a pull request to open, or the agent's review of a pull request"`
	Subject string `json:"subject" doc:"The branch, or the pull request as owner/repo#number"`
	Outcome string `json:"outcome" enum:"approved,rejected,failed,replaced,waiting" doc:"failed: approved, but the forge refused it"`
}

// FromScan says which network scan of the computer's a message of Studio's is about
// (docs/network.md#scans).
type FromScan struct {
	ID   string `json:"id"`
	What string `json:"what" doc:"The scan in words, such as 198.18.0.0/24 port 8080"`
}

// FromJob says which of the agent's jobs a message is the news of (docs/agent-cli.md#jobs).
type FromJob struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Event is exited for a job whose program exited, gone for one its computer's guest agent
	// no longer knew, computer for jobs that ended with their computer, which runs again.
	Event string `json:"event" enum:"exited,gone,computer"`
	Code  int    `json:"code" doc:"An exited job's exit code; -1 when a signal ended it"`
}

// Mention is a file of the workspace the prompt names as @path, or @path:start-end for
// some of its lines, or another chat of the environment it names as @"title". The agent gets
// a link to a file and reads it itself; a chat's conversation goes with the prompt
// (chatMentions).
type Mention struct {
	Path  string `json:"path,omitempty" maxLength:"4096" doc:"A file's path, relative to /workspace, slash-separated; empty for a chat"`
	Start int    `json:"start,omitempty" minimum:"0" doc:"The first line mentioned; 0 for the whole file"`
	End   int    `json:"end,omitempty" minimum:"0" doc:"The last line mentioned; 0 for just start"`
	Chat  string `json:"chat,omitempty" maxLength:"64" doc:"Another chat of the environment: the agent gets its conversation, condensed"`
	Title string `json:"title,omitempty" maxLength:"200" doc:"What the text names the chat as, after its @"`
}

// Attachment describes a file sent with a prompt. Its content goes to the agent, and a
// picture's is kept for the thread too.
type Attachment struct {
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	Picture  bool   `json:"picture,omitempty" doc:"Studio kept the picture: GET …/items/{item}/image?src=attachment:<index> serves it"`
}

// TextBody is an agent message or thought, streamed in chunks.
type TextBody struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ToolBody is a tool call: its status follows the agent's updates.
type ToolBody struct {
	Title     string                 `json:"title"`
	Kind      string                 `json:"kind,omitempty" doc:"read, edit, delete, move, search, execute, think, fetch, switch_mode or other"`
	Status    string                 `json:"status,omitempty" enum:"pending,in_progress,completed,failed,stopped" doc:"stopped: the turn ended before the call did"`
	Content   []acp.ToolCallContent  `json:"content,omitempty"`
	Locations []acp.ToolCallLocation `json:"locations,omitempty"`
	Input     json.RawMessage        `json:"input,omitempty" doc:"The tool's raw input, as the agent reports it"`
	Truncated bool                   `json:"truncated,omitempty"`
}

// PlanBody is the agent's plan, replaced whole by each update.
type PlanBody struct {
	Entries []acp.PlanEntry `json:"entries"`
}

// PermissionBody is a tool call the agent asks to run; it is also an approval.
type PermissionBody struct {
	ToolCall acp.ToolCallUpdate `json:"toolCall"`
	// Input is what the tool call would run (PermissionPayload.Input): Studio keeps no raw input.
	Input        string                 `json:"input,omitempty"`
	InputClipped bool                   `json:"inputClipped,omitempty"`
	Options      []acp.PermissionOption `json:"options"`
	// Outcome is the option chosen, empty while pending or when cancelled.
	Outcome string `json:"outcome,omitempty"`
}

// QuestionBody is a form the agent asks the user to fill in (ACP elicitation).
type QuestionBody struct {
	Message string          `json:"message"`
	Schema  json.RawMessage `json:"schema,omitempty" doc:"The form, as a restricted JSON Schema"`
	Action  string          `json:"action,omitempty" enum:"accept,decline,cancel" doc:"The answer's action, once answered"`
	Answer  json.RawMessage `json:"answer,omitempty" doc:"The submitted values, for accept"`
}

// MarkerBody is a line between items: why a turn ended, an undo, a handover.
type MarkerBody struct {
	Kind string `json:"kind" enum:"stopped,interrupted,error,limit,notice,compaction,terminal,undo,job,fallback,retry"`
	Text string `json:"text"`
	// Job is what ended, for a job marker.
	Job *JobMarker `json:"job,omitempty"`
}

// JobMarker is the end of a job the chat's agent started, or of its harness's own background
// task, as a line in the chat.
type JobMarker struct {
	// ID is the job's; empty for a harness's task.
	ID   string `json:"id,omitempty"`
	Name string `json:"name" doc:"The job's name, or the harness's description of its task"`
	// Harness names the harness whose own task it was, such as Claude Code.
	Harness   string `json:"harness,omitempty"`
	State     string `json:"state" enum:"exited,stopped,ended"`
	Code      int    `json:"code" doc:"An exited job's exit code; -1 when a signal ended it"`
	Signal    string `json:"signal,omitempty"`
	StoppedBy string `json:"stoppedBy,omitempty" enum:"user,agent"`
	EndReason string `json:"endReason,omitempty" enum:"computer,unexpected,memory,gone,agent" doc:"Why it ended: its computer stopped, its computer stopped unexpectedly (no stop from Studio), the machine Studio runs on ran out of memory and ended its computer, its guest agent no longer knew it, or (a harness's task) its agent stopped"`
	Again     bool   `json:"again,omitempty" doc:"It starts again with its computer (its restart policy)"`
	Attempt   int    `json:"attempt,omitempty" doc:"It exited and starts again in a moment: which start in a row that is"`
	Retries   int    `json:"retries,omitempty" doc:"How many starts in a row there may be"`
	Seconds   int64  `json:"seconds" doc:"How long it ran"`
}

// Item is a chat item with its body decoded; exactly the field of its kind is set
// (text for agent and thought).
type Item struct {
	store.ChatItem
	User       *UserBody       `json:"user,omitempty"`
	Text       *TextBody       `json:"text,omitempty"`
	Tool       *ToolBody       `json:"tool,omitempty"`
	Plan       *PlanBody       `json:"plan,omitempty"`
	Permission *PermissionBody `json:"permission,omitempty"`
	Question   *QuestionBody   `json:"question,omitempty"`
	Marker     *MarkerBody     `json:"marker,omitempty"`
}

// newBody returns an empty body of kind.
func newBody(kind string) any {
	switch kind {
	case KindUser:
		return &UserBody{}
	case KindAgent, KindThought:
		return &TextBody{}
	case KindTool:
		return &ToolBody{}
	case KindPlan:
		return &PlanBody{}
	case KindPermission:
		return &PermissionBody{}
	case KindQuestion:
		return &QuestionBody{}
	default:
		return &MarkerBody{}
	}
}

// ItemView decodes a stored item.
func ItemView(it store.ChatItem) Item {
	v := Item{ChatItem: it}
	body := newBody(it.Kind)
	if json.Unmarshal(it.Body, body) != nil {
		return v
	}
	switch b := body.(type) {
	case *UserBody:
		v.User = b
	case *TextBody:
		v.Text = b
	case *ToolBody:
		// Items from before callTitle hold the harness's title as it came.
		b.Title = callTitle(b.Title, b.Kind, b.Input, b.Locations, false)
		v.Tool = b
	case *PlanBody:
		v.Plan = b
	case *PermissionBody:
		v.Permission = b
	case *QuestionBody:
		v.Question = b
	case *MarkerBody:
		v.Marker = b
	}
	return v
}

// encodeBody marshals a body within MaxBody, truncating or dropping optional content
// with a strictly decreasing fallback for every body type.
func encodeBody(body any) json.RawMessage {
	if b, ok := marshalBody(body); ok {
		return b
	}
	switch v := body.(type) {
	case *TextBody:
		return encodeTextBody(v)
	case *ToolBody:
		return encodeToolBody(v)
	case *QuestionBody:
		return encodeQuestionBody(v)
	case *UserBody:
		return encodeUserBody(v)
	case *PlanBody:
		return encodePlanBody(v)
	case *PermissionBody:
		return encodePermissionBody(v)
	case *MarkerBody:
		return encodeMarkerBody(v)
	default:
		return json.RawMessage(`{"kind":"","text":""}`)
	}
}

func marshalBody(body any) (json.RawMessage, bool) {
	b, err := json.Marshal(body)
	return b, err == nil && len(b) <= MaxBody
}

func encodeTextBody(body *TextBody) json.RawMessage {
	c := *body
	c.Truncated = true
	for {
		if b, ok := marshalBody(&c); ok {
			return b
		}
		if c.Text == "" {
			b, _ := json.Marshal(&TextBody{Truncated: true})
			return b
		}
		c.Text = halveString(c.Text)
	}
}

func encodeToolBody(body *ToolBody) json.RawMessage {
	c := *body
	c.Truncated = true
	for {
		if b, ok := marshalBody(&c); ok {
			return b
		}
		if c.Input != nil {
			c.Input = nil
			continue
		}
		if content := shrinkContent(c.Content); content != nil {
			c.Content = content
			continue
		}
		if len(c.Content) != 0 {
			c.Content = nil
			continue
		}
		if len(c.Locations) != 0 {
			c.Locations = nil
			continue
		}
		if shrinkLongestString(&c.Title, &c.Kind, &c.Status) {
			continue
		}
		b, _ := json.Marshal(&ToolBody{Truncated: true})
		return b
	}
}

func encodeQuestionBody(body *QuestionBody) json.RawMessage {
	c := *body
	for {
		if b, ok := marshalBody(&c); ok {
			return b
		}
		if c.Answer != nil {
			c.Answer = nil
			continue
		}
		if c.Schema != nil {
			c.Schema = nil
			continue
		}
		if shrinkLongestString(&c.Message, &c.Action) {
			continue
		}
		b, _ := json.Marshal(&QuestionBody{})
		return b
	}
}

func encodeUserBody(body *UserBody) json.RawMessage {
	c := *body
	for {
		if b, ok := marshalBody(&c); ok {
			return b
		}
		if len(c.Attachments) != 0 {
			c.Attachments = c.Attachments[:len(c.Attachments)/2]
			continue
		}
		if len(c.Mentions) != 0 {
			c.Mentions = c.Mentions[:len(c.Mentions)/2]
			continue
		}
		if c.Text != "" {
			c.Text = halveString(c.Text)
			continue
		}
		b, _ := json.Marshal(&UserBody{})
		return b
	}
}

func encodePlanBody(body *PlanBody) json.RawMessage {
	c := *body
	for {
		if b, ok := marshalBody(&c); ok {
			return b
		}
		if len(c.Entries) != 0 {
			c.Entries = c.Entries[:len(c.Entries)/2]
			continue
		}
		b, _ := json.Marshal(&PlanBody{Entries: []acp.PlanEntry{}})
		return b
	}
}

func encodePermissionBody(body *PermissionBody) json.RawMessage {
	c := *body
	c.ToolCall.RawInput = nil
	for {
		if b, ok := marshalBody(&c); ok {
			return b
		}
		if content := shrinkContent(c.ToolCall.Content); content != nil {
			c.ToolCall.Content = content
			continue
		}
		if len(c.ToolCall.Content) != 0 {
			c.ToolCall.Content = nil
			continue
		}
		if len(c.ToolCall.Locations) != 0 {
			c.ToolCall.Locations = nil
			continue
		}
		if shrinkLongestString(&c.ToolCall.Title, &c.ToolCall.Kind, &c.ToolCall.Status, &c.ToolCall.ToolCallID, &c.Outcome) {
			continue
		}
		// RequestPermission bounds the full option list before saving, so this fallback
		// is only for malformed or legacy bodies whose options alone exceed MaxBody.
		if b, ok := marshalBody(&PermissionBody{Options: c.Options}); ok {
			return b
		}
		b, _ := json.Marshal(&PermissionBody{Options: []acp.PermissionOption{}})
		return b
	}
}

func encodeMarkerBody(body *MarkerBody) json.RawMessage {
	c := *body
	for {
		if b, ok := marshalBody(&c); ok {
			return b
		}
		if shrinkLongestString(&c.Text, &c.Kind) {
			continue
		}
		b, _ := json.Marshal(&MarkerBody{})
		return b
	}
}

func shrinkLongestString(values ...*string) bool {
	longest := -1
	for i, value := range values {
		if len(*value) > 0 && (longest < 0 || len(*value) > len(*values[longest])) {
			longest = i
		}
	}
	if longest < 0 {
		return false
	}
	*values[longest] = halveString(*values[longest])
	return true
}

func halveString(s string) string {
	if s == "" {
		return ""
	}
	return clip(s, len(s)/2)
}

// shrinkContent halves the longest text of tool content, or returns nil when nothing
// is left to cut.
func shrinkContent(in []acp.ToolCallContent) []acp.ToolCallContent {
	out := make([]acp.ToolCallContent, len(in))
	copy(out, in)
	longest, field := -1, 0
	size := func(c acp.ToolCallContent) (int, int) {
		best, f := 0, 0
		if c.Content != nil && len(c.Content.Text) > best {
			best, f = len(c.Content.Text), 1
		}
		if len(c.NewText) > best {
			best, f = len(c.NewText), 2
		}
		if c.OldText != nil && len(*c.OldText) > best {
			best, f = len(*c.OldText), 3
		}
		return best, f
	}
	max := 64
	for i, c := range out {
		if n, f := size(c); n > max {
			max, longest, field = n, i, f
		}
	}
	if longest < 0 {
		return nil
	}
	c := out[longest]
	switch field {
	case 1:
		block := *c.Content
		block.Text = clip(block.Text, len(block.Text)/2)
		c.Content = &block
	case 2:
		c.NewText = clip(c.NewText, len(c.NewText)/2)
	case 3:
		old := clip(*c.OldText, len(*c.OldText)/2)
		c.OldText = &old
	}
	out[longest] = c
	return out
}

// clip cuts s to at most n bytes on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
