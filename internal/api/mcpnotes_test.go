package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestMCPToolNoteAndRestart: the user sets and clears a tool's note, which listMCPTools
// returns; a note too long is refused; Restart answers the server, which isn't failing.
func TestMCPToolNoteAndRestart(t *testing.T) {
	h, s := newTestServer(t)
	up, _ := mcpUpstream(t)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, HTTPClient: up.Client()}
	t.Cleanup(s.MCP.Close)
	env, err := s.Store.CreateEnvironment(context.Background(), "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID
	custom := fmt.Sprintf(`{"mcpServers":{"tracker":{"type":"http","url":%q,"headers":{"X-Api-Key":"${KEY}"}}}}`, up.URL+"/mcp")
	quoted, _ := json.Marshal(custom)
	rec := do(h, "POST", base+"/mcp", `{"json":`+string(quoted)+`,"values":{"KEY":"key-1234"}}`)
	var v MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}

	rec = do(h, "PUT", base+"/mcp/"+v.ID+"/tools/create_issue/note", `{"note":"  Always create tickets\nin English. "}`)
	var tool store.MCPTool
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &tool) != nil || tool.Note != "Always create tickets in English." ||
		tool.NoteSource != store.MCPNoteManual || tool.NoteAt == nil {
		t.Fatalf("set the note: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "GET", base+"/mcp/"+v.ID+"/tools", "")
	if !strings.Contains(rec.Body.String(), `"note":"Always create tickets in English."`) || !strings.Contains(rec.Body.String(), `"noteSource":"manual"`) {
		t.Fatalf("the tool list lacks the note: %s", rec.Body)
	}
	if rec := do(h, "PUT", base+"/mcp/"+v.ID+"/tools/create_issue/note", `{"note":"`+strings.Repeat("x", 301)+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a note too long: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base+"/mcp/"+v.ID+"/tools/nope/note", `{"note":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("a note on no tool: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "PUT", base+"/mcp/"+v.ID+"/tools/create_issue/note", `{"note":""}`)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"note"`) {
		t.Fatalf("clear the note: %d %s", rec.Code, rec.Body)
	}

	rec = do(h, "POST", base+"/mcp/"+v.ID+"/restart", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"failing"`) || !strings.Contains(rec.Body.String(), `"slug":"tracker"`) {
		t.Fatalf("restart: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PATCH", base+"/mcp/"+v.ID, `{"off":true}`); rec.Code != 200 {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/mcp/"+v.ID+"/restart", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("restarting an off server: %d %s", rec.Code, rec.Body)
	}
}
