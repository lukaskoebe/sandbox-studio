package agentmem

import (
	"errors"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Studio's own model: automatic takes the oldest teammate's, Off none, and a chosen provider is
// used even with no teammate on it. A Claude subscription that signs in on its computer can't
// be chosen.
func TestStudioModelChoice(t *testing.T) {
	f := newFixture(t)
	using := func() string {
		t.Helper()
		p, ok, err := EnvironmentUtility(f.ctx, f.st, f.env)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return ""
		}
		return p.ID
	}
	if got := using(); got != "anth" {
		t.Fatalf("automatic uses %q, want anth", got)
	}
	if err := SetStudioModel(f.ctx, f.st, f.env, StudioModelOff); err != nil {
		t.Fatal(err)
	}
	if got := using(); got != "" {
		t.Fatalf("off uses %q", got)
	}

	if _, err := f.st.CreateProvider(f.ctx, store.Provider{ID: "term", EnvironmentID: f.env, Name: "plan", Kind: "claude_terminal"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := SetStudioModel(f.ctx, f.st, f.env, "term"); !errors.Is(err, ErrNotStudioModel) {
		t.Fatalf("choosing a terminal-only subscription: %v", err)
	}

	if _, err := f.st.CreateProvider(f.ctx, store.Provider{ID: "oai", EnvironmentID: f.env, Name: "openai", Kind: "openai_api"},
		&store.Secret{ID: "sec2", Name: "openai-key", Sealed: []byte("x"), Hosts: []string{"api.openai.com"}, Placeholder: "studio-1"}); err != nil {
		t.Fatal(err)
	}
	if err := SetStudioModel(f.ctx, f.st, f.env, "oai"); err != nil {
		t.Fatal(err)
	}
	if got := using(); got != "oai" {
		t.Fatalf("chosen uses %q, want oai", got)
	}
	if choice, _ := StudioModelChoice(f.ctx, f.st, f.env); choice != "oai" {
		t.Fatalf("choice %q", choice)
	}
	if err := SetStudioModel(f.ctx, f.st, f.env, StudioModelAuto); err != nil {
		t.Fatal(err)
	}
	if got := using(); got != "anth" {
		t.Fatalf("automatic again uses %q", got)
	}
}

// A terminal-only teammate's memory learns with Studio's own model, and not at all while it
// is off.
func TestTerminalOnlyTeammateLearnsWithStudiosModel(t *testing.T) {
	f := newFixture(t)
	if _, err := f.st.CreateProvider(f.ctx, store.Provider{ID: "term", EnvironmentID: f.env, Name: "plan", Kind: "claude_terminal"}, nil); err != nil {
		t.Fatal(err)
	}
	cy, err := f.st.CreateTeammate(f.ctx, store.Teammate{EnvironmentID: f.env, Name: "cy", Harness: "claude", ProviderID: "term"})
	if err != nil {
		t.Fatal(err)
	}
	d := &dreamer{s: f.svc, env: f.env, r: &DreamRun{Scope: "teammate:" + cy.ID}}
	d.setupJudge(f.ctx)
	if d.llm == nil || d.noJudge != "" {
		t.Fatalf("automatic: no judge (%s)", d.noJudge)
	}
	if err := SetStudioModel(f.ctx, f.st, f.env, StudioModelOff); err != nil {
		t.Fatal(err)
	}
	d = &dreamer{s: f.svc, env: f.env, r: &DreamRun{Scope: "teammate:" + cy.ID}}
	d.setupJudge(f.ctx)
	if d.llm != nil || d.noJudge == "" {
		t.Fatal("off: a judge")
	}
}
