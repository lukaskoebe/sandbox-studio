package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestMCPCatalog(t *testing.T) {
	h, s := newTestServer(t)
	up, _ := mcpUpstream(t)
	remote := fmt.Sprintf(`"remotes":[{"type":"streamable-http","url":%q,"headers":[{"name":"X-Api-Key","isRequired":true,"isSecret":true}]}]`, up.URL+"/mcp")
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry := `{"server":{"name":"test.example/acme-tracker","title":"Acme Tracker","version":"1.0.0",` + remote + `},` +
			`"_meta":{"io.modelcontextprotocol.registry/official":{"status":"active","isLatest":true}}}`
		switch {
		case r.URL.Path == "/v0.1/servers" && strings.Contains("test.example/acme-tracker", r.URL.Query().Get("search")):
			fmt.Fprintf(w, `{"servers":[%s],"metadata":{"count":1}}`, entry)
		case r.URL.Path == "/v0.1/servers":
			fmt.Fprint(w, `{"servers":[],"metadata":{"count":0}}`)
		case r.URL.EscapedPath() == "/v0.1/servers/test.example%2Facme-tracker/versions/latest":
			fmt.Fprint(w, entry)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(registry.Close)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, HTTPClient: up.Client(), ConnectHold: 10 * time.Millisecond,
		Registry: &mcp.Registry{BaseURL: registry.URL, HTTPClient: registry.Client()},
		ExtraTemplates: []mcp.Template{mcp.NewTemplate(mcp.Template{ID: "test-tracker", Title: "Test Tracker", Description: "The fake.",
			Docs: "https://example.test/docs", Key: "API key", KeyHelp: "Anywhere.",
			Server: json.RawMessage(`{"name":"test.example/test-tracker",` + remote + `}`)})}}
	t.Cleanup(s.MCP.Close)
	s.Integrations = append(s.Integrations, s.MCP)
	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID

	rec := do(h, "GET", "http://localhost:7878/api/mcp/templates", "")
	var templates []mcp.Template
	if err := json.Unmarshal(rec.Body.Bytes(), &templates); err != nil || rec.Code != 200 ||
		!slices.ContainsFunc(templates, func(t mcp.Template) bool { return t.ID == "github" && t.URL == "https://api.githubcopilot.com/mcp/" }) ||
		templates[len(templates)-1].ID != "test-tracker" {
		t.Fatalf("templates: %d %s", rec.Code, rec.Body)
	}

	// A template is set up as custom JSON is.
	rec = do(h, "POST", base+"/mcp/parse", `{"template":"test-tracker"}`)
	var parsed MCPParsed
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil || rec.Code != 200 || parsed.Slug != "test-tracker" ||
		len(parsed.Remotes) != 1 || parsed.Remotes[0].Fields[0].Name != "X-Api-Key" {
		t.Fatalf("parse a template: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", base+"/mcp", `{"template":"test-tracker","values":{"X-Api-Key":"key-1234"},"assignAll":false}`)
	var fromTemplate MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &fromTemplate); err != nil || rec.Code != http.StatusCreated || fromTemplate.Source != "template" {
		t.Fatalf("create from a template: %d %s", rec.Code, rec.Body)
	}
	for _, body := range []string{`{}`, `{"template":"test-tracker","json":"{}"}`, `{"template":"nothing"}`} {
		if rec := do(h, "POST", base+"/mcp/parse", body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("parse %s: %d %s", body, rec.Code, rec.Body)
		}
	}

	// The registry: a search, then a setup that keeps the entry's server.json.
	rec = do(h, "GET", "http://localhost:7878/api/mcp/registry?search=acme", "")
	var page MCPRegistryPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 || len(page.Servers) != 1 || !page.Servers[0].Remote {
		t.Fatalf("search: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "http://localhost:7878/api/mcp/registry?search=ac", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a short search: %d", rec.Code)
	}
	rec = do(h, "POST", base+"/mcp", `{"registry":{"name":"test.example/acme-tracker"},"slug":"acme","values":{"X-Api-Key":"key-1234"}}`)
	var fromRegistry MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &fromRegistry); err != nil || rec.Code != http.StatusCreated || fromRegistry.Source != "registry" ||
		!strings.Contains(string(fromRegistry.ServerJSON), "test.example/acme-tracker") {
		t.Fatalf("create from the registry: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/mcp/parse", `{"registry":{"name":"test.example/nothing"}}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("an unknown entry: %d %s", rec.Code, rec.Body)
	}

	// An agent asks for the tracker; Give access assigns the one set up from the template.
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "blub", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	tools := s.MCP.Tools()
	res, err := tools[0].Handle(ctx, sb, json.RawMessage(`{"name":"test tracker","reason":"To read the issue."}`))
	if err != nil {
		t.Fatal(err)
	}
	ans := res.(mcp.ConnectAnswer)
	if ans.Status != "awaiting approval" {
		t.Fatalf("answer: %+v", ans)
	}
	rec = do(h, "GET", base+"/approvals/"+ans.Approval, "")
	var view ApprovalView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || view.MCPConnect == nil || view.MCPConnect.Computer != "blub" ||
		len(view.MCPConnect.Matches) == 0 || view.MCPConnect.Matches[0].ID != fromTemplate.ID {
		t.Fatalf("card: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/approvals/"+ans.Approval+"/decide", `{"action":"allow"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("allow without mcpId: %d %s", rec.Code, rec.Body)
	}
	// The server is named under options; an option the kind doesn't take, or one too long, is refused.
	for _, body := range []string{`{"action":"allow","options":{"server":"x"}}`, `{"action":"allow","options":{"mcpId":"` + strings.Repeat("x", 65) + `"}}`} {
		if rec := do(h, "POST", base+"/approvals/"+ans.Approval+"/decide", body); rec.Code != http.StatusUnprocessableEntity ||
			!strings.Contains(rec.Body.String(), "not options of a mcp.connect") {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec = do(h, "POST", base+"/approvals/"+ans.Approval+"/decide", `{"action":"allow","options":{"mcpId":"`+fromTemplate.ID+`"}}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != 200 || view.MCPConnect.State != "connected" || view.MCPConnect.Slug != "test-tracker" {
		t.Fatalf("give access: %d %s", rec.Code, rec.Body)
	}
	if ids, _ := s.Store.MCPAssignments(ctx, fromTemplate.ID); !slices.Equal(ids, []string{sb.ID}) {
		t.Errorf("assignments: %v", ids)
	}
}
