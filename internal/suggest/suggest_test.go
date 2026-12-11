package suggest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// pages stands in for internal/api's settings steps: it checks a rule's host and writes what
// it is given with commit, as the pages do.
type pages struct {
	st    *store.Store
	mu    sync.Mutex
	notes []string
	sent  chan struct{}
}

func (p *pages) CheckRule(_ context.Context, _ string, r store.Rule) (store.Rule, error) {
	host, err := policy.ValidPattern(r.Host)
	if err != nil {
		return r, Invalid{err.Error()}
	}
	r.Host = host
	return r, nil
}

func (p *pages) ChangeRule(ctx context.Context, env string, r store.Rule, del bool, commit func(store.Rule, store.Write) error) error {
	if !del {
		var err error
		if r, err = p.CheckRule(ctx, env, r); err != nil {
			return err
		}
	}
	var write store.Write
	switch {
	case del:
		write = func(ctx context.Context, tx store.Tx) error { return store.DeleteRuleTx(ctx, tx, env, r.ID) }
	case r.ID == "":
		r = store.NewRule(r)
		write = func(ctx context.Context, tx store.Tx) error { return store.InsertRuleTx(ctx, tx, r) }
	default:
		write = func(ctx context.Context, tx store.Tx) error { return store.UpdateRuleTx(ctx, tx, r) }
	}
	return commit(r, write)
}

func (p *pages) SetToolPolicy(_ context.Context, _ string, mcpID, tool, policy string, commit func(store.Write) error) error {
	return commit(func(ctx context.Context, tx store.Tx) error {
		return store.SetMCPToolPolicyTx(ctx, tx, mcpID, tool, policy)
	})
}

func (p *pages) SetToolNote(_ context.Context, _ string, mcpID, tool, note string, commit func(store.Write) error) (string, error) {
	return note, commit(func(ctx context.Context, tx store.Tx) error {
		return store.SetMCPToolNoteTx(ctx, tx, mcpID, tool, note, store.MCPNoteSuggestion)
	})
}

func (p *pages) SendNote(_ context.Context, _, chatID, text string, from chat.FromSuggestion) error {
	p.mu.Lock()
	p.notes = append(p.notes, chatID+": "+text+" ("+from.Title+")")
	p.mu.Unlock()
	p.sent <- struct{}{}
	return nil
}

type fixture struct {
	svc   *Service
	pages *pages
	sb    store.Sandbox
	other store.Sandbox // the teammate's other computer
	chat  store.Chat
	mcp   store.MCPServer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	env, err := st.CreateEnvironment(ctx, "Acme")
	must(err)
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Atlas", Harness: "claude"})
	must(err)
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "web-app", TeammateID: tm.ID})
	must(err)
	other, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "docs-site", TeammateID: tm.ID})
	must(err)
	c, err := st.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: tm.ID, Harness: "claude", Title: "Investigate slow build"})
	must(err)
	m, err := st.CreateMCPServer(ctx, store.MCPServer{EnvironmentID: env.ID, Slug: "chat", Title: "Team chat", Source: "custom",
		ServerJSON: json.RawMessage(`{}`), AssignAll: true, Status: "ready"},
		[]store.MCPTool{{Name: "send_message", Def: json.RawMessage(`{"name":"send_message"}`), Hash: "h1", Policy: store.MCPReview, State: store.MCPToolSeen}})
	must(err)
	p := &pages{st: st, sent: make(chan struct{}, 4)}
	svc := &Service{Store: st}
	svc.SetSettings(p)
	return &fixture{svc: svc, pages: p, sb: sb, other: other, chat: c, mcp: m}
}

// call makes a suggest call from f's computer, in its chat.
func (f *fixture) call(t *testing.T, tool string, args map[string]any) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	t2, ok := integrations.Set{f.svc}.Tool(tool)
	if !ok {
		t.Fatalf("no tool %s", tool)
	}
	out, err := t2.Handle(agentproto.WithCallerChat(context.Background(), f.chat.ID), f.sb, raw)
	if err != nil {
		return nil, err
	}
	return out.(map[string]any), nil
}

func (f *fixture) mustCall(t *testing.T, tool string, args map[string]any) store.Approval {
	t.Helper()
	out, err := f.call(t, tool, args)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if out["status"] != "suggested" {
		t.Fatalf("status %v, want suggested", out["status"])
	}
	a, err := f.svc.Store.Approval(context.Background(), f.sb.EnvironmentID, out["approval"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *fixture) decide(t *testing.T, a store.Approval, d integrations.Decision) error {
	t.Helper()
	k, ok := integrations.Set{f.svc}.Kind(a.Kind)
	if !ok {
		t.Fatalf("no kind %s", a.Kind)
	}
	if !k.NoWait {
		t.Errorf("%s: the agent waits on it", a.Kind)
	}
	return k.Decide(context.Background(), a, d)
}

func (f *fixture) rules(t *testing.T, host string) []store.Rule {
	t.Helper()
	list, err := f.svc.Store.RulesOfHost(context.Background(), f.sb.EnvironmentID, host)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func toolErr(t *testing.T, err error, want string) {
	t.Helper()
	if !integrations.IsToolError(err) || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want a tool error with %q", err, want)
	}
}

func TestRuleAddApplies(t *testing.T) {
	f := newFixture(t)
	a := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "API.example.com", "ports": "443", "note": "Build cache",
		"reason": "The build fetches its cache on every run."})
	if a.Kind != KindRuleAdd || a.Status != store.StatusPending || a.Subject != "Atlas suggests: Allow api.example.com:443 for web-app" {
		t.Fatalf("approval %+v", a)
	}
	p, err := Read(a)
	if err != nil {
		t.Fatal(err)
	}
	if p.ChatID != f.chat.ID || p.ChatTitle != "Investigate slow build" || p.TeammateName != "Atlas" || p.Rule.Scope != ScopeComputer || p.Rule.Note != "Build cache" {
		t.Fatalf("payload %+v", p)
	}
	v, err := View(context.Background(), f.svc.Store, a)
	if err != nil || v.Now == nil || len(v.Now.Rules) != 0 || v.Now.Stale != "" || v.Now.Level == "" {
		t.Fatalf("view %+v, %v", v, err)
	}
	if err := f.decide(t, a, integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	rules := f.rules(t, "api.example.com")
	if len(rules) != 1 || rules[0].SandboxID != f.sb.ID || rules[0].Action != store.ActionAllow || len(rules[0].Ports) != 1 || rules[0].Origin != store.OriginManual {
		t.Fatalf("rules %+v", rules)
	}
	a, _ = f.svc.Store.Approval(context.Background(), a.EnvironmentID, a.ID)
	p, _ = Read(a)
	if a.Status != store.StatusApproved || p.State != Applied || p.RuleID != rules[0].ID {
		t.Fatalf("after apply %s %+v", a.Status, p)
	}
	out, settled, err := f.svc.outcome(context.Background(), a)
	if err != nil || !settled || out["status"] != Applied {
		t.Fatalf("outcome %v %v %v", out, settled, err)
	}
}

func TestStaleBaseIsRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "reason": "Needed."})
	// The user adds a rule for the host meanwhile: the card's before is no longer what it showed.
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: f.sb.EnvironmentID, Host: "api.example.com", Action: store.ActionDeny}); err != nil {
		t.Fatal(err)
	}
	v, err := View(ctx, f.svc.Store, a)
	if err != nil || v.Now.Stale == "" || len(v.Now.Rules) != 1 || v.Now.Rules[0].Scope != ScopeEnvironment {
		t.Fatalf("view %+v %v", v.Now, err)
	}
	err = f.decide(t, a, integrations.Decision{Action: integrations.Allow})
	var stale Stale
	if !errors.As(err, &stale) || !errors.Is(err, store.ErrConflict) {
		t.Fatalf("apply: %v, want a stale refusal", err)
	}
	if a, _ = f.svc.Store.Approval(ctx, a.EnvironmentID, a.ID); a.Status != store.StatusPending {
		t.Fatalf("status %s after a refused apply", a.Status)
	}
	if n := len(f.rules(t, "api.example.com")); n != 1 {
		t.Fatalf("%d rules, want the user's only", n)
	}
	// Another computer's rule is no business of this one's.
	b := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "cdn.example.com", "reason": "Needed."})
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: f.sb.EnvironmentID, SandboxID: f.other.ID, Host: "cdn.example.com", Action: store.ActionAllow}); err != nil {
		t.Fatal(err)
	}
	if err := f.decide(t, b, integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatalf("apply with another computer's rule: %v", err)
	}
}

func TestOnePendingPerSubject(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "reason": "Needed."})
	second := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "ports": "443", "reason": "Only HTTPS."})
	first, _ = f.svc.Store.Approval(ctx, first.EnvironmentID, first.ID)
	if !store.Replaced(first) {
		t.Fatalf("first: %s %s, want replaced", first.Status, first.Payload)
	}
	if err := f.decide(t, first, integrations.Decision{Action: integrations.Allow}); err == nil {
		t.Fatal("applied a replaced suggestion")
	}
	// The teammate's scope is another subject.
	third := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "for": "teammate", "reason": "For all."})
	for _, a := range []store.Approval{second, third} {
		if a, _ = f.svc.Store.Approval(ctx, a.EnvironmentID, a.ID); a.Status != store.StatusPending {
			t.Fatalf("%s: %s", a.ID, a.Status)
		}
	}
	p, _ := Read(third)
	if p.Rule.Scope != ScopeTeammate || p.Title != "Allow api.example.com for Atlas's computers" {
		t.Fatalf("teammate rule %+v", p)
	}
}

func TestWaitingCap(t *testing.T) {
	f := newFixture(t)
	for i := range MaxWaiting {
		f.mustCall(t, "suggest_rule_add", map[string]any{"host": string(rune('a'+i)) + ".example.com", "reason": "Needed."})
	}
	_, err := f.call(t, "suggest_rule_add", map[string]any{"host": "z.example.com", "reason": "Needed."})
	toolErr(t, err, "wait for the user already")
	// One that replaces a waiting one goes.
	f.mustCall(t, "suggest_rule_add", map[string]any{"host": "a.example.com", "ports": "443", "reason": "Only HTTPS."})
}

func TestRefusals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"suggest_rule_add", map[string]any{"host": "api.example.com", "reason": "x", "config": map[string]any{}}, "unknown field"},
		{"suggest_rule_add", map[string]any{"host": "api.example.com", "action": "proxy", "reason": "x"}, "the user's alone"},
		{"suggest_rule_add", map[string]any{"host": "*", "reason": "x"}, "security level"},
		{"suggest_rule_add", map[string]any{"host": "api.example.com"}, "--reason"},
		{"suggest_rule_add", map[string]any{"host": "api.example.com", "reason": strings.Repeat("x", MaxReason+1)}, "longer"},
		{"suggest_rule_add", map[string]any{"host": "api.example.com", "ports": "http", "reason": "x"}, "--ports"},
		{"suggest_rule_add", map[string]any{"host": "api.example.com", "for": "environment", "reason": "x"}, "--for"},
		{"suggest_rule_change", map[string]any{"host": "nothing.example.com", "ports": "443", "reason": "x"}, "no rule"},
		{"suggest_tool_policy", map[string]any{"server": "chat", "tool": "send_message", "policy": "off", "reason": "x"}, "allow or review"},
		{"suggest_tool_policy", map[string]any{"server": "chat", "tool": "send_message", "policy": "review", "reason": "x"}, "already"},
		{"suggest_tool_policy", map[string]any{"server": "mail", "tool": "send", "policy": "allow", "reason": "x"}, "no MCP server"},
		{"suggest_tool_policy", map[string]any{"server": "chat", "tool": "nope", "policy": "allow", "reason": "x"}, "no tool"},
	} {
		_, err := f.call(t, c.tool, c.args)
		toolErr(t, err, c.want)
	}
	// A proxy rule is the user's alone, to change or delete.
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: f.sb.EnvironmentID, SandboxID: f.sb.ID, Host: "proxy.example.com", Action: store.ActionProxy}); err != nil {
		t.Fatal(err)
	}
	_, err := f.call(t, "suggest_rule_delete", map[string]any{"host": "proxy.example.com", "reason": "x"})
	toolErr(t, err, "the user's alone")
	// A computer without a teammate has no teammate scope.
	lone, err := f.svc.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: f.sb.EnvironmentID, Name: "scratch"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"host": "api.example.com", "for": "teammate", "reason": "x"})
	_, err = f.svc.ruleAdd(ctx, lone, raw)
	toolErr(t, err, "no teammate")
	// Nor does one whose teammate Studio can't find: its rule would be the whole environment's.
	orphan := f.sb
	orphan.TeammateID = "gone"
	_, err = f.svc.ruleAdd(ctx, orphan, raw)
	toolErr(t, err, "teammate is gone")
	if list, _ := f.svc.Store.ApprovalsByKind(ctx, KindRuleAdd, store.StatusPending, 10); len(list) != 0 {
		t.Fatalf("a card without its teammate: %+v", list)
	}
	// A tool whose change waits for the user.
	if err := f.svc.Store.PutMCPTools(ctx, []store.MCPTool{{MCPID: f.mcp.ID, Name: "send_message", Def: json.RawMessage(`{"name":"send_message","x":1}`),
		Hash: "h2", PrevDef: json.RawMessage(`{"name":"send_message"}`), Policy: store.MCPReview, State: store.MCPToolChanged}}); err != nil {
		t.Fatal(err)
	}
	_, err = f.call(t, "suggest_tool_policy", map[string]any{"server": "chat", "tool": "send_message", "policy": "allow", "reason": "x"})
	toolErr(t, err, "changed since")
}

func TestRuleChangeAndDelete(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: f.sb.EnvironmentID, SandboxID: f.sb.ID, Host: "api.example.com", Ports: []int{80}, Action: store.ActionAllow})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.call(t, "suggest_rule_change", map[string]any{"host": "api.example.com", "reason": "x"})
	toolErr(t, err, "as it is")
	a := f.mustCall(t, "suggest_rule_change", map[string]any{"host": "api.example.com", "ports": "443", "reason": "HTTPS only."})
	p, _ := Read(a)
	if p.Before == nil || p.Before.ID != r.ID || p.Rule.Ports[0] != 443 || p.Key != "rule:"+r.ID {
		t.Fatalf("payload %+v", p)
	}
	if err := f.decide(t, a, integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Store.Rule(ctx, r.EnvironmentID, r.ID); len(got.Ports) != 1 || got.Ports[0] != 443 {
		t.Fatalf("rule after change %+v", got)
	}
	// Two rules for the host: the ID tells them apart.
	if _, err := f.svc.Store.CreateRule(ctx, store.Rule{EnvironmentID: f.sb.EnvironmentID, SandboxID: f.sb.ID, Host: "api.example.com", Action: store.ActionDeny,
		Method: "DELETE"}); err != nil {
		t.Fatal(err)
	}
	_, err = f.call(t, "suggest_rule_delete", map[string]any{"host": "api.example.com", "reason": "x"})
	toolErr(t, err, "give --id")
	d := f.mustCall(t, "suggest_rule_delete", map[string]any{"host": "api.example.com", "id": r.ID, "reason": "Not needed any more."})
	if err := f.decide(t, d, integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Store.Rule(ctx, r.EnvironmentID, r.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the rule is still there: %v", err)
	}
}

func TestToolPolicy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.mustCall(t, "suggest_tool_policy", map[string]any{"server": "chat", "tool": "send_message", "policy": "allow", "reason": "Each message waits for you."})
	p, _ := Read(a)
	if p.Tool == nil || p.Tool.Before != store.MCPReview || p.Title != "Allow calls of send_message on Team chat" {
		t.Fatalf("payload %+v", p)
	}
	// The user turns it off meanwhile: Apply refuses.
	if err := f.svc.Store.SetMCPToolPolicy(ctx, f.mcp.ID, "send_message", store.MCPOff); err != nil {
		t.Fatal(err)
	}
	if err := f.decide(t, a, integrations.Decision{Action: integrations.Allow}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("apply after a change: %v", err)
	}
	if err := f.svc.Store.SetMCPToolPolicy(ctx, f.mcp.ID, "send_message", store.MCPReview); err != nil {
		t.Fatal(err)
	}
	if err := f.decide(t, a, integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	if tool, _ := f.svc.Store.MCPTool(ctx, f.mcp.ID, "send_message"); tool.Policy != store.MCPAllow {
		t.Fatalf("policy %s", tool.Policy)
	}
}

func TestDeclineSendsTheNote(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "api.example.com", "reason": "Needed."})
	if err := f.decide(t, a, integrations.Decision{Action: integrations.Deny, Note: "Use the cache mirror instead."}); err != nil {
		t.Fatal(err)
	}
	<-f.pages.sent
	if len(f.pages.notes) != 1 || f.pages.notes[0] != f.chat.ID+": Use the cache mirror instead. (Allow api.example.com for web-app)" {
		t.Fatalf("notes %q", f.pages.notes)
	}
	a, _ = f.svc.Store.Approval(ctx, a.EnvironmentID, a.ID)
	out, settled, err := f.svc.outcome(ctx, a)
	if err != nil || !settled || out["status"] != Declined || out["note"] != "Use the cache mirror instead." {
		t.Fatalf("outcome %v %v %v", out, settled, err)
	}
	if len(f.rules(t, "api.example.com")) != 0 {
		t.Fatal("a declined suggestion added a rule")
	}
	// Dismissing sends nothing.
	b := f.mustCall(t, "suggest_rule_add", map[string]any{"host": "cdn.example.com", "reason": "Needed."})
	if err := f.decide(t, b, integrations.Decision{Action: integrations.Dismiss, Note: "ignored"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.pages.sent:
		t.Fatal("a dismissed suggestion sent a note")
	default:
	}
}

func TestPayloadIsStrict(t *testing.T) {
	if _, err := Read(store.Approval{Payload: json.RawMessage(`{"key":"k","title":"t","extra":1}`)}); err == nil {
		t.Fatal("read a payload with a field it doesn't know")
	}
}

// TestToolNote: an agent suggests a tool's note, which waits for the user: Apply makes it the
// tool's note, an edit first applies the user's words, a note that changed since makes it stale,
// and a decline or withdraw leaves the tool as it was. The agent's note is cleaned and bounded.
func TestToolNote(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	note := func() store.MCPTool {
		t.Helper()
		tool, err := f.svc.Store.MCPTool(ctx, f.mcp.ID, "send_message")
		if err != nil {
			t.Fatal(err)
		}
		return tool
	}
	k, _ := integrations.Set{f.svc}.Kind(KindToolNote)
	if _, ok := k.Options.(Options); !ok || !k.NoWait {
		t.Fatalf("a suggested note: options %T, no wait %v", k.Options, k.NoWait)
	}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"server": "chat", "tool": "send_message", "note": "", "reason": "x"}, "give the note"},
		{map[string]any{"server": "chat", "tool": "send_message", "note": strings.Repeat("x", 301), "reason": "x"}, "at most 300"},
		{map[string]any{"server": "chat", "tool": "nope", "note": "x", "reason": "x"}, "no tool"},
		{map[string]any{"server": "mail", "tool": "send", "note": "x", "reason": "x"}, "no MCP server"},
		{map[string]any{"server": "chat", "tool": "send_message", "note": "x"}, "--reason"},
	} {
		_, err := f.call(t, "suggest_tool_note", c.args)
		toolErr(t, err, c.want)
	}

	a := f.mustCall(t, "suggest_tool_note", map[string]any{"server": "chat", "tool": "send_message", "note": "Write\u200b in\nEnglish.", "reason": "The team reads English."})
	p, _ := Read(a)
	if p.ToolNote == nil || p.ToolNote.Note != "Write in English." || p.ToolNote.Before != "" || p.Title != "Note on send_message on Team chat: Write in English." {
		t.Fatalf("payload %+v %+v", p, p.ToolNote)
	}
	if note().Note != "" {
		t.Fatal("a suggestion wrote the note")
	}
	v, err := View(ctx, f.svc.Store, a)
	if err != nil || v.Now == nil || v.Now.Stale != "" || v.Now.Note != "" {
		t.Fatalf("view %+v %v", v.Now, err)
	}
	if err := f.decide(t, a, integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	if tool := note(); tool.Note != "Write in English." || tool.NoteSource != store.MCPNoteSuggestion {
		t.Fatalf("after apply: %+v", tool)
	}
	a, _ = f.svc.Store.Approval(ctx, a.EnvironmentID, a.ID)
	if out, settled, _ := f.svc.outcome(ctx, a); !settled || out["status"] != Applied {
		t.Fatalf("outcome %v", out)
	}
	if _, err := f.call(t, "suggest_tool_note", map[string]any{"server": "chat", "tool": "send_message", "note": "Write in English.", "reason": "x"}); err == nil {
		t.Fatal("suggested the note the tool has")
	}

	// Edit first: the user's words are applied, and the agent hears so.
	b := f.mustCall(t, "suggest_tool_note", map[string]any{"server": "chat", "tool": "send_message", "note": "Write in German.", "reason": "x"})
	edit := "Write in English,\n and sign as the team."
	if err := f.decide(t, b, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(Options{ToolNote: &edit})}); err != nil {
		t.Fatal(err)
	}
	if tool := note(); tool.Note != "Write in English, and sign as the team." {
		t.Fatalf("after an edited apply: %+v", tool)
	}
	b, _ = f.svc.Store.Approval(ctx, b.EnvironmentID, b.ID)
	if out, _, _ := f.svc.outcome(ctx, b); out["edited"] != true || out["note"] != "Write in English, and sign as the team." {
		t.Fatalf("outcome of an edited apply: %v", out)
	}
	// A rule's edit is no note's.
	c := f.mustCall(t, "suggest_tool_note", map[string]any{"server": "chat", "tool": "send_message", "note": "Be brief.", "reason": "x"})
	if err := f.decide(t, c, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(Options{Rule: &EditedRule{Scope: ScopeComputer}})}); !errors.Is(err, integrations.ErrAction) {
		t.Fatalf("a rule's edit of a note: %v", err)
	}
	// The note changed on the server's page meanwhile: stale, and Apply refuses.
	if err := f.svc.Store.SetMCPToolNote(ctx, f.mcp.ID, "send_message", "Be polite.", store.MCPNoteManual); err != nil {
		t.Fatal(err)
	}
	if v, _ := View(ctx, f.svc.Store, c); v.Now == nil || v.Now.Stale == "" || v.Now.Note != "Be polite." {
		t.Fatalf("a stale note's view: %+v", v.Now)
	}
	if err := f.decide(t, c, integrations.Decision{Action: integrations.Allow}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("apply after a change: %v", err)
	}
	// Declined: the note stays as it was.
	if err := f.decide(t, c, integrations.Decision{Action: integrations.Deny, Note: "No."}); err != nil {
		t.Fatal(err)
	}
	<-f.pages.sent
	if tool := note(); tool.Note != "Be polite." {
		t.Fatalf("a declined note changed the tool: %+v", tool)
	}
	// Withdrawn: the same.
	d := f.mustCall(t, "suggest_tool_note", map[string]any{"server": "chat", "tool": "send_message", "note": "Be loud.", "reason": "x"})
	if out, err := f.call(t, "suggest_withdraw", map[string]any{"approval": d.ID}); err != nil || out["status"] != Withdrawn {
		t.Fatalf("withdraw: %v %v", out, err)
	}
	if tool := note(); tool.Note != "Be polite." {
		t.Fatalf("a withdrawn note changed the tool: %+v", tool)
	}
	// An off tool takes no note: no agent sees it.
	if err := f.svc.Store.SetMCPToolPolicy(ctx, f.mcp.ID, "send_message", store.MCPOff); err != nil {
		t.Fatal(err)
	}
	_, err = f.call(t, "suggest_tool_note", map[string]any{"server": "chat", "tool": "send_message", "note": "x", "reason": "x"})
	toolErr(t, err, "turned send_message off")
}
