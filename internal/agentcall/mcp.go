package agentcall

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// The MCP server is the minimal subset of the Model Context Protocol the harnesses use:
// newline-delimited JSON-RPC 2.0 over stdio with initialize, ping, tools/list and
// tools/call. Notifications are ignored. Every tool call goes to Studio, which decides
// what the sandbox's teammate may read and write.

// mcpVersions are the protocol revisions the server speaks; it answers with the client's
// if listed, else the newest.
var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// mcpToolTimeout bounds one tool call.
const mcpToolTimeout = 60 * time.Second

// mcpInstructions says what isn't a tool here. When to use the tools is in the instructions
// file every harness reads (internal/harness), and said once there.
var mcpInstructions = "More of Studio is the `studio` shell command, not tools here: pull requests and pushes, " +
	"reminders, soul proposals and the browser. `studio --help` lists them; `studio browser --help` explains the browser."

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Tool is an MCP tool definition.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func obj(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string, extra ...any) map[string]any {
	m := map[string]any{"type": "string", "description": desc}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i].(string)] = extra[i+1]
	}
	return m
}

var kinds = []string{"preference", "decision", "fact", "procedure", "event"}

// Tools are the tools MCP lists, the memory and task tools here and others' init; their
// arguments go to Studio unchanged. A description says what the tool does: when to use it is in
// the instructions file, which says it once for every harness.
var Tools = []Tool{
	{agentproto.MethodMemorySearch, "Search your memory and the shared memory (facts and pages), ranked by relevance; each hit says why it matched.",
		obj([]string{"query"}, map[string]any{
			"query": str("What to look for, in words", "maxLength", 2000),
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "description": "Default 8"},
		})},
	{agentproto.MethodMemoryGet, "Read one fact by ID, or one page with its timeline by ID or slug.",
		obj(nil, map[string]any{
			"id":   str("A fact or page ID from a search hit"),
			"slug": str("A page slug, e.g. project/github.com/acme/api"),
		})},
	{agentproto.MethodRemember, "Save a fact to your own memory right away.",
		obj([]string{"text", "kind"}, map[string]any{
			"text":     str("One self-contained claim", "maxLength", 2000),
			"kind":     str("What sort of fact", "enum", kinds),
			"entity":   str("What it is about, e.g. a repo, service or person"),
			"scope":    str("teammate (default) saves privately; shared proposes it for everyone and needs the user's approval", "enum", []string{"teammate", "shared"}),
			"source":   str("user: the user said so (kept as inferred until Studio finds it in the user's own words); verified: you ran it and it worked; inferred (default): your conclusion", "enum", []string{"user", "verified", "inferred"}),
			"evidence": str("A short quote or the command and its result", "maxLength", 500),
		})},
	{agentproto.MethodShare, "Propose a fact for shared memory, which every teammate reads. The user approves it first.",
		obj(nil, map[string]any{
			"fact_id": str("One of your facts to share"),
			"text":    str("Or a new claim to share", "maxLength", 2000),
			"kind":    str("With text: what sort of fact", "enum", kinds),
			"entity":  str("With text: what it is about"),
		})},
	{agentproto.MethodCorrect, "Replace one of your own facts with a corrected version; the old one is kept as superseded.",
		obj([]string{"fact_id", "text"}, map[string]any{
			"fact_id": str("The fact to correct"),
			"text":    str("The corrected claim", "maxLength", 2000),
		})},
	{agentproto.MethodForget, "Retract one of your own facts that turned out wrong.",
		obj([]string{"fact_id"}, map[string]any{
			"fact_id": str("The fact to retract"),
		})},
	{agentproto.MethodMemoryPage, "Write a page in your memory: its compiled truth on top (what holds now, as markdown) and a dated timeline below. Your own pages are written at once; a shared page, or new compiled truth for a page the user wrote, waits for the user's approval.",
		obj([]string{"slug"}, map[string]any{
			"slug":     str("Lowercase words joined by - and /, e.g. project/webshop, topic/deploys, procedure/release", "maxLength", 128),
			"title":    str("Default: the slug's last part; kept on an existing page", "maxLength", 200),
			"kind":     str("Default: the slug's first part, else topic", "enum", []string{"project", "topic", "person", "procedure"}),
			"compiled": str("The whole new compiled truth; it replaces the old one, so carry over what still holds", "maxLength", 8000),
			"timeline": str("A dated entry to append, e.g. what changed today", "maxLength", 2000),
			"scope":    str("teammate (default) for your own memory; shared proposes the page for everyone and needs the user's approval", "enum", []string{"teammate", "shared"}),
		})},
	{agentproto.MethodTasksList, "List your tasks: the ones not done, or all of them with include_done, each one's details cut short; with task_id, one task whole. A task the user scheduled shows its schedule and its next run. pickup says what starts work on the others by itself: your check-ins, or, with them off, nothing.",
		obj(nil, map[string]any{
			"include_done": map[string]any{"type": "boolean", "description": "Include the done tasks too; default false"},
			"task_id":      str("Only this task, with its whole details"),
		})},
	{agentproto.MethodTaskCreate, "Add a task to your own list. " +
		"With repeat, also propose a schedule for it, as task_schedule does: the task is made at once, and its runs wait for the user's approval. " +
		"Without, the answer's pickup says whether anything will start work on it by itself: your check-ins, or nothing.",
		obj([]string{"title"}, taskCreateProps())},
	{agentproto.MethodTaskUpdateStatus, "Set the status of one of your tasks. Done on a task that repeats on a schedule ends only the current run.",
		obj([]string{"task_id", "status"}, map[string]any{
			"task_id": str("A task ID from tasks_list"),
			"status":  str("open, in_progress or done", "enum", []string{"open", "in_progress", "done"}),
		})},
	{agentproto.MethodTaskAddNote, "Note what you did or found on one of your tasks, for its next run. Notes stay apart from the task's details (its brief).",
		obj([]string{"task_id", "note"}, map[string]any{
			"task_id": str("A task ID from tasks_list"),
			"note":    str("Markdown, up to 4 KiB; put a longer result in a file and note its path", "maxLength", 4096),
		})},
}

// ServeMCP answers MCP requests from in on out until in ends or ctx is done.
func ServeMCP(ctx context.Context, in io.Reader, out io.Writer, c Caller) error {
	br := bufio.NewReaderSize(in, 64<<10)
	var wmu sync.Mutex
	write := func(r rpcResponse) {
		r.JSONRPC = "2.0"
		if r.ID == nil {
			r.ID = json.RawMessage("null")
		}
		wmu.Lock()
		defer wmu.Unlock()
		_ = agentproto.WriteJSONLine(out, r) // a client that has gone also ends in, which ends the loop
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	for ctx.Err() == nil {
		var req rpcRequest
		err := agentproto.ReadJSONLineLimit(br, &req, agentproto.MaxCallLine)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if errors.Is(err, agentproto.ErrLineTooLong) {
			write(rpcResponse{Error: &rpcError{-32600, "request too large"}})
			continue
		}
		if err != nil {
			var syn *json.SyntaxError
			var typ *json.UnmarshalTypeError
			if errors.As(err, &syn) || errors.As(err, &typ) {
				write(rpcResponse{Error: &rpcError{-32700, "parse error"}})
				continue
			}
			return err
		}
		if req.ID == nil || string(req.ID) == "null" {
			continue // a notification
		}
		if req.Method == "tools/call" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				write(callTool(ctx, c, req))
			}()
			continue
		}
		write(handle(req))
	}
	return ctx.Err()
}

func handle(req rpcRequest) rpcResponse {
	r := rpcResponse{ID: req.ID}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := mcpVersions[0]
		if slices.Contains(mcpVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		r.Result = map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "studio", "version": version.Version},
			"instructions":    mcpInstructions,
		}
	case "ping":
		r.Result = map[string]any{}
	case "tools/list":
		r.Result = map[string]any{"tools": Tools}
	default:
		r.Error = &rpcError{-32601, "method not found: " + req.Method}
	}
	return r
}

func callTool(ctx context.Context, c Caller, req rpcRequest) rpcResponse {
	r := rpcResponse{ID: req.ID}
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		r.Error = &rpcError{-32602, "invalid params"}
		return r
	}
	if !slices.ContainsFunc(Tools, func(t Tool) bool { return t.Name == p.Name }) {
		r.Error = &rpcError{-32602, "unknown tool: " + p.Name}
		return r
	}
	args := p.Arguments
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	ctx, cancel := context.WithTimeout(ctx, mcpToolTimeout)
	defer cancel()
	var result json.RawMessage
	if err := c.Call(ctx, p.Name, args, &result); err != nil {
		r.Result = toolText(err.Error(), true)
		return r
	}
	r.Result = toolText(resultText(result), false)
	return r
}

// resultText is a tool's result as the agent reads it: a string as it is, JSON compact, in
// the order Studio wrote it, with <, > and & as themselves rather than \u003c and the like.
// The agent's context holds every result for the rest of the session: indenting a pull
// request's JSON added a fifth to it.
func resultText(result json.RawMessage) string {
	var s string
	if json.Unmarshal(result, &s) == nil {
		return s
	}
	var b bytes.Buffer
	if json.Compact(&b, result) != nil {
		return string(result)
	}
	return string(unescapeHTML(b.Bytes()))
}

// unescapeHTML turns the \u003c, \u003e and \u0026 Go's encoder writes for <, > and & back into
// the characters, which JSON allows as they are. It only looks at a backslash that starts an
// escape, so an escaped backslash followed by u003c stays as it is.
func unescapeHTML(js []byte) []byte {
	out := make([]byte, 0, len(js))
	inString := false
	for i := 0; i < len(js); i++ {
		c := js[i]
		switch {
		case c == '"':
			inString = !inString
		case c == '\\' && inString && i+1 < len(js):
			if i+5 < len(js) && js[i+1] == 'u' && js[i+2] == '0' && js[i+3] == '0' {
				switch strings.ToLower(string(js[i+4 : i+6])) {
				case "3c":
					out, i = append(out, '<'), i+5
					continue
				case "3e":
					out, i = append(out, '>'), i+5
					continue
				case "26":
					out, i = append(out, '&'), i+5
					continue
				}
			}
			out = append(out, c, js[i+1])
			i++
			continue
		}
		out = append(out, c)
	}
	return out
}

func toolText(text string, isError bool) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError}
}
