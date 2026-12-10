package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/souls"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A soul proposal shows on the inbox with the soul as it is now, and the user's edit of it is
// what Studio saves; the teammate's settings then read the new soul.
func TestSoulChangeApproval(t *testing.T) {
	h, s := newTestServer(t)
	s.Integrations = integrations.Set{&souls.Service{Store: s.Store, Bus: s.Bus, Log: s.Log}}
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID
	ctx := t.Context()
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude", Soul: "Careful."})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api", CPUs: 1, TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := s.Integrations.Tool(agentproto.MethodSoulPropose)
	if !ok {
		t.Fatal("no soul_propose tool")
	}
	res, err := tool.Handle(ctx, sb, json.RawMessage(`{"soul":"Careful and kind.","reason":"You asked for kinder reviews."}`))
	if err != nil {
		t.Fatal(err)
	}
	id := res.(map[string]any)["approval"].(string)

	rec := do(h, "GET", base+"/approvals?status=pending", "")
	views := decode[[]ApprovalView](t, rec)
	if len(views) != 1 || views[0].SoulChange == nil || views[0].SoulChange.Current == nil ||
		*views[0].SoulChange.Current != "Careful." || views[0].SoulChange.Soul != "Careful and kind." {
		t.Fatalf("inbox: %s", rec.Body)
	}
	// The card's frame: what it changes in the environment file, as lines of it.
	if p := views[0].Proposed; p == nil || p.Path != "teammates.ada.instructions" || p.Verb != approvals.Changes || p.By != "Ada" ||
		!p.Editable || len(p.Patch) != 5 || p.Patch[4].Op != approvals.PatchAdd || p.Patch[4].Text != "      Careful and kind." {
		t.Fatalf("proposal: %s", rec.Body)
	}
	// Once the user changed the instructions, saving the proposal as it is is a conflict.
	now, _ := s.Store.Teammate(ctx, env.ID, tm.ID)
	now.Soul = "Careful. Brief."
	if _, err := s.Store.UpdateTeammate(ctx, now); err != nil {
		t.Fatal(err)
	}
	rec = do(h, "GET", base+"/approvals?status=pending", "")
	if p := decode[[]ApprovalView](t, rec)[0].Proposed; p == nil || p.Stale == "" {
		t.Fatalf("a stale proposal: %s", rec.Body)
	}
	if rec := do(h, "POST", base+"/approvals/"+id+"/decide", `{"action":"allow"}`); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "instructions changed after Ada proposed this") {
		t.Fatalf("saving a stale proposal as it is: %d %s", rec.Code, rec.Body)
	}
	big, _ := json.Marshal(map[string]any{"action": "allow", "soul": strings.Repeat("a", 16385)})
	if rec := do(h, "POST", base+"/approvals/"+id+"/decide", string(big)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("too large an edit: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/approvals/"+id+"/decide", `{"action":"allow","soul":"Careful, kind, brief."}`); rec.Code != http.StatusOK {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "GET", base+"/teammates/"+tm.ID, "")
	if got := decode[store.Teammate](t, rec); got.Soul != "Careful, kind, brief." {
		t.Fatalf("teammate: %s", rec.Body)
	}
	rec = do(h, "GET", base+"/approvals?status=approved", "")
	if views := decode[[]ApprovalView](t, rec); len(views) != 1 || views[0].SoulChange.State != souls.Saved ||
		!views[0].SoulChange.Edited || views[0].SoulChange.Current != nil || views[0].Proposed == nil || len(views[0].Proposed.Patch) != 0 {
		t.Fatalf("activity: %s", rec.Body)
	}
}
