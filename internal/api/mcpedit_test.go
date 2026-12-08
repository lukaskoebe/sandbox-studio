package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/souls"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Allow with changes is an MCP call's only: another card's edit has its own field on decide,
// and an empty patch is no edit. (internal/mcp's tests apply and check the patches.)
func TestAllowEditedOnlyMCPCalls(t *testing.T) {
	h, s := newTestServer(t)
	s.Integrations = integrations.Set{&souls.Service{Store: s.Store, Bus: s.Bus, Log: s.Log}}
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID
	ctx := t.Context()
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Atlas", Harness: "claude", Soul: "Careful."})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api", CPUs: 1, TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	tool, _ := s.Integrations.Tool(agentproto.MethodSoulPropose)
	res, err := tool.Handle(ctx, sb, json.RawMessage(`{"soul":"Careful and kind.","reason":"Kinder reviews."}`))
	if err != nil {
		t.Fatal(err)
	}
	id := res.(map[string]any)["approval"].(string)
	patch := `{"patch":[{"op":"replace","path":"/soul","value":"x"}]}`
	if rec := do(h, "POST", base+"/approvals/"+id+"/allow-edited", patch); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a soul's card: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/approvals/"+id+"/allow-edited", `{"patch":[]}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("an empty patch: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/approvals/nope/allow-edited", patch); rec.Code != http.StatusNotFound {
		t.Fatalf("no such card: %d %s", rec.Code, rec.Body)
	}
	if a, _ := s.Store.Approval(ctx, env.ID, id); a.Status != store.StatusPending {
		t.Fatalf("the soul's card was decided: %s", a.Status)
	}
}
