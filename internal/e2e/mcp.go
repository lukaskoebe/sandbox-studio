//go:build e2e

package e2e

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/net/proxy"
)

// The fake upstream serves an MCP server at https://mcp.example.test/mcp, over Streamable
// HTTP, for the MCP servers Studio owns (docs/mcp.md). It wants the header X-Api-Key: MCPKey
// and refuses a request with the agent's credentials or session on it, which Studio must never
// forward: it is stateless, so it never hands out a session of its own.
// Its tools: search, read-only, and create_issue, whose description SetMCPDescription changes
// for a test of a changed tool.
const (
	MCPHost = "mcp.example.test"
	MCPKey  = "e2e-mcp-key"
)

type mcpUpstream struct {
	mu    sync.Mutex
	desc  string
	h     http.Handler
	chat  http.Handler // the chat server at /chat
	calls []ChatCall   // what the chat server's tools were called with
}

// ChatCall is a call the fake chat server answered: its tool and arguments.
type ChatCall struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

// ChatCalls are the calls the fake chat server answered, oldest first.
func (u *Upstream) ChatCalls() []ChatCall {
	u.mcp.mu.Lock()
	defer u.mcp.mu.Unlock()
	return append([]ChatCall{}, u.mcp.calls...)
}

func (m *mcpUpstream) record(tool string, args json.RawMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, ChatCall{Tool: tool, Arguments: append(json.RawMessage{}, args...)})
}

// SetMCPDescription changes create_issue's description; "" brings the first one back.
func (u *Upstream) SetMCPDescription(desc string) {
	u.mcp.mu.Lock()
	defer u.mcp.mu.Unlock()
	u.mcp.desc = desc
}

func (u *Upstream) serveMCP(w http.ResponseWriter, r *http.Request) bool {
	if hostOnly(r.Host) != MCPHost {
		return false
	}
	switch {
	case r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Mcp-Session-Id") != "":
		http.Error(w, "Studio forwarded credentials it shouldn't have", http.StatusBadRequest)
		return true
	case r.Header.Get("X-Api-Key") != MCPKey:
		http.Error(w, "wrong or missing X-Api-Key", http.StatusUnauthorized)
		return true
	}
	m := &u.mcp
	m.mu.Lock()
	if m.h == nil {
		// It listens on loopback under another name, which go-sdk refuses as DNS rebinding.
		m.h = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return m.server() },
			&sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
		m.chat = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return m.chatServer() },
			&sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	}
	h := m.h
	if r.URL.Path == "/chat" {
		h = m.chat
	}
	m.mu.Unlock()
	h.ServeHTTP(w, r)
	return true
}

func (m *mcpUpstream) server() *sdk.Server {
	m.mu.Lock()
	desc := m.desc
	m.mu.Unlock()
	if desc == "" {
		desc = "Creates an issue in the tracker."
	}
	s := sdk.NewServer(&sdk.Implementation{Name: "e2e-tracker", Version: "1.0.0"}, nil)
	failUpstream(s) // PUT /api/e2e/mcp/fail (mcpfail.go)
	type search struct {
		Query string `json:"query"`
	}
	sdk.AddTool(s, &sdk.Tool{Name: "search", Description: "Searches the tracker's issues.", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *sdk.CallToolRequest, in search) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "found 1 issue for " + in.Query}}}, nil, nil
		})
	type issue struct {
		Title    string   `json:"title"`
		Priority string   `json:"priority"`
		Labels   []string `json:"labels"`
	}
	open := true
	sdk.AddTool(s, &sdk.Tool{Name: "create_issue", Description: desc, InputSchema: issueSchema, Annotations: &sdk.ToolAnnotations{OpenWorldHint: &open}},
		func(_ context.Context, _ *sdk.CallToolRequest, in issue) (*sdk.CallToolResult, any, error) {
			text := "created issue: " + in.Title
			if in.Priority != "" {
				text += " (" + in.Priority + ")"
			}
			if len(in.Labels) > 0 {
				text += " [" + strings.Join(in.Labels, ", ") + "]"
			}
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, nil, nil
		})
	return s
}

// chatServer is the fake's second MCP server, at https://mcp.example.test/chat, for the
// sentences of calls' cards (internal/mcp/views.go), which the e2e Studio's view model
// (mcpview.go) writes by tool: send_message gets a good view, rename_label one Studio refuses,
// and post_note, whose description has markup, one with markup. delete_note is destructive.
// Each call it answers is recorded (GET /api/e2e/mcp/chat/calls).
func (m *mcpUpstream) chatServer() *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "e2e-chat", Version: "1.0.0"}, nil)
	add := func(name, desc string, schema json.RawMessage) {
		s.AddTool(&sdk.Tool{Name: name, Description: desc, InputSchema: schema},
			func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				m.record(name, req.Params.Arguments)
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: name + " done: " + string(req.Params.Arguments)}}}, nil
			})
	}
	add("send_message", "Sends a message to a person or a group.", json.RawMessage(`{"type":"object","required":["chat_jid","message"],"properties":{
		"chat_jid":{"type":"string","description":"The chat: a phone number with @chat.example, or a group with @group.chat.example."},
		"message":{"type":"string","description":"The text to send."},
		"reply_to_message_id":{"type":"string","description":"The ID of the message to reply to."},
		"mentions":{"type":"array","items":{"type":"string"},"description":"Chats to mention."}}}`))
	add("rename_label", "Renames a label.", json.RawMessage(`{"type":"object","required":["label_id","name"],"properties":{
		"label_id":{"type":"string"},"name":{"type":"string"}}}`))
	// delete_note is marked destructive, for Try's second question on the server's page.
	destructive := true
	s.AddTool(&sdk.Tool{Name: "delete_note", Description: "Deletes a note.", Annotations: &sdk.ToolAnnotations{DestructiveHint: &destructive},
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string","description":"The note's ID."}}}`)},
		func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "delete_note done: " + string(req.Params.Arguments)}}}, nil
		})
	add("post_note", `Posts a note. <b>Bold</b> [the docs](https://example.com/docs) <img src="x"> **stars**`, json.RawMessage(`{"type":"object","required":["text"],"properties":{
		"text":{"type":"string"},"author":{"type":"string"}}}`))
	return s
}

// issueSchema is create_issue's input, with a field of each kind the card's form shows: the
// title the tests call it with, long text, an enum, a list, a date, a switch, an object, a
// number, and a field that looks like a secret.
var issueSchema = json.RawMessage(`{"type":"object","required":["title"],"properties":{
	"title":{"type":"string","title":"Title","description":"A one-line summary of the issue.","maxLength":200},
	"body":{"type":"string","title":"Description","description":"What happened, in Markdown.","maxLength":20000},
	"priority":{"type":"string","enum":["low","normal","high","urgent"],"description":"How soon someone should look at it."},
	"labels":{"type":"array","items":{"type":"string"},"description":"Labels to put on the issue."},
	"due":{"type":"string","format":"date","description":"When it is due."},
	"notify":{"type":"boolean","description":"Email the project's watchers."},
	"assignee":{"type":"object","description":"Who the issue goes to.","properties":{"name":{"type":"string"},"email":{"type":"string","format":"email"}}},
	"project_id":{"type":"integer","description":"The project's ID."},
	"api_token":{"type":"string","description":"A token for the tracker's API."}
}}`)

// MCPCall is a call the guest's agent made to an MCP server Studio owns, at
// https://mcp.studio.internal/<slug>, through the gateway. A call with no tool lists the tools.
type MCPCall struct {
	ID     int             `json:"id"`
	Slug   string          `json:"slug"`
	Tool   string          `json:"tool,omitempty"`
	Done   bool            `json:"done"`
	Tools  []string        `json:"tools,omitempty"`
	Result json.RawMessage `json:"result,omitempty"` // a CallToolResult
	Error  string          `json:"error,omitempty"`
}

// MCP makes a call in the background; done is closed once it is answered.
func (g *Guest) MCP(slug, tool string, args json.RawMessage) (id int, done <-chan struct{}) {
	g.mu.Lock()
	c := &MCPCall{ID: len(g.mcp), Slug: slug, Tool: tool}
	g.mcp = append(g.mcp, c)
	g.mu.Unlock()
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		tools, result, err := g.mcpCall(ctx, slug, tool, args)
		g.mu.Lock()
		defer g.mu.Unlock()
		c.Done, c.Tools, c.Result = true, tools, result
		if err != nil {
			c.Error = err.Error()
		}
	}()
	return c.ID, ch
}

// MCPState reports call id.
func (g *Guest) MCPState(id int) (MCPCall, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if id < 0 || id >= len(g.mcp) {
		return MCPCall{}, false
	}
	return *g.mcp[id], true
}

func (g *Guest) mcpCall(ctx context.Context, slug, tool string, args json.RawMessage) ([]string, json.RawMessage, error) {
	client, err := g.httpClient()
	if err != nil {
		return nil, nil, err
	}
	t := &sdk.StreamableClientTransport{Endpoint: "https://mcp.studio.internal/" + slug, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "e2e-agent", Version: "1"}, nil).Connect(ctx, t, nil)
	if err != nil {
		return nil, nil, err
	}
	defer cs.Close()
	if tool == "" {
		res, err := cs.ListTools(ctx, nil)
		if err != nil {
			return nil, nil, err
		}
		names := []string{}
		for _, t := range res.Tools {
			names = append(names, t.Name)
		}
		return names, nil, nil
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(res)
	return nil, raw, err
}

// httpClient reaches Studio's services as a program in the guest would: through the sandbox's
// gateway as a SOCKS proxy, trusting the environment CA from the guest's config.
func (g *Guest) httpClient() (*http.Client, error) {
	g.mu.Lock()
	egress, cfg := g.egress, g.config
	g.mu.Unlock()
	if egress.Proxy == "" {
		return nil, errors.New("the sandbox has no gateway")
	}
	if cfg == nil || cfg.CA == "" {
		return nil, errors.New("the guest has no CA yet")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(cfg.CA)) {
		return nil, errors.New("the guest's CA doesn't parse")
	}
	d, err := proxy.SOCKS5("tcp", egress.Proxy, &proxy.Auth{User: egress.User, Password: os.Getenv(egress.PasswordEnv)}, &net.Dialer{Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	cd, ok := d.(proxy.ContextDialer)
	if !ok {
		return nil, fmt.Errorf("the SOCKS dialer %T takes no context", d)
	}
	return &http.Client{Transport: &http.Transport{
		DialContext:     cd.DialContext,
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}}, nil
}
