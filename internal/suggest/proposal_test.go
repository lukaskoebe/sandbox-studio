package suggest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// patch is a proposal's patch as text: its added and removed lines marked, the path's keys and
// what stays as they are.
func patch(p *approvals.ProposedChange) string {
	var b strings.Builder
	for _, l := range p.Patch {
		mark := map[string]string{approvals.PatchAdd: "+", approvals.PatchDel: "-", approvals.PatchSkip: "…"}[l.Op]
		if mark == "" {
			mark = " "
		}
		b.WriteString(strings.TrimRight(mark+l.Text, " ") + "\n")
	}
	return b.String()
}

func (f *fixture) proposed(t *testing.T, a store.Approval) *approvals.ProposedChange {
	t.Helper()
	// Read again: what a proposal says follows what became of it.
	a, err := f.svc.Store.Approval(context.Background(), a.EnvironmentID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := integrations.Set{f.svc}.Proposed(context.Background(), a)
	if p == nil {
		t.Fatalf("%s proposes nothing", a.Kind)
	}
	return p
}

// A suggested rule is a proposal for network.rules: its frame names who proposed it, shows
// the change as lines of the environment file beside the host's other rules, and says once
// those changed.
func TestARuleSuggestionIsAProposal(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: f.sb.EnvironmentID, TeammateID: f.sb.TeammateID, Host: "api.example.com",
		Ports: []int{80}, Action: store.ActionDeny}); err != nil {
		t.Fatal(err)
	}
	a := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "ports": "443", "reason": "The release job reads the changelog."})
	p := f.proposed(t, a)
	if p.What != "Network rule" || p.Verb != approvals.Adds || p.Path != "network.rules" || p.By != "Atlas" || p.On != "web-app" ||
		!p.Editable || !p.Again || p.Stale != "" {
		t.Fatalf("proposal %+v", p)
	}
	want := ` network:
   rules:
     - host: api.example.com
       ports: [80]
       action: deny
       teammate: Atlas
+    - host: api.example.com
+      ports: [443]
+      computer: web-app
`
	if got := patch(p); got != want {
		t.Fatalf("patch:\n%s\nwant:\n%s", got, want)
	}

	// The user removes the other rule: the proposal says it can't be applied as it is.
	for _, r := range f.rules(t, "api.example.com") {
		if err := f.svc.Store.DeleteRule(ctx, f.sb.EnvironmentID, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	if p = f.proposed(t, a); p.Stale == "" || !strings.Contains(patch(p), "+    - host: api.example.com") || strings.Contains(patch(p), "deny") {
		t.Fatalf("after the rules changed: %+v\n%s", p, patch(p))
	}

	// Decided, it names the change only.
	if err := f.decide(t, a, integrations.Decision{Action: integrations.Deny}); err != nil {
		t.Fatal(err)
	}
	if p = f.proposed(t, a); p.Path != "network.rules" || p.Verb != approvals.Adds || len(p.Patch) != 0 || p.Editable || p.Again || p.Stale != "" {
		t.Fatalf("a declined proposal: %+v", p)
	}
}

func TestRuleChangeDeleteAndToolPolicyAreProposals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: f.sb.EnvironmentID, SandboxID: f.sb.ID, Host: "api.example.com",
		Ports: []int{443}, Action: store.ActionAllow}); err != nil {
		t.Fatal(err)
	}
	change := f.mustCall(t, "suggest_rule_change", map[string]any{"host": "api.example.com", "ports": "443,8443", "reason": "The staging API listens on 8443."})
	p := f.proposed(t, change)
	want := ` network:
   rules:
     - host: api.example.com
-      ports: [443]
+      ports: [443, 8443]
       computer: web-app
`
	if p.Verb != approvals.Changes || !p.Editable || patch(p) != want {
		t.Fatalf("a change: %+v\n%s", p, patch(p))
	}
	del := f.mustCall(t, "suggest_rule_delete", map[string]any{"host": "api.example.com", "reason": "The job no longer calls it."})
	p = f.proposed(t, del)
	want = ` network:
   rules:
-    - host: api.example.com
-      ports: [443]
-      computer: web-app
`
	if p.Verb != approvals.Removes || p.Editable || patch(p) != want {
		t.Fatalf("a delete: %+v\n%s", p, patch(p))
	}

	tool := f.mustCall(t, "suggest_tool_policy", map[string]any{"server": "chat", "tool": "send_message", "policy": "allow", "reason": "Each message waits for you."})
	p = f.proposed(t, tool)
	want = ` mcp:
   servers:
     chat:
       tools:
-        send_message: review
+        send_message: allow
`
	if p.What != "Tool policy" || p.Verb != approvals.Changes || p.Path != "mcp.servers.chat.tools" || p.Editable || patch(p) != want {
		t.Fatalf("a tool policy: %+v\n%s", p, patch(p))
	}

	note := f.mustCall(t, "suggest_tool_note", map[string]any{"server": "chat", "tool": "send_message", "note": "Always write in English.", "reason": "The team reads English."})
	p = f.proposed(t, note)
	want = ` mcp:
   servers:
     chat:
       tools:
         send_message:
+          note: Always write in English.
`
	if p.What != "Tool note" || p.Verb != approvals.Adds || p.Path != "mcp.servers.chat.tools.send_message.note" || !p.Editable || patch(p) != want {
		t.Fatalf("a tool note: %+v\n%s", p, patch(p))
	}
	if err := f.svc.Store.SetMCPToolNote(ctx, f.mcp.ID, "send_message", "Be brief.", store.MCPNoteManual); err != nil {
		t.Fatal(err)
	}
	if p = f.proposed(t, note); p.Verb != approvals.Changes || p.Editable || p.Stale == "" {
		t.Fatalf("a tool note once the note changed: %+v", p)
	}
}

// Edit first: the user changes a suggested rule's ports, whom it is for, its method, path and
// note before applying it. Its host and action stay the suggestion's.
func TestAnEditedRuleIsApplied(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "ports": "443", "reason": "Needed."})
	k, _ := integrations.Set{f.svc}.Kind(a.Kind)
	if _, ok := k.Options.(Options); !ok {
		t.Fatalf("a suggested rule takes no options: %T", k.Options)
	}
	if k, _ := (integrations.Set{f.svc}).Kind(KindRuleDelete); k.Options != nil {
		t.Fatal("a suggested delete takes options")
	}
	edit := Options{Rule: &EditedRule{Ports: []int{443, 8443}, Scope: ScopeTeammate, Method: "GET", PathPrefix: "/v1/*", Note: "Read only"}}
	if err := f.decide(t, a, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(edit)}); err != nil {
		t.Fatal(err)
	}
	rules := f.rules(t, "api.example.com")
	if len(rules) != 1 {
		t.Fatalf("rules %+v", rules)
	}
	r := rules[0]
	if r.SandboxID != "" || r.TeammateID != f.sb.TeammateID || len(r.Ports) != 2 || r.Method != "GET" || r.PathPrefix != "/v1/*" ||
		r.Note != "Read only" || r.Action != store.ActionAllow {
		t.Fatalf("the rule applied: %+v", r)
	}
	a, _ = f.svc.Store.Approval(ctx, a.EnvironmentID, a.ID)
	p, _ := Read(a)
	if !p.Edited || p.State != Applied || p.Rule.Scope != ScopeTeammate || p.Title != "Allow api.example.com:443,8443 (GET /v1/*) for Atlas's computers" {
		t.Fatalf("payload after an edited apply: %+v", p)
	}
	out, _, _ := f.svc.outcome(ctx, a)
	if out["edited"] != true || !strings.Contains(out["message"].(string), "edited your suggestion") {
		t.Fatalf("outcome %v", out)
	}

	// An edit is still refused once the host's rules moved, and a delete has no rule to edit.
	b := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "cdn.example.com", "reason": "Needed."})
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: f.sb.EnvironmentID, Host: "cdn.example.com", Action: store.ActionDeny}); err != nil {
		t.Fatal(err)
	}
	err := f.decide(t, b, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(Options{Rule: &EditedRule{Scope: ScopeComputer}})})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("an edited apply on moved rules: %v", err)
	}
	del := f.mustCall(t, "suggest_rule_delete", map[string]any{"host": "api.example.com", "for": "teammate", "reason": "No longer needed."})
	err = f.decide(t, del, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(edit)})
	if !errors.Is(err, integrations.ErrAction) {
		t.Fatalf("an edit of a delete: %v", err)
	}
}

// An agent takes back its own waiting suggestion: the card closes as withdrawn and nothing
// changes. Another teammate's computer can't, and a decided one stays as it is.
func TestAnAgentWithdrawsItsSuggestion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "ports": "443", "reason": "Needed."})
	// The teammate's other computer may: the suggestion is the teammate's.
	stranger, err := f.svc.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: f.sb.EnvironmentID, Name: "elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.withdraw(ctx, stranger, []byte(`{"approval":"`+a.ID+`"}`)); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "isn't yours") {
		t.Fatalf("another computer withdrew it: %v", err)
	}
	out, err := f.call(t, "suggest_withdraw", map[string]any{"approval": a.ID})
	if err != nil || out["status"] != Withdrawn {
		t.Fatalf("withdraw: %v %v", out, err)
	}
	a, _ = f.svc.Store.Approval(ctx, a.EnvironmentID, a.ID)
	p, _ := Read(a)
	if a.Status != store.StatusDismissed || p.State != Withdrawn || len(f.rules(t, "api.example.com")) != 0 {
		t.Fatalf("after withdraw: %s %+v", a.Status, p)
	}
	if res, settled, _ := f.svc.outcome(ctx, a); !settled || res["status"] != Withdrawn {
		t.Fatalf("outcome %v", res)
	}
	if _, err := f.call(t, "suggest_withdraw", map[string]any{"approval": a.ID}); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "no longer waits") {
		t.Fatalf("withdrawing it twice: %v", err)
	}
	if _, err := f.call(t, "suggest_withdraw", map[string]any{"approval": "nope"}); !integrations.IsToolError(err) {
		t.Fatalf("withdrawing nothing: %v", err)
	}
}

// A rule to add that existing rules already cover is no suggestion: the agent hears which rule
// covers it. One that becomes covered while it waits says so on its card.
func TestACoveredRuleIsNoSuggestion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	env := f.sb.EnvironmentID
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: env, Host: "*.example.com", Ports: []int{443}, Action: store.ActionAllow}); err != nil {
		t.Fatal(err)
	}
	_, err := f.call(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "ports": "443", "reason": "Needed."})
	toolErr(t, err, "the rule for *.example.com (port 443, for the environment) already allows it")
	// Another port, any port, the opposite action and a rule for the teammate that only the
	// computer has are not covered.
	f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "ports": "443,8443", "reason": "Needed."})
	f.mustCall(t, "suggest_rule_add", map[string]any{"host": "any.example.com", "reason": "Needed."})
	f.mustCall(t, "suggest_rule_add", map[string]any{"host": "no.example.com", "ports": "443", "action": "deny", "reason": "Needed."})
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: env, SandboxID: f.sb.ID, Host: "db.example.net", Action: store.ActionAllow}); err != nil {
		t.Fatal(err)
	}
	_, err = f.call(t, "suggest_rule_add", map[string]any{"host": "db.example.net", "ports": "5432", "reason": "Needed."})
	toolErr(t, err, "for this computer) already allows it")
	a := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "db.example.net", "ports": "5432", "for": "teammate", "reason": "Needed."})
	// A rule for a time doesn't cover: the suggestion would outlast it.
	soon := time.Now().Add(time.Hour)
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: env, Host: "tmp.example.org", Action: store.ActionAllow, ExpiresAt: &soon}); err != nil {
		t.Fatal(err)
	}
	f.mustCall(t, "suggest_rule_add", map[string]any{"host": "tmp.example.org", "reason": "Needed."})

	// The user allows the host for the teammate meanwhile: the waiting card says it is covered.
	if v, err := View(ctx, f.svc.Store, a); err != nil || v.Now.Covered != "" {
		t.Fatalf("covered too early: %+v %v", v.Now, err)
	}
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: env, Host: "*.example.net", Action: store.ActionAllow}); err != nil {
		t.Fatal(err)
	}
	v, err := View(ctx, f.svc.Store, a)
	if err != nil || v.Now.Covered != "Already covered: the rule for *.example.net (any port, for the environment) already allows it." {
		t.Fatalf("covered: %+v %v", v.Now, err)
	}
	// Before has the rule that covers it beside the host's own, not "no rule".
	if n := len(v.Now.Rules); n != 2 || v.Now.Rules[n-1].Host != "*.example.net" {
		t.Fatalf("rules now: %+v", v.Now.Rules)
	}
}
