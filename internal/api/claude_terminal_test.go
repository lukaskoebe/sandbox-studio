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

// Studio's own model is automatic until chosen; Off and a provider billed by token can be
// chosen, a Claude subscription that signs in on its computer can't.
func TestStudioModelSetting(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	term := createProvider(t, h, env, `{"name":"Claude","kind":"claude_terminal"}`)
	path := testOrigin + "/api/environments/" + env.ID + "/studio-model"
	got := decode[StudioModel](t, do(h, "GET", path, ""))
	if got.Choice != "auto" || got.Using != nil {
		t.Fatalf("with only a Claude subscription: %+v", got)
	}
	if rec := do(h, "PUT", path, `{"choice":"`+term.ID+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("choosing a terminal-only subscription: %d %s", rec.Code, rec.Body)
	}
	key := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"sk-ant-test"}`)
	got = decode[StudioModel](t, do(h, "PUT", path, `{"choice":"`+key.ID+`"}`))
	if got.Choice != key.ID || got.Using == nil || got.Using.ProviderID != key.ID {
		t.Fatalf("chosen: %+v", got)
	}
	got = decode[StudioModel](t, do(h, "PUT", path, `{"choice":"off"}`))
	if got.Choice != "off" || got.Using != nil {
		t.Fatalf("off: %+v", got)
	}
}

// A Claude subscription whose sign-in Studio holds switches to signing in on the computer: the
// held sign-in is deleted, the provider keeps its ID and teammates, and only that kind switches.
func TestSwitchProviderToTerminal(t *testing.T) {
	h, s, _, env := newLoginServer(t)
	prov := legacyClaude(t, h, s, env, "Claude")
	paste := testOrigin + "/api/environments/" + env.ID + "/providers/" + prov.ID + "/login/token"
	if rec := do(h, "POST", paste, `{"token":"`+loginTokenText+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("a paste: %d %s", rec.Code, rec.Body)
	}
	rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/teammates", `{"name":"Ada","harness":"claude","providerId":"`+prov.ID+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/providers/"+prov.ID+"/switch-to-terminal", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", rec.Code, rec.Body)
	}
	got := decode[ProviderView](t, rec)
	if got.ID != prov.ID || got.Kind != "claude_terminal" || got.SecretID != "" || !got.TerminalOnly {
		t.Fatalf("switched: %+v", got)
	}
	secrets := do(h, "GET", testOrigin+"/api/environments/"+env.ID+"/secrets", "")
	if strings.Contains(secrets.Body.String(), prov.ID) || strings.Contains(secrets.Body.String(), "Claude") {
		t.Fatalf("the held sign-in is left: %s", secrets.Body)
	}
	if rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/providers/"+prov.ID+"/switch-to-terminal", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("switching again: %d %s", rec.Code, rec.Body)
	}
}

// The setup's consent adds Anthropic's API and claude.ai as rules of the teammate's computers:
// ordinary rules, which the Rules page lists and removes. A teammate on another provider can't ask.
func TestClaudeTerminalAllowRules(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	prov := createProvider(t, h, env, `{"name":"Claude","kind":"claude_terminal"}`)
	keyed := createProvider(t, h, env, `{"name":"Keyed","kind":"anthropic_api","apiKey":"sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}`)
	rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/teammates/default", `{"providerId":"`+prov.ID+`","allowClaude":true}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("default teammate: %d %s", rec.Code, rec.Body)
	}
	iris := decode[store.Teammate](t, rec)
	rules, err := s.Store.Rules(context.Background(), env.ID)
	if err != nil {
		t.Fatal(err)
	}
	var hosts []string
	for _, r := range rules {
		if r.TeammateID == iris.ID && r.Action == store.ActionAllow && slices.Equal(r.Ports, []int{443}) && strings.Contains(r.Note, "can't look inside") {
			hosts = append(hosts, r.Host)
		}
	}
	slices.Sort(hosts)
	if !slices.Equal(hosts, []string{"api.anthropic.com", "claude.ai"}) {
		t.Fatalf("rules: %+v", rules)
	}

	rec = do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/teammates", `{"name":"Bo","harness":"claude","providerId":"`+keyed.ID+`","model":"claude-sonnet-4-5","allowClaude":true}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("allowClaude on an API key: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/teammates", `{"name":"Cy","harness":"claude","providerId":"`+prov.ID+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("without: %d %s", rec.Code, rec.Body)
	}
	if after, _ := s.Store.Rules(context.Background(), env.ID); len(after) != len(rules) {
		t.Fatalf("rules without consent: %+v", after)
	}
}

// A new Claude subscription whose sign-in Studio would hold is refused, by the API and in an
// environment file, with the kind to use instead; one added before keeps working.
func TestNewHeldClaudeRefused(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/providers", `{"name":"Max","kind":"claude_subscription"}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "claude_terminal") {
		t.Fatalf("new: %d %s", rec.Code, rec.Body)
	}
	file := `{"format":"studio-environment","version":1,"name":"x","exportedAt":"2026-10-13T10:00:00Z","providers":[{"name":"C","kind":"claude_subscription"}],"teammates":[],"rules":[],"secrets":[],"templates":[]}`
	if rec := do(h, "POST", environmentImportURL, file); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "claude_terminal") {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	old := legacyClaude(t, h, s, env, "Held")
	if rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/teammates", `{"name":"Ada","harness":"claude","providerId":"`+old.ID+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("a teammate on one added before: %d %s", rec.Code, rec.Body)
	}
}
