package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// mcpUpstream is an MCP server that wants X-Api-Key: key, with a read-only tool and one
// that changes things.
func mcpUpstream(t *testing.T) (*httptest.Server, func(desc string)) {
	var mu sync.Mutex
	desc := "Creates an issue."
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		s := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
		schema := json.RawMessage(`{"type":"object"}`)
		ok := func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}}, nil
		}
		mu.Lock()
		d := desc
		mu.Unlock()
		s.AddTool(&sdk.Tool{Name: "search", InputSchema: schema, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}, ok)
		s.AddTool(&sdk.Tool{Name: "create_issue", Description: d, InputSchema: schema}, ok)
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
	return srv, func(d string) {
		mu.Lock()
		desc = d
		mu.Unlock()
	}
}

func TestMCPServers(t *testing.T) {
	h, s := newTestServer(t)
	up, setDesc := mcpUpstream(t)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, HTTPClient: up.Client()}
	t.Cleanup(s.MCP.Close)
	env, err := s.Store.CreateEnvironment(context.Background(), "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID
	custom := fmt.Sprintf(`{"mcpServers":{"Issue Tracker":{"type":"http","url":%q,"headers":{"X-Api-Key":"${TRACKER_KEY}"}}}}`, up.URL+"/mcp")
	quoted, _ := json.Marshal(custom)

	rec := do(h, "POST", base+"/mcp/parse", `{"json":`+string(quoted)+`}`)
	var parsed MCPParsed
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil || rec.Code != 200 || parsed.Slug != "issue-tracker" ||
		len(parsed.Remotes) != 1 || len(parsed.Remotes[0].Fields) != 1 || !parsed.Remotes[0].Fields[0].Secret {
		t.Fatalf("parse: %d %s", rec.Code, rec.Body)
	}

	// A wrong key: Studio connects first, and stores nothing.
	rec = do(h, "POST", base+"/mcp", `{"json":`+string(quoted)+`,"values":{"TRACKER_KEY":"wrong"}}`)
	if rec.Code != http.StatusUnprocessableEntity || strings.Contains(rec.Body.String(), "wrong") {
		t.Fatalf("a wrong key: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", base+"/mcp", `{"json":`+string(quoted)+`,"values":{"TRACKER_KEY":"key-1234"}}`)
	var v MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if v.Endpoint != "https://mcp.studio.internal/issue-tracker" || !v.AssignAll || v.Tools.Allow != 1 || v.Tools.Review != 1 ||
		len(v.Fields) != 1 || v.Fields[0].SecretID == "" || strings.Contains(rec.Body.String(), "key-1234") {
		t.Fatalf("created %s", rec.Body)
	}
	// The key is a studio-only secret, which can't be deleted while the server uses it.
	sec, err := s.Store.SecretByID(context.Background(), env.ID, v.Fields[0].SecretID)
	if err != nil || !sec.StudioOnly || sec.Name != "MCP_ISSUE_TRACKER_TRACKER_KEY" {
		t.Fatalf("secret %+v, %v", sec, err)
	}
	if rec := do(h, "DELETE", base+"/secrets/"+sec.ID, ""); rec.Code != http.StatusConflict {
		t.Fatalf("deleting the key: %d %s", rec.Code, rec.Body)
	}
	// The same server again is a second instance, with the next free name and a key of its own;
	// a name given that the first has is refused.
	if rec := do(h, "POST", base+"/mcp", `{"json":`+string(quoted)+`,"slug":"issue-tracker","values":{"TRACKER_KEY":"key-1234"}}`); rec.Code != http.StatusConflict {
		t.Fatalf("a taken name: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", base+"/mcp/parse", `{"json":`+string(quoted)+`}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"slug":"issue-tracker-2"`) || !strings.Contains(rec.Body.String(), `"title":"Issue Tracker (2)"`) {
		t.Fatalf("parsed again: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", base+"/mcp", `{"json":`+string(quoted)+`,"values":{"TRACKER_KEY":"key-1234"}}`)
	var second MCPServerView
	if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &second) != nil || second.Slug != "issue-tracker-2" || second.Title != "Issue Tracker (2)" ||
		len(second.Fields) != 1 || second.Fields[0].SecretID == v.Fields[0].SecretID {
		t.Fatalf("a second instance: %d %s", rec.Code, rec.Body)
	}
	if sec, err := s.Store.SecretByID(context.Background(), env.ID, second.Fields[0].SecretID); err != nil || sec.Name != "MCP_ISSUE_TRACKER_2_TRACKER_KEY" {
		t.Fatalf("the second's secret %+v, %v", sec, err)
	}
	if rec := do(h, "DELETE", base+"/mcp/"+second.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("deleting the second: %d %s", rec.Code, rec.Body)
	}

	rec = do(h, "PATCH", base+"/mcp/"+v.ID+"/tools/create_issue", `{"policy":"allow"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"policy":"allow"`) {
		t.Fatalf("policy: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base+"/mcp/"+v.ID+"/assignments", `{"all":false,"sandboxIds":["nope"]}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("assigning an unknown computer: %d %s", rec.Code, rec.Body)
	}

	// A changed tool: back at review, and a card with before and after.
	setDesc("Creates an issue, and closes all others.")
	rec = do(h, "POST", base+"/mcp/"+v.ID+"/test", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"changed":true`) {
		t.Fatalf("test: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "GET", base+"/approvals?status=pending", "")
	var approvals []ApprovalView
	if err := json.Unmarshal(rec.Body.Bytes(), &approvals); err != nil || len(approvals) != 1 || approvals[0].MCPTools == nil ||
		len(approvals[0].MCPTools.Changed) != 1 || !strings.Contains(string(approvals[0].MCPTools.Changed[0].Before), "Creates an issue.") {
		t.Fatalf("approvals: %s", rec.Body)
	}
	rec = do(h, "GET", base+"/mcp/"+v.ID+"/tools", "")
	var tools []store.MCPTool
	_ = json.Unmarshal(rec.Body.Bytes(), &tools)
	for _, tool := range tools {
		if tool.Name == "create_issue" && (tool.Policy != store.MCPReview || tool.State != store.MCPToolChanged) {
			t.Fatalf("changed tool %+v", tool)
		}
	}

	// A new key replaces the secret's value, after Studio tried it.
	if rec := do(h, "PATCH", base+"/mcp/"+v.ID, `{"values":{"TRACKER_KEY":"bad"}}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a bad new key: %d %s", rec.Code, rec.Body)
	}
	// A remote server has no companion programs.
	rec = do(h, "GET", base+"/mcp/"+v.ID, "")
	if !strings.Contains(rec.Body.String(), `"companions":[]`) || !strings.Contains(rec.Body.String(), `"companionStates":[]`) {
		t.Fatalf("companions in the view: %s", rec.Body)
	}
	if rec := do(h, "PATCH", base+"/mcp/"+v.ID, `{"companions":[{"name":"daemon","program":"daemon"}]}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a remote server's companion: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/mcp/"+v.ID+"/companions/daemon/restart", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("restarting no companion: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", base+"/mcp/"+v.ID+"/companions/daemon/log", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("no companion's log: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "PATCH", base+"/mcp/"+v.ID, `{"title":"Tracker","off":true}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"off"`) {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}

	if rec := do(h, "DELETE", base+"/mcp/"+v.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if _, err := s.Store.SecretByID(context.Background(), env.ID, sec.ID); err == nil {
		t.Fatal("the server's secret outlived it")
	}
}

// A stdio entry parses into a package with the exact commands Studio will run, and its literal
// env values are never echoed. A Studio without broker VMs refuses to set one up.
func TestMCPPackageParse(t *testing.T) {
	h, s := newTestServer(t)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log}
	t.Cleanup(s.MCP.Close)
	env, err := s.Store.CreateEnvironment(context.Background(), "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID
	quoted, _ := json.Marshal(`{"mcpServers":{"tracker":{"command":"npx","args":["-y","@acme/tracker@1.4.2","--project","${PROJECT}"],"env":{"TRACKER_TOKEN":"tok-literal-99","LOG_LEVEL":"debug"}}}}`)
	rec := do(h, "POST", base+"/mcp/parse", `{"json":`+string(quoted)+`}`)
	var parsed MCPParsed
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil || rec.Code != 200 || len(parsed.Remotes) != 0 || len(parsed.Packages) != 1 {
		t.Fatalf("parse: %d %s", rec.Code, rec.Body)
	}
	p := parsed.Packages[0]
	if p.Registry != "npm" || p.Package != "@acme/tracker" || p.Version != "1.4.2" || p.Command == nil || len(p.Given) != 1 || p.Given[0] != "TRACKER_TOKEN" {
		t.Fatalf("package %+v", p)
	}
	if p.Command.Run != "/opt/mcp/tracker/node_modules/.bin/tracker --project '{PROJECT}'" || p.Command.Env["TRACKER_TOKEN"] != "****" || p.Command.Env["LOG_LEVEL"] != "debug" || len(p.Fields) != 2 ||
		!strings.HasPrefix(p.Command.Install[0], "npm install --prefix /opt/mcp/tracker ") || strings.Contains(rec.Body.String(), "tok-literal-99") {
		t.Fatalf("command %s", rec.Body)
	}
	rec = do(h, "POST", base+"/mcp/parse", `{"json":"{\"mcpServers\":{\"x\":{\"command\":\"npx\",\"args\":[\"-y\",\"@acme/tracker\"]}}}"}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "@acme/tracker@1.2.3") {
		t.Fatalf("an unpinned package: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", base+"/mcp", `{"json":`+string(quoted)+`,"values":{"PROJECT":"core"}}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "no broker VMs") {
		t.Fatalf("create without brokers: %d %s", rec.Code, rec.Body)
	}
}
