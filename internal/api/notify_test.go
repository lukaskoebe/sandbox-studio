package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/notify"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestNotifyLine(t *testing.T) {
	push := ApprovalView{Approval: store.Approval{Kind: gitreview.KindPush}, Git: &gitreview.GitDetail{
		Push:   store.GitPush{ForgeName: "github", Owner: "acme", Repo: "web", Ref: "refs/heads/main"},
		Review: &gitreview.PushReview{Branch: "main", Commits: []gitreview.Commit{{Subject: "Fix coupon rounding"}, {}, {}}, Diff: "+secret"},
	}}
	for _, c := range []struct {
		name string
		v    ApprovalView
		who  string
		want string
	}{
		{"push", push, "Iris (web-app)", "Iris (web-app) wants to push 3 commits to main on github/acme/web: “Fix coupon rounding”."},
		{"network", ApprovalView{Approval: store.Approval{Kind: policy.KindNetwork, Subject: "api.example.com:443"},
			Network: &policy.NetworkRequest{Host: "api.example.com", Port: 443, SandboxName: "web-app"}}, "", "web-app wants to reach api.example.com."},
		{"mcp call", ApprovalView{Approval: store.Approval{Kind: mcp.KindCall}, MCPCall: &mcp.CallPayload{Tool: "create_issue", Title: "Tracker", Computer: "web-app",
			Arguments: json.RawMessage(`{"title":"token sk-123"}`)}}, "Iris (web-app)", "Iris (web-app) wants to call create_issue on Tracker."},
		{"names who", ApprovalView{Approval: store.Approval{Kind: "teammate.soul", Subject: "Iris wants to change its instructions"}}, "Iris (web-app)",
			"Iris wants to change its instructions."},
		{"other", ApprovalView{Approval: store.Approval{Kind: "secret.rejected", Subject: "api.example.com refused the secret API_KEY"}}, "web-app",
			"web-app: api.example.com refused the secret API_KEY."},
		{"nobody", ApprovalView{Approval: store.Approval{Kind: mcp.KindTools}, MCPTools: &mcp.ToolsPayload{Title: "Tracker", Added: []mcp.ToolChange{{}}}}, "",
			"Tracker changed its tools: 1 new."},
	} {
		if got := NotifyLine(c.v, c.who); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	if got := NotifyLine(push, "Iris (web-app)"); strings.Contains(got, "secret") {
		t.Errorf("the diff got in: %q", got)
	}
}

// The settings take only a server and tool of the environment, and arguments that say {text};
// a test reaches the tool with the line filled in and is logged as Studio's call.
func TestNotifyElsewhereRoutes(t *testing.T) {
	h, s := newTestServer(t)
	up := tryUpstream(t)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, HTTPClient: up.Client()}
	t.Cleanup(s.MCP.Close)
	s.Notify = &notify.Service{Store: s.Store, Bus: s.Bus, Origin: func() string { return "http://127.0.0.1:7878" }}
	s.Notify.Call = s.NotifyCaller()
	env, err := s.Store.CreateEnvironment(context.Background(), "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID
	custom := fmt.Sprintf(`{"mcpServers":{"Chat":{"type":"http","url":%q,"headers":{"X-Api-Key":"${KEY}"}}}}`, up.URL+"/mcp")
	quoted, _ := json.Marshal(custom)
	rec := do(h, "POST", base+"/mcp", `{"json":`+string(quoted)+`,"values":{"KEY":"key-1234"}}`)
	var m MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}

	rec = do(h, "GET", base+"/notifications/elsewhere", "")
	var got NotifyElsewhere
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || notify.Settings(got.Settings).On() || got.Settings.What != notify.WhatNeeds {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"mcpId":"nope","tool":"echo","arguments":{"q":"{text}"}}`, 404},
		{`{"mcpId":"` + m.ID + `","tool":"nope","arguments":{"q":"{text}"}}`, 404},
		{`{"mcpId":"` + m.ID + `","tool":"echo","arguments":{"q":"hello"}}`, 422},
		{`{"mcpId":"` + m.ID + `","arguments":{"q":"{text}"}}`, 422},
	} {
		if rec := do(h, "PUT", base+"/notifications/elsewhere", c.body); rec.Code != c.code {
			t.Errorf("PUT %s: %d %s", c.body, rec.Code, rec.Body)
		}
	}
	body := `{"mcpId":"` + m.ID + `","tool":"echo","arguments":{"q":"{text} Open: {link}"},"what":"proposals"}`
	rec = do(h, "PUT", base+"/notifications/elsewhere", body)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Settings.MCPID != m.ID || got.Settings.What != notify.WhatProposals {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}

	rec = do(h, "POST", base+"/notifications/elsewhere/test", body)
	var res notify.Result
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &res) != nil || !res.OK {
		t.Fatalf("test: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(res.Answer, notify.TestText) || !strings.Contains(res.Answer, "Open: http://127.0.0.1:7878/e/"+env.ID) {
		t.Errorf("the tool got: %s", res.Answer)
	}
	calls, err := s.Store.MCPCalls(context.Background(), m.ID, 10)
	if err != nil || len(calls) != 1 || calls[0].DecidedBy != mcp.DecidedByNotify || calls[0].Tool != "echo" {
		t.Errorf("logged: %+v %v", calls, err)
	}
	rec = do(h, "GET", base+"/notifications/elsewhere", "")
	if json.Unmarshal(rec.Body.Bytes(), &got) != nil || !got.Status.OK || !got.Status.Test || got.Status.LastAt == nil {
		t.Errorf("status: %s", rec.Body)
	}
	// A tool that answers with an error is a failed test, with the server's words.
	broken := strings.Replace(body, `"echo"`, `"broken"`, 1)
	rec = do(h, "POST", base+"/notifications/elsewhere/test", broken)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &res) != nil || res.OK || !strings.Contains(res.Error, "no such issue") {
		t.Errorf("broken: %d %s", rec.Code, rec.Body)
	}
	// Off again.
	if rec := do(h, "PUT", base+"/notifications/elsewhere", `{"what":"needs"}`); rec.Code != 200 {
		t.Errorf("off: %d %s", rec.Code, rec.Body)
	}
}
