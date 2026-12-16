package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/fallback"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A fallback is a model of a provider that runs the teammate's harness. A turn that fails while
// the provider is at its limit goes on with it, every chat starts on it until the limit resets,
// and the user can end that.
func TestTeammateFallback(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	s.Guest = &fakeGuest{}
	now := time.Now()
	s.Answers = &fallback.Watch{}
	env := newEnvironment(t, s, "work")
	provider := func(body string) ProviderView { return createProvider(t, h, env, body) }
	main := provider(`{"name":"Main","kind":"openai_api","apiKey":"` + providerKey + `"}`)
	other := provider(`{"name":"Other","kind":"openai_api","apiKey":"` + providerKey + `2"}`)
	claude := provider(`{"name":"Claude","kind":"anthropic_api","apiKey":"` + providerKey + `3"}`)
	rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/teammates", `{"name":"Ada","harness":"codex","providerId":"`+main.ID+`","model":"big","models":["mid"]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
	}
	ada := decode[store.Teammate](t, rec)
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "ada-dev", CPUs: 1, TeammateID: ada.ID})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: ada.ID, Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.FallBack(ctx, c, "429 rate limit", false); ok {
		t.Fatal("went on without a fallback")
	}

	url := testOrigin + "/api/environments/" + env.ID + "/teammates/" + ada.ID + "/fallback"
	for body, says := range map[string]string{
		`{"providerId":"` + claude.ID + `","model":"x"}`: "can't run codex",
		`{"providerId":"` + other.ID + `","model":""}`:   "choose the model",
		`{"providerId":"` + main.ID + `","model":"big"}`: "runs on already",
		`{"providerId":"nope","model":"x"}`:              "no such AI provider",
	} {
		if rec := do(h, "PUT", url, body); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), says) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := do(h, "PUT", url, `{"providerId":"`+other.ID+`","model":"small"}`); rec.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}

	if _, ok := s.FallBack(ctx, c, "unknown model", false); ok {
		t.Fatal("went on though the provider serves")
	}
	if l, err := s.ChatLaunch(ctx, sb, "mid"); err != nil || l.Provider != main.ID || l.Model != "mid" || l.Fallback || !l.Alone {
		t.Fatalf("before: %+v, %v", l, err)
	}
	s.Answers.Answered(env.ID, sb.ID, "api.openai.com", "/v1/responses", 429, http.Header{"Retry-After": {"7200"}})
	sw, ok := s.FallBack(ctx, c, "stream error", false)
	if !ok || sw.Launch.Provider != other.ID || sw.Launch.Model != "small" || !sw.Launch.Fallback || sw.Launch.Env["OPENAI_API_KEY"] != other.Placeholder ||
		!strings.HasPrefix(sw.Text, "Main reached its limit. Going on with small of Other, until ") {
		t.Fatalf("goes on with %+v, %v", sw, ok)
	}
	if l, err := s.ChatLaunch(ctx, sb, "mid"); err != nil || l.Provider != other.ID || l.Model != "small" {
		t.Fatalf("another chat meanwhile: %+v, %v", l, err)
	}
	got := decode[FallbackView](t, do(h, "GET", url, ""))
	if got.Until == nil || got.Until.Sub(now) < 2*time.Hour-time.Minute || got.Reason != "Main reached its limit" {
		t.Fatalf("in use: %+v", got)
	}

	// A second chat that Studio stopped goes on too, though the provider's failures are forgotten.
	s.Answers = &fallback.Watch{}
	if sw, ok := s.FallBack(ctx, c, "Main isn't answering", true); !ok || sw.Launch.Provider != other.ID {
		t.Fatalf("a second chat: %+v, %v", sw, ok)
	}
	// Another model of the teammate's own is tried at once; its name changes nothing.
	mate := testOrigin + "/api/environments/" + env.ID + "/teammates/" + ada.ID
	for _, x := range []struct {
		name, model string
		used        bool
	}{{"Ada L", "big", true}, {"Ada L", "bigger", false}, {"Ada", "big", false}} {
		if rec := do(h, "PUT", mate, `{"name":"`+x.name+`","harness":"codex","providerId":"`+main.ID+`","model":"`+x.model+`","models":["mid"]}`); rec.Code != http.StatusOK {
			t.Fatalf("change: %d %s", rec.Code, rec.Body)
		}
		if got := decode[FallbackView](t, do(h, "GET", url, "")); (got.Until != nil) != x.used {
			t.Fatalf("after %+v: %+v", x, got)
		}
	}
	if l, err := s.ChatRelaunch(ctx, env.ID, c.ID, "mid"); err != nil || l.Model != "mid" || l.Asked != "mid" {
		t.Fatalf("a run's own model: %+v, %v", l, err)
	}

	// So is one from the teammate's settings repository.
	if err := s.Store.UseTeammateFallback(ctx, ada.ID, time.Now().Add(time.Hour), "a limit"); err != nil {
		t.Fatal(err)
	}
	row, err := s.Store.Teammate(ctx, env.ID, ada.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.Model = "bigger"
	if _, err := s.Store.SetTeammateRepoSettings(ctx, row); err != nil {
		t.Fatal(err)
	}
	if got := decode[FallbackView](t, do(h, "GET", url, "")); got.Until != nil {
		t.Fatalf("after the repository changed the model: %+v", got)
	}
	// Without a model of its own a Codex chat couldn't go back.
	row.Model = ""
	if err := s.checkFallback(ctx, row, store.Fallback{ProviderID: other.ID, Model: "small"}); err == nil || !strings.Contains(err.Error(), "choose the model of Ada first") {
		t.Fatalf("without a model: %v", err)
	}
	row.Model = "big"
	if _, err := s.Store.SetTeammateRepoSettings(ctx, row); err != nil {
		t.Fatal(err)
	}

	if got := decode[FallbackView](t, do(h, "DELETE", url+"/use", "")); got.Until != nil || got.Model != "small" {
		t.Fatalf("ended: %+v", got)
	}
	if l, err := s.ChatLaunch(ctx, sb, ""); err != nil || l.Provider != main.ID || l.ModelName != "big" {
		t.Fatalf("after: %+v, %v", l, err)
	}
	if err := s.Store.DeleteProvider(ctx, env.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if got := decode[FallbackView](t, do(h, "GET", url, "")); got.ProviderID != "" {
		t.Fatalf("its provider is gone: %+v", got)
	}
}
