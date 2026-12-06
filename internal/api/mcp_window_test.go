package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
)

// A login window opens only for a sign-in a program asked for; Studio knows no window for any
// other, and its live view upgrades for none.
func TestMCPLoginWindowEndpoints(t *testing.T) {
	h, s := newTestServer(t)
	client, _, _ := oauthUpstream(t)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, HTTPClient: client}
	t.Cleanup(s.MCP.Close)
	env, err := s.Store.CreateEnvironment(context.Background(), "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID
	rec := do(h, "POST", base+"/mcp", `{"json":"{\"mcpServers\":{\"notes\":{\"type\":\"http\",\"url\":\"https://notes.test/mcp\"}}}"}`)
	var v MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	window := base + "/mcp/" + v.ID + "/login/nope/window"
	if rec := do(h, "POST", window, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("open: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", window, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "DELETE", window, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("close: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", base+"/mcp/nobody/login/nope/window", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("another server: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", window+"/live", "", "Connection", "Upgrade", "Upgrade", "websocket", "Sec-WebSocket-Version", "13",
		"Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ=="); rec.Code != http.StatusNotFound {
		t.Fatalf("live: %d %s", rec.Code, rec.Body)
	}
}
