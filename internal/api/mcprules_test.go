package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
)

func TestMCPRules(t *testing.T) {
	h, s := newTestServer(t)
	up, _ := mcpUpstream(t)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, HTTPClient: up.Client()}
	t.Cleanup(s.MCP.Close)
	env, err := s.Store.CreateEnvironment(context.Background(), "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID + "/mcp"
	custom := fmt.Sprintf(`{"mcpServers":{"tracker":{"type":"http","url":%q,"headers":{"X-Api-Key":"${KEY}"}}}}`, up.URL+"/mcp")
	quoted, _ := json.Marshal(custom)
	rec := do(h, "POST", base, `{"json":`+string(quoted)+`,"values":{"KEY":"key-1234"}}`)
	var v MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	base += "/" + v.ID
	rules := base + "/tools/create_issue/rules"

	rec = do(h, "POST", rules, `{"effect":"allow","conditions":[{"arg":"text","op":"is","values":["daily"]}]}`)
	var r mcp.ToolRule
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &r) != nil || r.ID == "" || r.Words != "text is daily" || r.Stale {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	for body, code := range map[string]int{
		`{"effect":"allow","conditions":[]}`:                                          http.StatusUnprocessableEntity,
		`{"effect":"deny","conditions":[{"arg":"text","op":"any"}]}`:                  http.StatusUnprocessableEntity,
		`{"effect":"allow","conditions":[{"arg":"text","op":"is"}]}`:                  http.StatusUnprocessableEntity,
		`{"effect":"allow","conditions":[{"arg":"text","op":"like","values":["x"]}]}`: http.StatusUnprocessableEntity,
		`{"effect":"never","conditions":[{"arg":"text","op":"is","values":["x"]}]}`:   http.StatusUnprocessableEntity,
	} {
		if rec := do(h, "POST", rules, body); rec.Code != code {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := do(h, "POST", base+"/tools/nope/rules", `{"effect":"deny","conditions":[{"arg":"text","op":"set"}]}`); rec.Code != http.StatusNotFound {
		t.Errorf("a rule for no tool: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base+"/rules/"+r.ID, `{"effect":"deny","conditions":[{"arg":"text","op":"matches","values":["*x*"]}]}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"effect":"deny"`) {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", base+"/rules", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"words":"text matches *x*"`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "DELETE", base+"/rules/"+r.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "DELETE", base+"/rules/"+r.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete again: %d %s", rec.Code, rec.Body)
	}
}
