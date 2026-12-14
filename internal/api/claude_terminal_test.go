package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/heartbeat"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A Claude subscription that signs in inside the computer holds no secret: its teammate's
// sessions get no credential variable and no onboarding key, so Claude Code shows its own sign-in.
func TestClaudeTerminalSession(t *testing.T) {
	h, s := newTestServer(t)
	g := &fakeGuest{}
	s.Guest = g
	env := newEnvironment(t, s, "work")
	prov := createProvider(t, h, env, `{"name":"Claude","kind":"claude_terminal"}`)
	if prov.State != "ready" || !prov.TerminalOnly || prov.SecretID != "" || prov.EnvVar != "" {
		t.Fatalf("provider: %+v", prov)
	}
	if rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/providers", `{"name":"Keyed","kind":"claude_terminal","apiKey":"sk-ant-x"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a key for a terminal provider: %d %s", rec.Code, rec.Body)
	}
	kinds := decode[[]ProviderKind](t, do(h, "GET", testOrigin+"/api/provider-kinds", ""))
	if !slices.ContainsFunc(kinds, func(k ProviderKind) bool { return k.Kind == "claude_terminal" && k.Terminal && !k.APIKey }) {
		t.Fatalf("kinds: %+v", kinds)
	}
	rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/teammates", `{"name":"Ada","harness":"claude","providerId":"`+prov.ID+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
	}
	ada := decode[store.Teammate](t, rec)
	sb, err := s.Store.CreateSandbox(context.Background(), store.Sandbox{EnvironmentID: env.ID, Name: "ada-dev", CPUs: 1, TeammateID: ada.ID})
	if err != nil {
		t.Fatal(err)
	}
	rec = do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/sandboxes/"+sb.ID+"/sessions", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if len(g.started) != 1 || len(g.started[0].Env) != 0 {
		t.Fatalf("a terminal-only session got a variable: %+v", g.started)
	}
	files := map[string]string{}
	for _, f := range g.files {
		files[f.Path] = f.Content
	}
	if strings.Contains(files[".claude.json"], "hasCompletedOnboarding") || !strings.Contains(files[".claude.json"], "hasTrustDialogAccepted") {
		t.Fatalf(".claude.json: %s", files[".claude.json"])
	}
	if !strings.Contains(files[".claude/settings.json"], `"ENABLE_CLAUDEAI_MCP_SERVERS": "false"`) || strings.Contains(files[".claude/settings.json"], "DISABLE_AUTOUPDATER") ||
		!strings.Contains(files[".claude/settings.json"], "bypassPermissions") {
		t.Fatalf("settings.json: %s", files[".claude/settings.json"])
	}

	// Check-ins and scheduled runs say why they don't run.
	fix, reason, err := heartbeat.ProviderProblem(context.Background(), s.Store, ada)
	if err != nil || fix != heartbeat.FixTerminalOnly || !strings.Contains(reason, "terminal only") {
		t.Fatalf("provider problem: %q %q %v", fix, reason, err)
	}
}

// A terminal-only teammate gets no chats: Studio can't start a turn with a sign-in it doesn't hold.
func TestClaudeTerminalRefusesChats(t *testing.T) {
	h, s, _, env := newChatServer(t, &acptest.Agent{SessionID: "ses_1"})
	prov := createProvider(t, h, env, `{"name":"Claude","kind":"claude_terminal"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/sandboxes/"+sb.ID+"/chats", `{"text":"Say hello"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "terminal only") || !strings.Contains(rec.Body.String(), `"location":"terminalOnly"`) {
		t.Fatalf("chat: %d %s", rec.Code, rec.Body)
	}
}
