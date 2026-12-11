package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// tryUpstream is an MCP server that wants X-Api-Key: key-1234, with echo, which answers with
// its arguments, the key and a hidden character, and broken, which answers with an error.
func tryUpstream(t *testing.T) *httptest.Server {
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		s := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
		schema := json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)
		s.AddTool(&sdk.Tool{Name: "echo", InputSchema: schema}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			text := "args " + string(req.Params.Arguments) + " key key-1234 hid\u200bden"
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, nil
		})
		s.AddTool(&sdk.Tool{Name: "broken", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "no such issue"}}}, nil
		})
		return s
	}, &sdk.StreamableHTTPOptions{Stateless: true})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "key-1234" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return srv
}

// The user's own call of a tool runs whatever its policy, comes back cleaned and masked as an
// agent's does, and is logged as theirs.
func TestTryMCPTool(t *testing.T) {
	h, s := newTestServer(t)
	up := tryUpstream(t)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, HTTPClient: up.Client()}
	t.Cleanup(s.MCP.Close)
	env, err := s.Store.CreateEnvironment(context.Background(), "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID
	custom := fmt.Sprintf(`{"mcpServers":{"Tracker":{"type":"http","url":%q,"headers":{"X-Api-Key":"${TRACKER_KEY}"}}}}`, up.URL+"/mcp")
	quoted, _ := json.Marshal(custom)
	rec := do(h, "POST", base+"/mcp", `{"json":`+string(quoted)+`,"values":{"TRACKER_KEY":"key-1234"}}`)
	var v MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	// Off keeps agents from it, not the user.
	if rec := do(h, "PATCH", base+"/mcp/"+v.ID+"/tools/echo", `{"policy":"off"}`); rec.Code != 200 {
		t.Fatalf("policy: %d %s", rec.Code, rec.Body)
	}

	try := func(tool, body string) (int, mcp.TryResult, string) {
		rec := do(h, "POST", base+"/mcp/"+v.ID+"/tools/"+tool+"/try", body)
		var out mcp.TryResult
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}
	code, out, raw := try("echo", `{"arguments":{"q":"login"}}`)
	if code != 200 || !out.OK || out.Error != "" {
		t.Fatalf("echo: %d %s", code, raw)
	}
	var res sdk.CallToolResult
	if err := json.Unmarshal(out.Result, &res); err != nil || len(res.Content) != 1 {
		t.Fatalf("echo's result: %s, %v", out.Result, err)
	}
	text := res.Content[0].(*sdk.TextContent).Text
	if !strings.Contains(text, `"q":"login"`) || strings.Contains(text, "key-1234") || !strings.Contains(text, "key ********") ||
		strings.Contains(text, "\u200b") || out.Removed == "" || strings.Contains(raw, "sandbox-studio/source") {
		t.Fatalf("echo's result isn't cleaned as an agent's: %s", raw)
	}
	// No arguments are {}.
	if code, out, raw := try("echo", `{}`); code != 200 || !out.OK {
		t.Fatalf("no arguments: %d %s", code, raw)
	}
	// A tool's error result is an answer, not a failure of the route.
	if code, out, raw := try("broken", `{"arguments":{}}`); code != 200 || out.OK || !strings.Contains(string(out.Result), "no such issue") {
		t.Fatalf("broken: %d %s", code, raw)
	}
	if code, _, raw := try("nope", `{}`); code != http.StatusNotFound {
		t.Fatalf("an unknown tool: %d %s", code, raw)
	}
	if code, _, raw := try("echo", `{"arguments":[1]}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("arguments that aren't an object: %d %s", code, raw)
	}

	rec = do(h, "GET", base+"/mcp/"+v.ID+"/calls", "")
	var calls []store.MCPCall
	if err := json.Unmarshal(rec.Body.Bytes(), &calls); err != nil || len(calls) != 3 {
		t.Fatalf("calls: %s", rec.Body)
	}
	for _, c := range calls {
		if c.DecidedBy != mcp.DecidedByYou || c.SandboxID != "" {
			t.Fatalf("a call not logged as the user's: %+v", c)
		}
	}
	if calls[0].Tool != "broken" || calls[0].Status != "error" || calls[1].Status != "ok" {
		t.Fatalf("calls: %+v", calls)
	}

	// A server that is off takes no calls.
	if rec := do(h, "PATCH", base+"/mcp/"+v.ID, `{"off":true}`); rec.Code != 200 {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	if code, _, raw := try("echo", `{}`); code != http.StatusConflict {
		t.Fatalf("a server that is off: %d %s", code, raw)
	}
}
