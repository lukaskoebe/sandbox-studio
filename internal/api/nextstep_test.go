package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The level is set on the teammate, off drops the step that waits, and only raising it needs a
// passkey check on a paired device.
func TestOnItsOwn(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	s.NextSteps = &nextstep.Service{Store: s.Store, Bus: s.Bus}
	s.Integrations = append(s.Integrations, s.NextSteps)
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if tm.OnItsOwn != store.OwnOff || tm.OwnTurns != store.DefaultOwnTurns {
		t.Fatalf("a new teammate: %q, %d", tm.OnItsOwn, tm.OwnTurns)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "iris-1", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: tm.ID, Harness: "claude", Title: "Imports"})
	if err != nil {
		t.Fatal(err)
	}
	base := testOrigin + "/api/environments/" + env.ID
	url := base + "/teammates/" + tm.ID + "/on-its-own"
	set := func(body string, want int) store.Teammate {
		t.Helper()
		rec := do(h, "PUT", url, body)
		if rec.Code != want {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
		if want != http.StatusOK {
			return store.Teammate{}
		}
		return decode[store.Teammate](t, rec)
	}
	set(`{"level":"always"}`, http.StatusUnprocessableEntity)
	set(`{"turns":0}`, http.StatusUnprocessableEntity)
	set(`{"turns":101}`, http.StatusUnprocessableEntity)
	if got := set(`{"turns":3}`, http.StatusOK); got.OnItsOwn != store.OwnOff || got.OwnTurns != 3 {
		t.Fatalf("turns alone: %+v", got)
	}
	if got := set(`{"level":"suggests"}`, http.StatusOK); got.OnItsOwn != store.OwnSuggests || got.OwnTurns != 3 {
		t.Fatalf("suggests: %+v", got)
	}

	// A proposed step is a card, which off closes.
	var handle func(context.Context, store.Sandbox, json.RawMessage) (any, error)
	for _, tool := range s.Integrations.Tools() {
		if tool.Def.Name == agentcall.NextTool.Name {
			handle = tool.Handle
		}
	}
	if handle == nil {
		t.Fatal("next_step isn't served")
	}
	if _, err := handle(agentproto.WithCallerChat(ctx, c.ID), sb, json.RawMessage(`{"title":"Look at the import"}`)); err != nil {
		t.Fatal(err)
	}
	cards := decode[[]ApprovalView](t, do(h, "GET", base+"/approvals?status=pending", ""))
	if len(cards) != 1 || cards[0].NextStep == nil || cards[0].NextStep.Title != "Look at the import" || cards[0].Proposed == nil {
		t.Fatalf("cards %+v", cards)
	}
	if got := ApprovalSummary(cards[0]); got != "Proposes a next step: Look at the import" {
		t.Errorf("summary %q", got)
	}
	rec := do(h, "DELETE", url, "")
	if rec.Code != http.StatusOK || decode[store.Teammate](t, rec).OnItsOwn != store.OwnOff {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	if cards := decode[[]ApprovalView](t, do(h, "GET", base+"/approvals?status=pending", "")); len(cards) != 0 {
		t.Fatalf("cards after off: %+v", cards)
	}

	if TierOf("setTeammateOnItsOwn") != remote.StepUp || TierOf("stopTeammateOnItsOwn") != remote.Steer {
		t.Error("tiers: raising it must need a passkey check, switching it off none")
	}
	if k, ok := s.Integrations.Kind(nextstep.Kind); !ok || !k.NoWait {
		t.Error("a proposed step holds up scheduled runs")
	}
	var _ integrations.Integration = s.NextSteps
}
