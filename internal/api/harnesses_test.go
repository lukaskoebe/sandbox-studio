package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A teammate runs on several things: each needs a provider that runs its agent, once, and none
// signs in inside the terminal.
func TestTeammateHarnessesValidation(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	claude := createProvider(t, h, env, `{"name":"Claude","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	openai := createProvider(t, h, env, `{"name":"OpenAI","kind":"openai_api","apiKey":"`+providerKey+`2"}`)
	term := createProvider(t, h, env, `{"name":"Mine","kind":"claude_terminal"}`)
	base := testOrigin + "/api/environments/" + env.ID + "/teammates"
	body := func(provider, extras string) string {
		return `{"name":"Ada","harness":"claude","providerId":"` + provider + `","model":"claude-sonnet-5-5","harnesses":` + extras + `}`
	}
	on := func(harness, provider, model string) string {
		return `{"harness":"` + harness + `","providerId":"` + provider + `","model":"` + model + `"}`
	}
	for _, x := range []struct{ body, says string }{
		{body(claude.ID, "["+on("codex", claude.ID, "m")+"]"), "can't run codex"},
		{body(claude.ID, "["+on("codex", openai.ID, "")+"]"), "need a model"},
		{body(claude.ID, "["+on("claude", claude.ID, "m")+"]"), "already runs claude"},
		{body(claude.ID, "["+on("codex", openai.ID, "m")+","+on("codex", openai.ID, "n")+"]"), "already runs codex"},
		{body(claude.ID, "["+on("claude", term.ID, "m")+"]"), "signs in inside"},
		{body(term.ID, "["+on("codex", openai.ID, "m")+"]"), "terminal only"},
		{body(claude.ID, "["+on("codex", "nope", "m")+"]"), "not in this environment"},
	} {
		if rec := do(h, "POST", base, x.body); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), x.says) {
			t.Errorf("%s: %d %s", x.body, rec.Code, rec.Body)
		}
	}
	rec := do(h, "POST", base, body(claude.ID, "["+on("codex", openai.ID, "gpt")+"]"))
	ada := decode[store.Teammate](t, rec)
	if rec.Code != http.StatusCreated || len(ada.Harnesses) != 1 || ada.Harnesses[0].ID == "" || ada.Harnesses[0].Model != "gpt" {
		t.Fatalf("created: %d %s", rec.Code, rec.Body)
	}
	// Left out, they stay; the provider they use can't go.
	rec = do(h, "PUT", base+"/"+ada.ID, `{"name":"Ada","harness":"claude","providerId":"`+claude.ID+`","model":"claude-opus-5-5"}`)
	if got := decode[store.Teammate](t, rec); len(got.Harnesses) != 1 || got.Harnesses[0].ID != ada.Harnesses[0].ID {
		t.Fatalf("kept: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "DELETE", testOrigin+"/api/environments/"+env.ID+"/providers/"+openai.ID, ""); rec.Code != http.StatusConflict {
		t.Fatalf("deleted a provider in use: %d %s", rec.Code, rec.Body)
	}

	// A copy has those whose provider has a match there.
	other := newEnvironment(t, s, "other")
	createProvider(t, h, other, `{"name":"Claude","kind":"anthropic_api","apiKey":"`+providerKey+`3"}`)
	copied := decode[store.Teammate](t, do(h, "POST", base+"/"+ada.ID+"/copy", `{"targetEnvironmentId":"`+other.ID+`"}`))
	if copied.ProviderID == "" || len(copied.Harnesses) != 0 {
		t.Fatalf("copied without the provider: %+v", copied)
	}
	theirs := createProvider(t, h, other, `{"name":"OpenAI","kind":"openai_api","apiKey":"`+providerKey+`4"}`)
	copied = decode[store.Teammate](t, do(h, "POST", base+"/"+ada.ID+"/copy", `{"targetEnvironmentId":"`+other.ID+`"}`))
	if len(copied.Harnesses) != 1 || copied.Harnesses[0].ProviderID != theirs.ID || copied.Harnesses[0].ID == ada.Harnesses[0].ID || copied.Harnesses[0].Model != "gpt" {
		t.Fatalf("copied %+v", copied.Harnesses)
	}
}

// Two chats of one computer run on two harnesses side by side, each with its own provider, models
// and key.
func TestChatsOnTwoHarnesses(t *testing.T) {
	h, s, g, env := newChatServer(t, nil)
	g.agentFor = func(agentproto.StartACP) *acptest.Agent {
		return &acptest.Agent{SessionID: store.NewID(), Turns: make([]acptest.Turn, 3)}
	}
	claude := createProvider(t, h, env, `{"name":"Claude","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	openai := createProvider(t, h, env, `{"name":"OpenAI","kind":"openai_api","apiKey":"`+providerKey+`2"}`)
	sb := newChatSandbox(t, h, s, env, claude.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	rec := do(h, "PUT", envBase+"/teammates/"+sb.TeammateID, `{"name":"Ada claude","harness":"claude","providerId":"`+claude.ID+`","model":"claude-sonnet-4-5","harnesses":[
		{"harness":"codex","providerId":"`+openai.ID+`","model":"gpt-big","models":["gpt-small"]},{"harness":"opencode","providerId":"`+openai.ID+`","model":"gpt-big"}]}`)
	tm := decode[store.Teammate](t, rec)
	if rec.Code != http.StatusOK || len(tm.Harnesses) != 2 {
		t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
	}
	codex := tm.Harnesses[0].ID
	chats := envBase + "/sandboxes/" + sb.ID + "/chats"
	for _, body := range []string{`{"harnessId":"nope"}`, `{"model":"gpt-small"}`, `{"harnessId":"` + codex + `","model":"claude-sonnet-4-5"}`} {
		if rec := do(h, "POST", chats, body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	first := decode[store.Chat](t, do(h, "POST", chats, `{"text":"Hi"}`))
	rec = do(h, "POST", chats, `{"text":"Hi","harnessId":"`+codex+`","model":"gpt-small"}`)
	second := decode[store.Chat](t, rec)
	if first.Harness != "claude" || first.HarnessID != "" || second.Harness != "codex" || second.HarnessID != codex {
		t.Fatalf("chats %+v and %+v (%s)", first, second, rec.Body)
	}
	if log := waitIdle(t, h, envBase+"/chats/"+first.ID); log.Turns[0].Model != "claude-sonnet-4-5" {
		t.Errorf("first turn %+v", log.Turns[0])
	}
	if log := waitIdle(t, h, envBase+"/chats/"+second.ID); log.Turns[0].Model != "gpt-small" {
		t.Errorf("second turn %+v", log.Turns[0])
	}
	if got := s.Chats.Providers(sb.ID); len(got) != 2 || !slices.Contains(got, claude.ID) || !slices.Contains(got, openai.ID) {
		t.Errorf("runs on %v", got)
	}
	l, err := s.ChatRelaunch(t.Context(), env.ID, second.ID, "")
	if err != nil || l.Provider != openai.ID || l.HarnessID != codex || l.Env["OPENAI_API_KEY"] != openai.Placeholder || l.Alone {
		t.Fatalf("planned %+v, %v", l, err)
	}
	// An update of a harness is tried on the one of them that runs it.
	for name, id := range map[string]string{"claude": "", "codex": codex, "opencode": tm.Harnesses[1].ID} {
		if l, err := s.HarnessLaunch(t.Context(), sb, name); err != nil || l.Harness.Name() != name || l.HarnessID != id {
			t.Errorf("%s is tried with %+v, %v", name, l, err)
		}
	}
	if _, err := s.HarnessLaunch(t.Context(), sb, "aider"); err == nil {
		t.Error("planned a harness the teammate doesn't run")
	}
	// The computer's config has the files of all three, each once, and the default's environment. What
	// changes while they run, as the em dash hook, reaches a running Claude Code of an extra too.
	files, vars, err := s.HarnessConfig(t.Context(), sb)
	paths := map[string]int{}
	for _, f := range files {
		paths[f.Path]++
	}
	if err != nil || paths[".claude/settings.json"] != 1 || paths[".codex/config.toml"] != 1 || paths[".config/opencode/opencode.json"] != 1 || vars["OPENAI_API_KEY"] != "" {
		t.Errorf("configured %v with %v, %v", paths, vars, err)
	}
	for path, n := range paths {
		if n != 1 {
			t.Errorf("%s is written %d times", path, n)
		}
	}
	// A question of another teammate, a check-in or a scheduled run starts on the default.
	if l, err := s.ChatLaunch(t.Context(), sb, ""); err != nil || l.Provider != claude.ID || l.HarnessID != "" {
		t.Fatalf("Studio's own chats run on %+v, %v", l, err)
	}
	if l, err := s.ChatRelaunch(t.Context(), env.ID, first.ID, ""); err != nil || l.Provider != claude.ID || l.HarnessID != "" {
		t.Fatalf("the first planned %+v, %v", l, err)
	}
	if rec := do(h, "PUT", envBase+"/chats/"+second.ID+"/model", `{"model":"gpt-big"}`); rec.Code != http.StatusOK || decode[store.Chat](t, rec).HarnessID != codex {
		t.Fatalf("another model: %d %s", rec.Code, rec.Body)
	}
}

// Every harness has the teammate's instructions, also one the user starts by hand and the teammate
// doesn't run on, and also while the teammate can't run. Its config stays the user's.
func TestHandStartedHarnessHasInstructions(t *testing.T) {
	h, s, _, env := newChatServer(t, nil)
	claude := createProvider(t, h, env, `{"name":"Claude","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, claude.ID, "claude")
	check := func(what string, own bool) {
		t.Helper()
		files, _, err := s.HarnessConfig(t.Context(), sb)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]agentproto.HomeFile{}
		for _, f := range files {
			got[f.Path] = f
		}
		for path, byHand := range map[string]bool{".claude/CLAUDE.md": !own, ".codex/AGENTS.md": true, ".config/opencode/AGENTS.md": true} {
			f := got[path]
			if !f.Block || !strings.Contains(f.Content, "# You are Ada claude") || strings.Contains(f.Content, "If you have no tools of Studio's") != byHand {
				t.Errorf("%s: %s = %q", what, path, f.Content)
			}
		}
		if _, ok := got[".codex/config.toml"]; ok {
			t.Errorf("%s: Codex has a config without a provider", what)
		}
	}
	check("on Claude Code", true)
	p, err := s.Store.Teammate(t.Context(), env.ID, sb.TeammateID)
	if err != nil {
		t.Fatal(err)
	}
	p.ProviderID = ""
	if _, err := s.Store.UpdateTeammate(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	check("without a provider", false)
}

// A chat goes on with another of its teammate's harnesses from its next message, and back.
func TestChatSwitchesHarness(t *testing.T) {
	h, s, g, env := newChatServer(t, nil)
	g.agentFor = func(req agentproto.StartACP) *acptest.Agent {
		return &acptest.Agent{SessionID: "ses_" + req.Harness, Turns: make([]acptest.Turn, 4)}
	}
	claude := createProvider(t, h, env, `{"name":"Claude","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	openai := createProvider(t, h, env, `{"name":"OpenAI","kind":"openai_api","apiKey":"`+providerKey+`2"}`)
	sb := newChatSandbox(t, h, s, env, claude.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	mate := envBase + "/teammates/" + sb.TeammateID
	tm := decode[store.Teammate](t, do(h, "PUT", mate, `{"name":"Ada claude","harness":"claude","providerId":"`+claude.ID+`","model":"claude-sonnet-4-5","harnesses":[
		{"harness":"codex","providerId":"`+openai.ID+`","model":"gpt-big","models":["gpt-small"]}]}`))
	codex := tm.Harnesses[0].ID
	c := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"Hi"}`))
	base := envBase + "/chats/" + c.ID
	waitIdle(t, h, base)

	turn := func(body string, harness, model string) {
		t.Helper()
		rec := do(h, "PUT", base+"/model", body)
		if got := decode[store.Chat](t, rec); rec.Code != http.StatusOK || got.Harness != harness || got.State != store.ChatIdle {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
		if rec := do(h, "POST", base+"/prompt", `{"text":"Go on"}`); rec.Code != http.StatusAccepted {
			t.Fatalf("prompt: %d %s", rec.Code, rec.Body)
		}
		log := waitIdle(t, h, base)
		if last := log.Turns[len(log.Turns)-1]; last.Harness != harness || last.Model != model {
			t.Fatalf("%s ran on %+v", body, last)
		}
	}
	turn(`{"model":"gpt-small","harnessId":"`+codex+`"}`, "codex", "gpt-small")
	turn(`{"model":"","harnessId":""}`, "claude", "claude-sonnet-4-5")

	// A chat whose harness its teammate no longer runs waits for the user to pick another.
	do(h, "PUT", mate, `{"name":"Ada claude","harness":"codex","providerId":"`+openai.ID+`","model":"gpt-big","harnesses":[]}`)
	if rec := do(h, "POST", base+"/prompt", `{"text":"Again"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no longer runs Claude Code") {
		t.Fatalf("prompt on a harness that is gone: %d %s", rec.Code, rec.Body)
	}
	turn(`{"model":""}`, "codex", "gpt-big")
}
