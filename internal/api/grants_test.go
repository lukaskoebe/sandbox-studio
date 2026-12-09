package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestGrants: one list holds what stays answered across kinds, with the names of whom it
// covers, and one call takes any of it back.
func TestGrants(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	sb := newSandbox(t, s, env, "dev")
	base := testOrigin + "/api/environments/" + env.ID

	// A rule from the Rules page, and one for the sandbox from an answer for a time.
	if rec := do(h, "POST", base+"/rules", `{"host":"*.example.com","ports":[443],"action":"deny"}`); rec.Code != http.StatusCreated {
		t.Fatalf("rule: %d %s", rec.Code, rec.Body)
	}
	payload, _ := json.Marshal(map[string]any{"host": "api.example.org", "port": 443, "sandboxName": sb.Name})
	a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env.ID, SandboxID: sb.ID, Kind: "network", Subject: "api.example.org:443", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if rec := do(h, "POST", base+"/approvals/"+a.ID+"/decide", `{"action":"allow","lifetime":"30m","scope":"sandbox"}`); rec.Code != http.StatusOK {
		t.Fatalf("decide: %d %s", rec.Code, rec.Body)
	}

	list := decode[[]approvals.Grant](t, do(h, "GET", base+"/grants", ""))
	if len(list) != 2 {
		t.Fatalf("grants: %+v", list)
	}
	var timed, deny approvals.Grant
	for _, g := range list {
		if g.Source != "rule" || g.Kind != "network" {
			t.Errorf("grant %+v", g)
		}
		if g.Effect == "deny" {
			deny = g
		} else {
			timed = g
		}
	}
	if deny.What != "*.example.com:443" || deny.Scope != "environment" || deny.Lifetime != "always" || deny.Origin != "manual" {
		t.Errorf("the page's rule: %+v", deny)
	}
	if timed.What != "api.example.org:80,443" || timed.Scope != "sandbox" || timed.Sandbox != "dev" || timed.Lifetime != "time" || timed.ExpiresAt == nil || timed.Origin != "approval" {
		t.Errorf("the answer's rule: %+v", timed)
	}
	if got := decode[[]approvals.Grant](t, do(h, "GET", base+"/grants?kind=mcp.call", "")); len(got) != 0 {
		t.Errorf("grants of another kind: %+v", got)
	}
	if got := decode[[]approvals.Grant](t, do(h, "GET", base+"/grants?source=rule&kind=network", "")); len(got) != 2 {
		t.Errorf("grants of the rules: %+v", got)
	}

	// Taking one back deletes its rule; an ID nobody has, or of a source nobody is, is not found.
	if rec := do(h, "DELETE", base+"/grants?id="+url.QueryEscape(timed.ID), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	if rules, _ := s.Store.Rules(ctx, env.ID); len(rules) != 1 || rules[0].Action != store.ActionDeny {
		t.Fatalf("rules after the revoke: %+v", rules)
	}
	for _, id := range []string{timed.ID, "rule:nope", "nothing:x", "plain"} {
		if rec := do(h, "DELETE", base+"/grants?id="+url.QueryEscape(id), ""); rec.Code != http.StatusNotFound {
			t.Errorf("revoke %q: %d %s", id, rec.Code, rec.Body)
		}
	}
	if rec := do(h, "DELETE", base+"/grants", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("revoke without an ID: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", testOrigin+"/api/environments/nope/grants", ""); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown environment's grants: %d", rec.Code)
	}
}
