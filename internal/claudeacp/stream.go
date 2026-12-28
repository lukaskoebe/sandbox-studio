package claudeacp

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
)

// The stream-json mapping. Claude Code prints one JSON message per line: system (init and
// compact_boundary), stream_event (the raw API events, with --include-partial-messages),
// assistant (one message per completed content block, all with the API message's id), user
// (tool results) and result (the end of a turn). Text and thinking stream as deltas and
// become chunks; the complete messages repeat them, so they are only shown where they didn't
// stream. A tool call is shown pending as its tool_use block starts, as the model may take a
// while to write its input, and named as soon as the input written so far says what it does
// (partialInput); the complete block gives it its title and input, and its tool_result
// completes it. TodoWrite is shown as the plan instead of a tool call.
// Messages of subagents aren't shown.

// streamMessage is one line of Claude Code's stream-json output. Fields that vary by message
// type are kept raw and decoded where they are read, so a line is only dropped for its JSON.
type streamMessage struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	ParentToolUseID *string         `json:"parent_tool_use_id"`
	Message         json.RawMessage `json:"message"`
	Event           json.RawMessage `json:"event"`
	IsError         bool            `json:"is_error"`
	Result          json.RawMessage `json:"result"`
	Errors          json.RawMessage `json:"errors"`
	StopReason      string          `json:"stop_reason"`
	Usage           json.RawMessage `json:"usage"`
	TotalCostUSD    *float64        `json:"total_cost_usd"`
	// ModelUsage is a result's tally by model, with each model's context window.
	ModelUsage map[string]struct {
		ContextWindow int64 `json:"contextWindow"`
	} `json:"modelUsage"`
	// UserMessageUUID and UserMessageUUIDs name the user messages a result answers, by the
	// uuids they were sent with: the last, and all of them.
	UserMessageUUID  string   `json:"user_message_uuid"`
	UserMessageUUIDs []string `json:"user_message_uuids"`
	// CompactMetadata is a compact_boundary's: the tokens the summary left in the context.
	CompactMetadata *struct {
		PostTokens *int64 `json:"post_tokens"`
	} `json:"compact_metadata"`
	MCPServers []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"mcp_servers"`
	// Tasks are a background_tasks_changed's: every background task that runs.
	Tasks []backgroundTask `json:"tasks"`
	// TaskID, ToolUseID and Prompt are a task_started's: the task, the call that started it and
	// what a subagent was asked.
	TaskID    string `json:"task_id"`
	ToolUseID string `json:"tool_use_id"`
	Prompt    string `json:"prompt"`
	// Response is a control_response's answer.
	Response json.RawMessage `json:"response"`
}

// answered are the uuids of the user messages a result answers.
func (m streamMessage) answered() []string {
	if len(m.UserMessageUUIDs) > 0 {
		return m.UserMessageUUIDs
	}
	if m.UserMessageUUID != "" {
		return []string{m.UserMessageUUID}
	}
	return nil
}

// contentBlock is a block of an API message, of an assistant or a user message.
type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// mapper turns the messages of one Claude Code process into session updates. It remembers
// what it showed: text that streamed isn't shown again from the complete message, and a
// tool result completes only a tool call that was shown.
type mapper struct {
	message  string            // the API message the stream events belong to
	streamed map[string]bool   // "<message id>/text" and "<message id>/thinking" that streamed
	tools    map[string]bool   // the tool calls shown
	started  map[string]bool   // the tool calls shown as their block started, still without input
	writing  map[int]*writing  // the tool calls whose input streams, by their block's index
	runs     map[string]string // the commands of the latest calls, by the call (note)
}

// writing is a tool call whose input the model writes, until it has a title that says something.
type writing struct {
	id, name string
	input    strings.Builder
}

// maxPartial bounds how much of an input is looked at for a title before it is complete.
const maxPartial = 8 << 10

func newMapper() *mapper {
	return &mapper{streamed: map[string]bool{}, tools: map[string]bool{}, started: map[string]bool{}, writing: map[int]*writing{}, runs: map[string]string{}}
}

// stream maps one raw API stream event.
func (m *mapper) stream(event json.RawMessage) []acp.SessionUpdate {
	var e struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			PartialJSON string `json:"partial_json"`
		} `json:"delta"`
		ContentBlock contentBlock `json:"content_block"`
	}
	if json.Unmarshal(event, &e) != nil {
		return nil
	}
	b := e.ContentBlock
	switch {
	case e.Type == "message_start":
		m.message = e.Message.ID
		clear(m.writing)
	case e.Type == "content_block_start" && b.Type == "tool_use" && b.ID != "" && b.Name != "TodoWrite" && !m.tools[b.ID]:
		m.tools[b.ID], m.started[b.ID] = true, true
		m.writing[e.Index] = &writing{id: b.ID, name: b.Name}
		title, kind, _ := toolCall(b.Name, nil)
		return []acp.SessionUpdate{{Kind: acp.UpdateToolCall, ToolCallID: b.ID, Title: &title, ToolKind: kind, Status: "pending"}}
	case e.Type == "content_block_delta" && e.Delta.Type == "input_json_delta":
		return m.write(e.Index, e.Delta.PartialJSON)
	case e.Type == "content_block_stop":
		delete(m.writing, e.Index)
	case e.Type == "content_block_delta" && e.Delta.Type == "text_delta" && e.Delta.Text != "":
		m.streamed[m.message+"/text"] = true
		return []acp.SessionUpdate{chunk(acp.UpdateAgentMessageChunk, e.Delta.Text)}
	case e.Type == "content_block_delta" && e.Delta.Type == "thinking_delta" && e.Delta.Thinking != "":
		m.streamed[m.message+"/thinking"] = true
		return []acp.SessionUpdate{chunk(acp.UpdateAgentThoughtChunk, e.Delta.Thinking)}
	}
	return nil
}

// write adds to the input of the tool call at index, and names the call once that says what it does.
func (m *mapper) write(index int, partial string) []acp.SessionUpdate {
	w := m.writing[index]
	if w == nil {
		return nil
	}
	w.input.WriteString(partial)
	// A field or a first line ends with one of these.
	if !strings.ContainsAny(partial, `"\\`) {
		return nil
	}
	bare, _, _ := toolCall(w.name, nil)
	title, _, locations := toolCall(w.name, partialInput(w.input.String()))
	if title == bare {
		if w.input.Len() > maxPartial {
			delete(m.writing, index)
		}
		return nil
	}
	delete(m.writing, index)
	return []acp.SessionUpdate{{Kind: acp.UpdateToolCallUpdate, ToolCallID: w.id, Title: &title, Locations: locations}}
}

// partialInput is what a tool's input, a JSON object cut off anywhere, says so far: its complete
// fields and, of a text still being written, the lines before the last.
func partialInput(s string) json.RawMessage {
	out := map[string]json.RawMessage{}
	dec := json.NewDecoder(strings.NewReader(s))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	for {
		t, err := dec.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			break
		}
		rest := s[dec.InputOffset():]
		var v json.RawMessage
		if dec.Decode(&v) == nil {
			out[key] = v
			continue
		}
		if i := strings.IndexByte(rest, '"'); i >= 0 && strings.Trim(rest[:i], ": \t\r\n") == "" {
			if lines, ok := wholeLines(rest[i:]); ok {
				out[key] = lines
			}
		}
		break
	}
	b, _ := json.Marshal(out)
	return b
}

// wholeLines is the JSON string that starts s, cut before its last line break. It is false for
// one without a break after some text.
func wholeLines(s string) (json.RawMessage, bool) {
	end := 0
	for i := 1; i+1 < len(s); i++ {
		if s[i] != '\\' {
			continue
		}
		if s[i+1] == 'n' {
			end = i
		}
		i++
	}
	if end == 0 {
		return nil, false
	}
	var text string
	raw := s[:end] + `"`
	if json.Unmarshal([]byte(raw), &text) != nil || strings.TrimSpace(text) == "" {
		return nil, false
	}
	return json.RawMessage(raw), true
}

// note keeps the commands a message runs, for the tasks they become (session.taskStarted).
func (m *mapper) note(raw json.RawMessage) {
	var msg struct {
		Content []contentBlock `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	for _, b := range msg.Content {
		var in struct {
			Command string `json:"command"`
		}
		if b.Type == "tool_use" && json.Unmarshal(b.Input, &in) == nil && in.Command != "" {
			if len(m.runs) >= maxRuns {
				clear(m.runs)
			}
			m.runs[b.ID] = clip(in.Command, 2000)
		}
	}
}

// maxRuns bounds the commands kept for the tasks that start right after them.
const maxRuns = 200

// assistant maps a complete message, which holds one content block.
func (m *mapper) assistant(raw json.RawMessage) []acp.SessionUpdate {
	var msg struct {
		ID      string         `json:"id"`
		Content []contentBlock `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return nil
	}
	m.note(raw)
	var out []acp.SessionUpdate
	for _, b := range msg.Content {
		switch b.Type {
		case "text":
			if b.Text != "" && !m.streamed[msg.ID+"/text"] {
				out = append(out, chunk(acp.UpdateAgentMessageChunk, b.Text))
			}
		case "thinking":
			if b.Thinking != "" && !m.streamed[msg.ID+"/thinking"] {
				out = append(out, chunk(acp.UpdateAgentThoughtChunk, b.Thinking))
			}
		case "tool_use":
			if b.Name == "TodoWrite" {
				out = append(out, planUpdate(b.Input))
			} else if !m.tools[b.ID] || m.started[b.ID] {
				kindOf := acp.UpdateToolCall
				if m.started[b.ID] {
					kindOf = acp.UpdateToolCallUpdate
				}
				m.tools[b.ID] = true
				delete(m.started, b.ID)
				title, kind, locations := toolCall(b.Name, b.Input)
				// Claude Code runs a call once it is in a message; one that needs the user
				// asks through the prompt tool, which shows as its own card.
				out = append(out, acp.SessionUpdate{Kind: kindOf, ToolCallID: b.ID, Title: &title,
					ToolKind: kind, Status: "in_progress", Locations: locations, RawInput: b.Input})
			}
		}
	}
	return out
}

// user maps the tool results of a user message. A prompt sent as a string has none.
func (m *mapper) user(raw json.RawMessage) []acp.SessionUpdate {
	var msg struct {
		Content []contentBlock `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return nil
	}
	var out []acp.SessionUpdate
	for _, b := range msg.Content {
		if b.Type != "tool_result" || !m.tools[b.ToolUseID] {
			continue
		}
		status := "completed"
		if b.IsError {
			status = "failed"
		}
		u := acp.SessionUpdate{Kind: acp.UpdateToolCallUpdate, ToolCallID: b.ToolUseID, Status: status}
		if text := resultText(b.Content); text != "" {
			u.Content, _ = json.Marshal([]acp.ToolCallContent{{Type: "content", Content: &acp.ContentBlock{Type: "text", Text: text}}})
		}
		out = append(out, u)
	}
	return out
}

// resultText is a tool result's text: a string, or the text blocks of a list.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// chunk is a text update of kind.
func chunk(kind, text string) acp.SessionUpdate {
	b, _ := json.Marshal(acp.ContentBlock{Type: "text", Text: text})
	return acp.SessionUpdate{Kind: kind, Content: b}
}

// planUpdate is the plan a TodoWrite call sets.
func planUpdate(input json.RawMessage) acp.SessionUpdate {
	var in struct {
		Todos []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	_ = json.Unmarshal(input, &in)
	entries := make([]acp.PlanEntry, 0, len(in.Todos))
	for _, t := range in.Todos {
		status := "pending"
		if t.Status == "in_progress" || t.Status == "completed" {
			status = t.Status
		}
		entries = append(entries, acp.PlanEntry{Content: t.Content, Priority: "medium", Status: status})
	}
	return acp.SessionUpdate{Kind: acp.UpdatePlan, Entries: entries}
}

// toolCall is a tool call's title, its ACP kind and the files it touches.
func toolCall(name string, input json.RawMessage) (title, kind string, locations []acp.ToolCallLocation) {
	var in struct {
		Command      string `json:"command"`
		Description  string `json:"description"`
		Prompt       string `json:"prompt"`
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Path         string `json:"path"`
		Pattern      string `json:"pattern"`
		URL          string `json:"url"`
		Query        string `json:"query"`
	}
	_ = json.Unmarshal(input, &in)
	path := firstNonEmpty(in.FilePath, in.NotebookPath, in.Path)
	if path != "" {
		locations = []acp.ToolCallLocation{{Path: path}}
	}
	switch name {
	case "Bash":
		return titled("Run", firstNonEmpty(in.Description, in.Command), "Run a command"), "execute", nil
	case "Read":
		return titled("Read", path, "Read a file"), "read", locations
	case "Edit", "MultiEdit", "NotebookEdit":
		return titled("Edit", path, "Edit a file"), "edit", locations
	case "Write":
		return titled("Write", path, "Write a file"), "edit", locations
	case "Glob", "Grep":
		return titled("Search", in.Pattern, "Search"), "search", locations
	case "WebFetch":
		return titled("Fetch", in.URL, "Fetch a page"), "fetch", nil
	case "WebSearch":
		return titled("Search the web for", in.Query, "Search the web"), "fetch", nil
	case "Task", "Agent":
		return titled("Agent:", firstNonEmpty(in.Description, in.Prompt), "Start a subagent"), "think", nil
	}
	return name, "other", locations
}

// titled is what a call does with arg, by its first line, or bare for a call that says nothing
// yet.
func titled(verb, arg, bare string) string {
	line, rest, _ := strings.Cut(strings.TrimSpace(arg), "\n")
	line = strings.TrimSpace(line)
	if line == "" {
		return bare
	}
	if short := clip(line, 200); short != line {
		line = short
	} else if strings.TrimSpace(rest) != "" {
		line += " …"
	}
	return verb + " " + line
}

// claudeContent turns a prompt's ACP content into the content of a Claude Code user message.
// Text stays text, images of the types the API takes are images, PDFs are documents, a
// mentioned file is named for the agent to read, and other embedded files are named in a
// text block that says they are not shown.
func claudeContent(blocks []acp.ContentBlock) ([]any, error) {
	out := make([]any, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			out = append(out, map[string]any{"type": "text", "text": b.Text})
		case "image":
			switch b.MimeType {
			case "image/png", "image/jpeg", "image/gif", "image/webp":
				out = append(out, map[string]any{"type": "image", "source": map[string]any{
					"type": "base64", "media_type": b.MimeType, "data": b.Data}})
			default:
				out = append(out, map[string]any{"type": "text", "text": fmt.Sprintf("An image (%s) isn't shown: only PNG, JPEG, GIF and WebP reach the agent.", b.MimeType)})
			}
		case "resource_link":
			// A file the user mentions; Claude Code reads it with its own tools.
			out = append(out, map[string]any{"type": "text", "text": "Mentioned file: " + linkedFile(b.URI)})
		case "resource":
			var r struct {
				URI      string  `json:"uri"`
				MimeType string  `json:"mimeType"`
				Text     *string `json:"text"`
				Blob     string  `json:"blob"`
			}
			if err := json.Unmarshal(b.Resource, &r); err != nil {
				return nil, fmt.Errorf("invalid attachment: %w", err)
			}
			switch {
			case r.Text != nil:
				out = append(out, map[string]any{"type": "text", "text": "Attached file " + r.URI + ":\n\n" + *r.Text})
			case r.Blob != "" && r.MimeType == "application/pdf":
				out = append(out, map[string]any{"type": "document", "source": map[string]any{
					"type": "base64", "media_type": "application/pdf", "data": r.Blob}})
			default:
				out = append(out, map[string]any{"type": "text", "text": "Attached file " + r.URI + " (" + r.MimeType + ") isn't shown: only text and PDF files reach the agent."})
			}
		}
	}
	return out, nil
}

// linkedFile is a resource link's file as the agent reads it: the path, and the lines a
// #L20-L28 fragment names (the ?start=20&end=28 query says the same).
func linkedFile(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return uri
	}
	from, to, _ := strings.Cut(strings.TrimPrefix(u.Fragment, "L"), "-L")
	switch {
	case to != "":
		return fmt.Sprintf("%s, lines %s to %s", u.Path, from, to)
	case from != "":
		return fmt.Sprintf("%s, line %s", u.Path, from)
	}
	return u.Path
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// clip shortens s to at most n bytes, at a character boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n] + "..."
}
