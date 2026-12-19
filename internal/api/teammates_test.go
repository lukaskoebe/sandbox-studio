package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

const providerKey = "sk-ant-api03-4be1c9d07a"

func createProvider(t *testing.T, h http.Handler, env store.Environment, body string) ProviderView {
	t.Helper()
	rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/providers", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create provider %s: %d %s", body, rec.Code, rec.Body)
	}
	return decode[ProviderView](t, rec)
}

// legacyClaude adds a Claude subscription whose sign-in Studio holds, as Studio added them
// before claude_terminal: the API refuses new ones, and those added before keep working.
func legacyClaude(t *testing.T, h http.Handler, s *Server, env store.Environment, name string) ProviderView {
	t.Helper()
	p, err := s.Store.CreateProvider(t.Context(), store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: name, Kind: "claude_subscription"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range decode[[]ProviderView](t, do(h, "GET", testOrigin+"/api/environments/"+env.ID+"/providers", "")) {
		if v.ID == p.ID {
			return v
		}
	}
	t.Fatalf("provider %s isn't listed", p.ID)
	return ProviderView{}
}

func TestProvidersCRUD(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID + "/providers"
	ch, unsubscribe := s.Bus.Subscribe()
	defer unsubscribe()

	rec := do(h, "POST", base, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), providerKey) {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	p := decode[ProviderView](t, rec)
	if p.State != "ready" || p.EnvVar != "ANTHROPIC_API_KEY" || p.SecretName != "PROVIDER_ANTHROPIC_KEY" ||
		!strings.HasPrefix(p.Placeholder, "studio-") || !slices.Equal(p.Hosts, []string{"api.anthropic.com"}) ||
		!slices.Equal(p.Harnesses, []string{"claude", "opencode"}) {
		t.Fatalf("created: %+v", p)
	}
	expectEvent(t, ch, events.Event{Topic: events.TopicSecrets, EnvironmentID: env.ID})
	expectEvent(t, ch, events.Event{Topic: events.TopicTeammates, EnvironmentID: env.ID})
	if got := boundValue(t, s, env.ID); got != providerKey {
		t.Fatalf("bound key %q", got)
	}

	// The key never comes back out, not even through the secrets API.
	for _, url := range []string{base, base + "/../secrets", testOrigin + "/api/environments/" + env.ID + "/secrets"} {
		if rec := do(h, "GET", url, ""); strings.Contains(rec.Body.String(), providerKey) {
			t.Fatalf("%s carries the key: %s", url, rec.Body)
		}
	}
	// Its secret is managed by the provider.
	secretURL := testOrigin + "/api/environments/" + env.ID + "/secrets/" + p.SecretID
	if rec := do(h, "PUT", secretURL, `{"value":"x","hosts":["evil.example.com"]}`); rec.Code != http.StatusConflict {
		t.Fatalf("update provider secret directly: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "DELETE", secretURL, ""); rec.Code != http.StatusConflict {
		t.Fatalf("delete provider secret directly: %d %s", rec.Code, rec.Body)
	}

	// Rotating the key keeps the placeholder.
	rec = do(h, "PUT", base+"/"+p.ID, `{"apiKey":"sk-rotated-key"}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sk-rotated-key") {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	if got := decode[ProviderView](t, rec); got.Placeholder != p.Placeholder {
		t.Fatalf("rotation changed the placeholder: %+v", got)
	}
	if got := boundValue(t, s, env.ID); got != "sk-rotated-key" {
		t.Fatalf("rotated key %q", got)
	}

	compat := createProvider(t, h, env, `{"name":"Local LLM","kind":"openai_compatible","apiKey":"k","baseUrl":"https://llm.example.com/v1/","model":"qwen3-coder"}`)
	if compat.BaseURL != "https://llm.example.com/v1" || compat.Model != "qwen3-coder" || compat.EnvVar != "OPENAI_API_KEY" ||
		!slices.Equal(compat.Hosts, []string{"llm.example.com"}) || compat.Images {
		t.Fatalf("compatible: %+v", compat)
	}
	rec = do(h, "PUT", base+"/"+compat.ID, `{"baseUrl":"https://other.example.net/v1"}`)
	if got := decode[ProviderView](t, rec); rec.Code != http.StatusOK || !slices.Equal(got.Hosts, []string{"other.example.net"}) || got.BaseURL != "https://other.example.net/v1" {
		t.Fatalf("move compatible: %d %+v", rec.Code, got)
	}
	// Its model takes images once the user says so, and an update that doesn't name it keeps it.
	rec = do(h, "PUT", base+"/"+compat.ID, `{"images":true}`)
	if got := decode[ProviderView](t, rec); rec.Code != http.StatusOK || !got.Images {
		t.Fatalf("compatible with images: %d %+v", rec.Code, got)
	}
	rec = do(h, "PUT", base+"/"+compat.ID, `{"model":"qwen3-vl"}`)
	if got := decode[ProviderView](t, rec); rec.Code != http.StatusOK || !got.Images || got.Model != "qwen3-vl" {
		t.Fatalf("model change: %d %+v", rec.Code, got)
	}
	// Its context window, likewise.
	rec = do(h, "PUT", base+"/"+compat.ID, `{"contextWindow":131072}`)
	if got := decode[ProviderView](t, rec); rec.Code != http.StatusOK || got.ContextWindow != 131072 || !got.Images {
		t.Fatalf("context window: %d %+v", rec.Code, got)
	}
	rec = do(h, "PUT", base+"/"+compat.ID, `{"images":false}`)
	if got := decode[ProviderView](t, rec); rec.Code != http.StatusOK || got.ContextWindow != 131072 {
		t.Fatalf("an update that doesn't name the window: %d %+v", rec.Code, got)
	}

	sub := legacyClaude(t, h, s, env, "Claude Max")
	if sub.State != "login_required" || sub.SecretID != "" || sub.Placeholder != "" {
		t.Fatalf("subscription: %+v", sub)
	}

	list := decode[[]ProviderView](t, do(h, "GET", base, ""))
	if len(list) != 3 {
		t.Fatalf("list: %+v", list)
	}

	// The default teammate runs on this provider, so the provider stays until the teammate is gone.
	addDefaultTeammate(t, h, env.ID, `{"providerId":"`+p.ID+`"}`)
	if rec := do(h, "DELETE", base+"/"+p.ID, ""); rec.Code != http.StatusConflict {
		t.Fatalf("delete with a teammate on it: %d %s", rec.Code, rec.Body)
	}
	iris := listTeammates(t, h, env.ID)[0]
	if rec := do(h, "DELETE", testOrigin+"/api/environments/"+env.ID+"/teammates/"+iris.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete default teammate: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "DELETE", base+"/"+p.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if _, err := s.Store.SecretByID(context.Background(), env.ID, p.SecretID); err == nil {
		t.Fatal("the provider's secret survived it")
	}
	if rec := do(h, "DELETE", base+"/"+p.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete twice: %d", rec.Code)
	}
}

func TestProviderValidation(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	other := newEnvironment(t, s, "other")
	base := testOrigin + "/api/environments/" + env.ID + "/providers"
	if _, err := s.Vault.Create(context.Background(), store.Secret{EnvironmentID: env.ID, Name: "PROVIDER_TAKEN_KEY", Hosts: []string{"a.com"}}, "v"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"unknown kind", `{"name":"x","kind":"gemini_api","apiKey":"k"}`, http.StatusUnprocessableEntity},
		{"missing key", `{"name":"x","kind":"openai_api"}`, http.StatusUnprocessableEntity},
		{"subscription with key", `{"name":"x","kind":"chatgpt_subscription","apiKey":"k"}`, http.StatusUnprocessableEntity},
		{"model on fixed kind", `{"name":"x","kind":"openai_api","apiKey":"k","model":"gpt-5"}`, http.StatusUnprocessableEntity},
		{"compatible without model", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"https://llm.example.com"}`, http.StatusUnprocessableEntity},
		{"compatible over http", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"http://llm.example.com","model":"m"}`, http.StatusUnprocessableEntity},
		{"compatible on loopback", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"https://127.0.0.1:8000","model":"m"}`, http.StatusUnprocessableEntity},
		{"compatible on private ip", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"https://192.168.1.10","model":"m"}`, http.StatusUnprocessableEntity},
		{"key across the local network", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"http://192.168.1.10:8000","model":"m"}`, http.StatusUnprocessableEntity},
		{"local name over https", `{"name":"x","kind":"openai_compatible","baseUrl":"https://gpu.lan.studio.internal","model":"m"}`, http.StatusUnprocessableEntity},
		{"compatible on localhost", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"https://llm.localhost","model":"m"}`, http.StatusUnprocessableEntity},
		{"compatible with credentials", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"https://u:p@llm.example.com","model":"m"}`, http.StatusUnprocessableEntity},
		{"bad model", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"https://llm.example.com","model":"a b"}`, http.StatusUnprocessableEntity},
		{"images on fixed kind", `{"name":"x","kind":"anthropic_api","apiKey":"k","images":true}`, http.StatusUnprocessableEntity},
		{"secret name taken", `{"name":"taken","kind":"openai_api","apiKey":"k"}`, http.StatusConflict},
	} {
		if rec := do(h, "POST", base, tc.body); rec.Code != tc.want || strings.Contains(rec.Body.String(), `"k"`) {
			t.Errorf("%s: got %d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body)
		}
	}
	legacyClaude(t, h, s, env, "dup")
	if rec := do(h, "POST", base, `{"name":"dup","kind":"chatgpt_subscription"}`); rec.Code != http.StatusConflict {
		t.Errorf("duplicate name: %d %s", rec.Code, rec.Body)
	}
	p := createProvider(t, h, env, `{"name":"openai","kind":"openai_api","apiKey":"k"}`)
	if rec := do(h, "GET", testOrigin+"/api/environments/"+other.ID+"/providers", ""); len(decode[[]ProviderView](t, rec)) != 0 {
		t.Errorf("providers leak across environments: %s", rec.Body)
	}
	if rec := do(h, "PUT", testOrigin+"/api/environments/"+other.ID+"/providers/"+p.ID, `{"apiKey":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("cross-environment update: %d", rec.Code)
	}
	if rec := do(h, "PUT", base+"/"+p.ID, `{"baseUrl":"https://llm.example.com"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("base URL on a fixed kind: %d", rec.Code)
	}
	if rec := do(h, "PUT", base+"/"+p.ID, `{"images":false}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("images on a fixed kind: %d", rec.Code)
	}
	if rec := do(h, "PUT", base+"/"+p.ID, `{"contextWindow":1000}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("context window on a fixed kind: %d", rec.Code)
	}
	if rec := do(h, "GET", testOrigin+"/api/environments/missing/providers", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing environment: %d", rec.Code)
	}
}

func TestTeammatesCRUD(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	other := newEnvironment(t, s, "other")
	base := testOrigin + "/api/environments/" + env.ID + "/teammates"
	anthropic := createProvider(t, h, env, `{"name":"anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	compat := createProvider(t, h, env, `{"name":"local","kind":"openai_compatible","apiKey":"k","baseUrl":"https://llm.example.com/v1","model":"qwen3-coder"}`)
	foreign := createProvider(t, h, other, `{"name":"anthropic","kind":"anthropic_api","apiKey":"k"}`)

	rec := do(h, "POST", base, `{"name":"Ada Lovelace","role":"Reviewer","soul":"# Ada\nCareful.","harness":"claude","providerId":"`+anthropic.ID+`","model":"claude-sonnet-4-5"}`)
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), providerKey) {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	ada := decode[store.Teammate](t, rec)
	if ada.GitName != "Ada Lovelace" || ada.GitEmail != "ada-lovelace@agents.invalid" || ada.Soul != "# Ada\nCareful." {
		t.Fatalf("defaults: %+v", ada)
	}
	rec = do(h, "POST", base, `{"name":"Bob","harness":"opencode","providerId":"`+compat.ID+`","gitEmail":"bob@example.com"}`)
	bob := decode[store.Teammate](t, rec)
	if rec.Code != http.StatusCreated || bob.Model != "qwen3-coder" || bob.GitEmail != "bob@example.com" {
		t.Fatalf("compatible model default: %d %+v", rec.Code, bob)
	}

	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"duplicate name", `{"name":"Bob","harness":"claude","providerId":"` + anthropic.ID + `","model":"m"}`, http.StatusConflict},
		{"unsupported harness", `{"name":"x","harness":"codex","providerId":"` + anthropic.ID + `","model":"m"}`, http.StatusUnprocessableEntity},
		{"missing model", `{"name":"x","harness":"claude","providerId":"` + anthropic.ID + `"}`, http.StatusUnprocessableEntity},
		{"foreign provider", `{"name":"x","harness":"claude","providerId":"` + foreign.ID + `","model":"m"}`, http.StatusUnprocessableEntity},
		{"git name newline", `{"name":"x","harness":"claude","providerId":"` + anthropic.ID + `","model":"m","gitName":"a\nb"}`, http.StatusUnprocessableEntity},
		{"git email injection", `{"name":"x","harness":"claude","providerId":"` + anthropic.ID + `","model":"m","gitEmail":"a@b.com\n[core]"}`, http.StatusUnprocessableEntity},
		{"git email shape", `{"name":"x","harness":"claude","providerId":"` + anthropic.ID + `","model":"m","gitEmail":"nobody"}`, http.StatusUnprocessableEntity},
		{"name with control", `{"name":"x\u0007","harness":"claude","providerId":"` + anthropic.ID + `","model":"m"}`, http.StatusUnprocessableEntity},
		{"soul too large", `{"name":"x","harness":"claude","providerId":"` + anthropic.ID + `","model":"m","soul":"` + strings.Repeat("a", 16385) + `"}`, http.StatusUnprocessableEntity},
		{"bad harness", `{"name":"x","harness":"aider","providerId":"` + anthropic.ID + `","model":"m"}`, http.StatusUnprocessableEntity},
	} {
		if rec := do(h, "POST", base, tc.body); rec.Code != tc.want {
			t.Errorf("%s: got %d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body)
		}
	}

	rec = do(h, "PUT", base+"/"+ada.ID, `{"name":"Ada","role":"Author","harness":"opencode","providerId":"`+anthropic.ID+`","model":"claude-opus-4-1","gitName":"Ada L.","gitEmail":"ada@example.com"}`)
	if got := decode[store.Teammate](t, rec); rec.Code != http.StatusOK || got.Role != "Author" || got.Harness != "opencode" || got.GitName != "Ada L." {
		t.Fatalf("update: %d %+v", rec.Code, got)
	}
	if rec := do(h, "PUT", testOrigin+"/api/environments/"+other.ID+"/teammates/"+ada.ID, `{"name":"Ada","harness":"claude","providerId":"`+foreign.ID+`","model":"m"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-environment update: %d %s", rec.Code, rec.Body)
	}
	// Ada and Bob are listed; no provider added a teammate of its own.
	if got := decode[[]store.Teammate](t, do(h, "GET", base, "")); len(got) != 2 {
		t.Fatalf("list: %+v", got)
	}
	// The other environment lists none of them.
	if got := decode[[]store.Teammate](t, do(h, "GET", testOrigin+"/api/environments/"+other.ID+"/teammates", "")); len(got) != 0 {
		t.Fatalf("teammates leak across environments: %+v", got)
	}

	// A provider in use and a teammate owning sandboxes can't be deleted.
	if rec := do(h, "DELETE", testOrigin+"/api/environments/"+env.ID+"/providers/"+anthropic.ID, ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "Ada") {
		t.Fatalf("delete provider in use: %d %s", rec.Code, rec.Body)
	}
	sb, err := s.Store.CreateSandbox(context.Background(), store.Sandbox{EnvironmentID: env.ID, Name: "ada-dev", CPUs: 1, TeammateID: ada.ID})
	if err != nil {
		t.Fatal(err)
	}
	if rec := do(h, "DELETE", base+"/"+ada.ID, ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ada-dev") {
		t.Fatalf("delete teammate owning a sandbox: %d %s", rec.Code, rec.Body)
	}
	if err := s.Store.DeleteSandbox(context.Background(), env.ID, sb.ID); err != nil {
		t.Fatal(err)
	}

	// Teammate-scoped rules: one scope, same environment; they go with the teammate.
	rules := testOrigin + "/api/environments/" + env.ID + "/rules"
	other2 := newSandbox(t, s, env, "free")
	if rec := do(h, "POST", rules, `{"host":"example.com","action":"allow","teammateId":"`+ada.ID+`","sandboxId":"`+other2.ID+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("rule with two scopes: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", testOrigin+"/api/environments/"+other.ID+"/rules", `{"host":"example.com","action":"allow","teammateId":"`+ada.ID+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("rule for another environment's teammate: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", rules, `{"host":"example.com","action":"allow","teammateId":"`+ada.ID+`"}`)
	if got := decode[store.Rule](t, rec); rec.Code != http.StatusCreated || got.TeammateID != ada.ID {
		t.Fatalf("teammate rule: %d %s", rec.Code, rec.Body)
	}

	if rec := do(h, "DELETE", base+"/"+ada.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if got := decode[[]store.Rule](t, do(h, "GET", rules, "")); len(got) != 0 {
		t.Fatalf("teammate rules survived it: %+v", got)
	}
	if rec := do(h, "DELETE", base+"/"+ada.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete twice: %d", rec.Code)
	}
}

func TestTeammateAvatar(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID + "/teammates"
	anthropic := createProvider(t, h, env, `{"name":"anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	body := func(avatar string) string {
		return `{"name":"Ada","harness":"claude","providerId":"` + anthropic.ID + `","model":"m","avatar":"` + avatar + `"}`
	}

	rec := do(h, "POST", base, body("🧑🏽‍💻"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create with emoji: %d %s", rec.Code, rec.Body)
	}
	ada := decode[store.Teammate](t, rec)
	if ada.Avatar != "🧑🏽‍💻" {
		t.Fatalf("avatar %q", ada.Avatar)
	}
	rec = do(h, "PUT", base+"/"+ada.ID, body("shape:hexagon"))
	if got := decode[store.Teammate](t, rec); rec.Code != http.StatusOK || got.Avatar != "shape:hexagon" {
		t.Fatalf("generated avatar: %d %+v", rec.Code, got)
	}
	for _, avatar := range []string{"sprite:owl", "initials", ""} {
		if got := decode[store.Teammate](t, do(h, "PUT", base+"/"+ada.ID, body(avatar))); got.Avatar != avatar {
			t.Fatalf("avatar %q: %+v", avatar, got)
		}
	}
	for _, avatar := range []string{"shape:blob", "sprite:dragon", "🦊🦊", "Ada", "<img src=x>", "data:image/png;base64,AAAA"} {
		if rec := do(h, "PUT", base+"/"+ada.ID, body(avatar)); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("avatar %q: got %d (%s)", avatar, rec.Code, rec.Body)
		}
	}
}

func TestSandboxTeammateValidation(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	other := newEnvironment(t, s, "other")
	sub := legacyClaude(t, h, s, other, "sub")
	rec := do(h, "POST", testOrigin+"/api/environments/"+other.ID+"/teammates", `{"name":"Eve","harness":"claude","providerId":"`+sub.ID+`"}`)
	eve := decode[store.Teammate](t, rec)
	if rec.Code != http.StatusCreated {
		t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
	}
	// The teammate is checked before anything boots.
	if rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/sandboxes", `{"name":"dev","teammateId":"`+eve.ID+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("sandbox owned by another environment's teammate: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/templates/t1/sandboxes", `{"name":"dev","teammateId":"`+eve.ID+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("template sandbox owned by another environment's teammate: %d %s", rec.Code, rec.Body)
	}
}

func TestTeammateEndpointsGuarded(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	for _, path := range []string{"/providers", "/teammates"} {
		url := testOrigin + "/api/environments/" + env.ID + path
		if rec := do(h, "POST", url, `{"name":"x","kind":"claude_subscription"}`, "Origin", "http://3000-x.localhost:7878"); rec.Code != http.StatusForbidden {
			t.Errorf("cross-site POST %s: %d", path, rec.Code)
		}
	}
	s.Auth = previewTestAuth(t, func(string) bool { return false })
	authed := Guard(s.Auth.Middleware(h))
	for _, path := range []string{"/providers", "/teammates", "/../../provider-kinds"} {
		if rec := do(authed, "GET", testOrigin+"/api/environments/"+env.ID+path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without a session: %d", path, rec.Code)
		}
	}
}

func TestCopyTeammate(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	work := newEnvironment(t, s, "work")
	private := newEnvironment(t, s, "private")
	other := newEnvironment(t, s, "other")
	anthropic := createProvider(t, h, work, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	base := testOrigin + "/api/environments/" + work.ID + "/teammates"
	ada := decode[store.Teammate](t, do(h, "POST", base, `{"name":"Ada Lovelace","role":"Reviewer","avatar":"🦊","soul":"# Ada","harness":"claude","providerId":"`+anthropic.ID+`","model":"claude-sonnet-5-5","gitName":"Ada (agent)","gitEmail":"ada@agents.invalid","approvalScope":"teammate","useHostGitIdentity":true}`))
	if _, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: work.ID, Name: "ada-dev", CPUs: 1, TeammateID: ada.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Vault.Create(ctx, store.Secret{EnvironmentID: work.ID, TeammateIDs: []string{ada.ID}, Name: "ADA_TOKEN", Hosts: []string{"api.example.com"}}, "tok"); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetApprovalPattern(ctx, work.ID, ada.ID, "wildcard"); err != nil {
		t.Fatal(err)
	}

	// The private environment has its own Anthropic provider and already has an Ada Lovelace.
	privateAnthropic := createProvider(t, h, private, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"sk-private"}`)
	if rec := do(h, "POST", testOrigin+"/api/environments/"+private.ID+"/teammates", `{"name":"Ada Lovelace","harness":"claude","providerId":"`+privateAnthropic.ID+`","model":"m"}`); rec.Code != http.StatusCreated {
		t.Fatalf("taken name: %d %s", rec.Code, rec.Body)
	}
	copyURL := base + "/" + ada.ID + "/copy"
	if _, err := s.Store.SetTeammateOnItsOwn(ctx, work.ID, ada.ID, new(store.OwnActs), new(3)); err != nil {
		t.Fatal(err)
	}
	ch, unsubscribe := s.Bus.Subscribe()
	defer unsubscribe()

	rec := do(h, "POST", copyURL, `{"targetEnvironmentId":"`+private.ID+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("copy: %d %s", rec.Code, rec.Body)
	}
	copied := decode[store.Teammate](t, rec)
	if copied.ID == ada.ID || copied.EnvironmentID != private.ID || copied.Name != "Ada Lovelace 2" || copied.ProviderID != privateAnthropic.ID {
		t.Fatalf("copy identity: %+v", copied)
	}
	if copied.Role != ada.Role || copied.Avatar != ada.Avatar || copied.Soul != ada.Soul || copied.Harness != ada.Harness ||
		copied.Model != ada.Model || copied.GitName != ada.GitName || copied.GitEmail != ada.GitEmail || copied.ApprovalScope != "teammate" || !copied.UseHostGitIdentity {
		t.Fatalf("copied settings differ: %+v", copied)
	}
	expectEvent(t, ch, events.Event{Topic: events.TopicTeammates, EnvironmentID: private.ID})
	// A teammate that acts on its own only suggests in its copy.
	if copied.OnItsOwn != store.OwnSuggests || copied.OwnTurns != 3 {
		t.Fatalf("the copy is on its own: %q, %d", copied.OnItsOwn, copied.OwnTurns)
	}
	// The remembered pattern level, sandboxes and secrets stay behind.
	if got, _ := s.Store.Teammate(ctx, private.ID, copied.ID); got.ApprovalPattern != "" {
		t.Fatalf("the pattern level was copied: %q", got.ApprovalPattern)
	}
	if list, _ := s.Store.Sandboxes(ctx, private.ID); len(list) != 0 {
		t.Fatalf("sandboxes copied: %+v", list)
	}
	if list, _ := s.Store.Secrets(ctx, private.ID); slices.ContainsFunc(list, func(sec store.Secret) bool { return sec.Name == "ADA_TOKEN" }) {
		t.Fatalf("the teammate's secret was copied: %+v", list)
	}
	if _, err := s.Store.Teammate(ctx, work.ID, ada.ID); err != nil {
		t.Fatalf("the source teammate changed: %v", err)
	}
	if rec := do(h, "POST", copyURL, `{"targetEnvironmentId":"`+private.ID+`"}`); decode[store.Teammate](t, rec).Name != "Ada Lovelace 3" {
		t.Fatalf("second copy: %d %s", rec.Code, rec.Body)
	}

	// Without a provider of the same kind the copy is created with none.
	createProvider(t, h, other, `{"name":"OpenAI","kind":"openai_api","apiKey":"sk-openai"}`)
	rec = do(h, "POST", copyURL, `{"targetEnvironmentId":"`+other.ID+`"}`)
	if none := decode[store.Teammate](t, rec); rec.Code != http.StatusCreated || none.ProviderID != "" || none.Name != "Ada Lovelace" {
		t.Fatalf("copy without a provider: %d %+v", rec.Code, none)
	}

	for _, tc := range []struct {
		name, url, body string
		want            int
	}{
		{"same environment", copyURL, `{"targetEnvironmentId":"` + work.ID + `"}`, http.StatusUnprocessableEntity},
		{"unknown environment", copyURL, `{"targetEnvironmentId":"nope"}`, http.StatusUnprocessableEntity},
		{"no target", copyURL, `{}`, http.StatusUnprocessableEntity},
		{"unknown teammate", base + "/nope/copy", `{"targetEnvironmentId":"` + private.ID + `"}`, http.StatusNotFound},
	} {
		if rec := do(h, "POST", tc.url, tc.body); rec.Code != tc.want {
			t.Errorf("%s: got %d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body)
		}
	}
}

func TestUniqueName(t *testing.T) {
	long := strings.Repeat("a", teammates.MaxNameLen)
	for _, tc := range []struct {
		name, want string
		taken      []string
	}{
		{"Ada", "Ada", nil},
		{"Ada", "Ada 2", []string{"Ada"}},
		{"Ada", "Ada 3", []string{"Ada", "Ada 2"}},
		{long, strings.Repeat("a", teammates.MaxNameLen-2) + " 2", []string{long}},
	} {
		got := uniqueName(tc.name, func(n string) bool { return slices.Contains(tc.taken, n) })
		if got != tc.want || len([]rune(got)) > teammates.MaxNameLen {
			t.Errorf("uniqueName(%q, %v) = %q, want %q", tc.name, tc.taken, got, tc.want)
		}
	}
}

// A chat's agent is sent no images when its model reads text only: an OpenAI-compatible
// endpoint's until its provider says otherwise, never a vendor's.
func TestChatLaunchKnowsWhetherTheModelTakesImages(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID
	anthropic := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	local := createProvider(t, h, env, `{"name":"Local","kind":"openai_compatible","apiKey":"k","baseUrl":"https://llm.example.com/v1","model":"qwen3-coder"}`)
	sandbox := func(teammate string) store.Sandbox {
		t.Helper()
		rec := do(h, "POST", base+"/teammates", teammate)
		if rec.Code != http.StatusCreated {
			t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
		}
		tm := decode[store.Teammate](t, rec)
		sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: strings.ToLower(tm.Name) + "-dev", CPUs: 1, TeammateID: tm.ID})
		if err != nil {
			t.Fatal(err)
		}
		return sb
	}
	noImages := func(sb store.Sandbox) bool {
		t.Helper()
		l, err := s.chatLaunch(ctx, sb)
		if err != nil {
			t.Fatal(err)
		}
		return l.NoImages
	}
	ada := sandbox(`{"name":"Ada","harness":"claude","providerId":"` + anthropic.ID + `","model":"claude-sonnet-5-5"}`)
	bob := sandbox(`{"name":"Bob","harness":"opencode","providerId":"` + local.ID + `"}`)
	if noImages(ada) || !noImages(bob) {
		t.Fatalf("NoImages: Anthropic %v, compatible %v; want false, true", noImages(ada), noImages(bob))
	}
	if rec := do(h, "PUT", base+"/providers/"+local.ID, `{"images":true}`); rec.Code != http.StatusOK {
		t.Fatalf("images: %d %s", rec.Code, rec.Body)
	}
	if noImages(bob) {
		t.Fatal("a compatible model that takes images is sent none")
	}
}

func TestLocalProviders(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID

	// A server on this computer takes an optional key and opens its port to the sandboxes.
	local := createProvider(t, h, env, `{"name":"Local","kind":"openai_compatible","baseUrl":"http://localhost:4532/v1","model":"qwen3-coder"}`)
	if local.State != "ready" || local.SecretID != "" || local.BaseURL != "http://localhost:4532/v1" {
		t.Fatalf("keyless local provider: %+v", local)
	}
	if ports := decode[[]int](t, do(h, "GET", base+"/host-ports", "")); !slices.Equal(ports, []int{4532}) {
		t.Fatalf("host ports %v; want 4532 opened", ports)
	}
	keyed := createProvider(t, h, env, `{"name":"Keyed","kind":"openai_compatible","apiKey":"k","baseUrl":"http://127.0.0.1:4532","model":"m"}`)
	if keyed.SecretID == "" || !slices.Equal(keyed.Hosts, []string{"host.studio.internal"}) {
		t.Fatalf("keyed local provider: %+v", keyed)
	}
	if ports := decode[[]int](t, do(h, "GET", base+"/host-ports", "")); !slices.Equal(ports, []int{4532}) {
		t.Fatalf("host ports %v; want 4532 once", ports)
	}

	// The key comes off again, and a key-optional provider stays ready.
	rec := do(h, "PUT", base+"/providers/"+keyed.ID, `{"removeKey":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove key: %d %s", rec.Code, rec.Body)
	}
	if p := decode[ProviderView](t, rec); p.SecretID != "" || p.State != "ready" {
		t.Fatalf("removed key: %+v", p)
	}
	if rec := do(h, "PUT", base+"/providers/"+keyed.ID, `{"removeKey":true,"apiKey":"x"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("remove and add a key: %d %s", rec.Code, rec.Body)
	}
	openai := createProvider(t, h, env, `{"name":"openai","kind":"openai_api","apiKey":"k"}`)
	if rec := do(h, "PUT", base+"/providers/"+openai.ID, `{"removeKey":true}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("remove a needed key: %d %s", rec.Code, rec.Body)
	}

	// A server on the local network is reached over http, without a key, through the local network list.
	if rec := do(h, "POST", base+"/providers", `{"name":"x","kind":"openai_compatible","apiKey":"k","baseUrl":"http://192.168.1.20:8080/v1","model":"m"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("key across the network: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base+"/private-hosts", `{"hosts":[{"host":"192.168.1.20"}]}`); rec.Code != http.StatusOK {
		t.Fatalf("set private hosts: %d %s", rec.Code, rec.Body)
	}
	createProvider(t, h, env, `{"name":"NAS","kind":"openai_compatible","baseUrl":"http://192.168.1.20:8080/v1","model":"m"}`)
	createProvider(t, h, env, `{"name":"GPU","kind":"openai_compatible","baseUrl":"http://gpu.home.arpa:8000","model":"m"}`)
	list := decode[[]store.PrivateHost](t, do(h, "GET", base+"/private-hosts", ""))
	want := []store.PrivateHost{{Host: "192.168.1.20", Ports: []int{80, 443, 8080}}, {Host: "gpu.home.arpa", Ports: []int{8000}}}
	if len(list) != len(want) {
		t.Fatalf("private hosts %+v; want %+v", list, want)
	}
	for i := range want {
		if list[i].Host != want[i].Host || !slices.Equal(list[i].Ports, want[i].Ports) {
			t.Fatalf("private hosts %+v; want %+v", list, want)
		}
	}

	// Moving a keyed provider onto the local network takes its key off first.
	if rec := do(h, "PUT", base+"/providers/"+local.ID, `{"apiKey":"k2"}`); rec.Code != http.StatusOK {
		t.Fatalf("add key: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base+"/providers/"+local.ID, `{"baseUrl":"http://192.168.1.21:8080"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("keyed provider to the local network: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base+"/providers/"+local.ID, `{"baseUrl":"http://192.168.1.21:8080","removeKey":true}`); rec.Code != http.StatusOK {
		t.Fatalf("move to the local network without the key: %d %s", rec.Code, rec.Body)
	}
}
