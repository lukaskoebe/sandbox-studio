package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// createAs sets the fake up under a name, assigned to every computer or to none.
func (f *fixture) createAs(up *fakeUpstream, slug, title string, all bool) store.MCPServer {
	f.t.Helper()
	p, err := ParseCustom([]byte(fmt.Sprintf(`{"mcpServers":{"fake":{"type":"http","url":%q,"headers":{"X-Api-Key":"secret-value-123"}}}}`, up.url())))
	if err != nil {
		f.t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: slug, Title: title, AssignAll: all})
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

func matchIDs(list []ConnectMatch) []string {
	out := []string{}
	for _, m := range list {
		out = append(out, m.Kind+":"+m.ID)
	}
	return out
}

func TestMatchScore(t *testing.T) {
	for _, c := range []struct {
		q, key string
		want   int
	}{
		{"github", "GitHub", 100},
		{"hugging face", "huggingface", 100},
		{"linear", "Linear App", 90},
		{"github issues", "github", 85},
		{"sent", "sentry", 80},
		{"trac", "acme-tracker", 60},
		{"githb", "github", 50},
		{"supbase", "supabase", 50},
		{"git", "gitlab-runner", 80},
		{"xyz", "github", 0},
		{"ab", "abc", 0},
	} {
		if got := matchScore(normName(c.q), c.key); got != c.want {
			t.Errorf("matchScore(%q, %q) = %d, want %d", c.q, c.key, got, c.want)
		}
	}
	if got := normName("The Jira MCP server!"); got != "jira" {
		t.Errorf("normName = %q", got)
	}
	if got := normName("MCP"); got != "mcp" {
		t.Errorf("normName of a filler word alone = %q", got)
	}
}

func TestMatch(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	reg := newFakeRegistry(t)
	f.svc.Registry = reg.registry()
	tracker := f.createAs(up, "atlassian", "Atlassian", false)
	for _, c := range []struct {
		name string
		want []string // the first matches, in order
	}{
		{"GitHub", []string{"template:github"}},
		{"gh", []string{"template:github"}},
		{"githb", []string{"template:github"}},
		{"the Sentry MCP server", []string{"template:sentry"}},
		{"Linear issues", []string{"template:linear"}},
		{"postgres", []string{"template:supabase", "template:neon"}},
		// jira is Atlassian's: the server the user has, then the template, which signs in.
		{"jira", []string{"server:" + tracker.ID, "template:atlassian"}},
		{"Acme Tracker", []string{"registry:test.example/acme-tracker"}},
		{"zzzz", []string{}},
	} {
		got, regErr, err := f.svc.Match(f.ctx, f.sb, c.name)
		if err != nil || regErr != "" {
			t.Fatalf("Match(%q): %v %s", c.name, err, regErr)
		}
		ids := matchIDs(got)
		if len(ids) < len(c.want) || !slices.Equal(ids[:len(c.want)], c.want) || len(c.want) == 0 && len(ids) != 0 {
			t.Errorf("Match(%q) = %v, want %v first", c.name, ids, c.want)
		}
	}
	// The registry's entry with a package only can't be set up yet, and says so.
	got, _, _ := f.svc.Match(f.ctx, f.sb, "acme")
	for _, m := range got {
		if m.ID == "test.example/acme-local" && m.Remote {
			t.Errorf("a package-only entry counts as remote")
		}
	}
	// A registry that fails leaves its matches out, and says why.
	reg.fail = true
	reg.reset(f.svc.Registry)
	got, regErr, err := f.svc.Match(f.ctx, f.sb, "github")
	if err != nil || regErr == "" || len(got) == 0 || got[0].ID != "github" {
		t.Errorf("with the registry failing: %v %q %v", matchIDs(got), regErr, err)
	}
}

// request calls request_mcp in the background, and returns its answer.
func (f *fixture) request(name, reason string) <-chan any {
	out := make(chan any, 1)
	go func() {
		res, err := f.svc.requestMCP(f.ctx, f.sb, json.RawMessage(fmt.Sprintf(`{"name":%q,"reason":%q}`, name, reason)))
		if err != nil {
			out <- err
			return
		}
		out <- res
	}()
	return out
}

func answer(t *testing.T, ch <-chan any) ConnectAnswer {
	t.Helper()
	select {
	case v := <-ch:
		a, ok := v.(ConnectAnswer)
		if !ok {
			t.Fatalf("request_mcp answered %v", v)
		}
		return a
	case <-time.After(10 * time.Second):
		t.Fatal("request_mcp never answered")
	}
	return ConnectAnswer{}
}

func TestRequestGiveAccess(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	f.svc.ConnectHold = 5 * time.Second
	m := f.createAs(up, "tracker", "Tracker", false)
	ch := f.request("tracker", "To read the issue I'm fixing.")
	card := f.pending(KindConnect)
	p, err := ReadConnect(card)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "tracker" || p.Reason != "To read the issue I'm fixing." || p.Computer != "blub" || len(p.Matches) == 0 ||
		p.Matches[0].Kind != MatchServer || p.Matches[0].ID != m.ID || p.Matches[0].Assigned {
		t.Fatalf("card: %+v", p)
	}
	// The request is a proposal: the computer added to the computers of the server that fits.
	pr, err := f.svc.connectProposed(f.ctx, card)
	if err != nil || pr.What != "MCP server" || pr.Verb != approvals.Adds || pr.Path != "mcp.servers.tracker.computers" || pr.On != "blub" ||
		pr.Editable || pr.Stale != "" || len(pr.Patch) != 5 || pr.Patch[4] != (approvals.PatchLine{Op: approvals.PatchAdd, Text: "        - blub"}) {
		t.Fatalf("proposal: %+v %v", pr, err)
	}
	// Allow needs the server to give.
	for _, k := range f.svc.ApprovalKinds() {
		if k.Kind == KindConnect {
			if err := k.Decide(f.ctx, card, Decision{Action: Allow}); !errors.Is(err, integrations.ErrAction) {
				t.Fatalf("allow without a server: %v", err)
			}
		}
	}
	f.decide(KindConnect, card, Decision{Action: Allow, Options: integrations.Options(ConnectOptions{MCPID: m.ID})})
	a := answer(t, ch)
	if a.Status != ConnectConnected || a.MCP != "tracker" || a.URL != "https://mcp.studio.internal/tracker" || !strings.Contains(a.Message, "Restart to apply") {
		t.Fatalf("answer: %+v", a)
	}
	ids, err := f.st.MCPAssignments(f.ctx, m.ID)
	if err != nil || !slices.Equal(ids, []string{f.sb.ID}) {
		t.Fatalf("assignments %v %v", ids, err)
	}
	decided, err := f.st.Approval(f.ctx, f.sb.EnvironmentID, card.ID)
	if err != nil || decided.Status != store.StatusApproved {
		t.Fatalf("card %v %v", decided.Status, err)
	}
	if pr, err := f.svc.connectProposed(f.ctx, decided); err != nil || pr.Path != "mcp.servers.tracker.computers" || len(pr.Patch) != 0 {
		t.Fatalf("a decided request as a proposal: %+v %v", pr, err)
	}
	out, settled, err := f.svc.connectResult(f.ctx, decided)
	if err != nil || !settled || out["status"] != ConnectConnected || out["mcp"] != "tracker" {
		t.Fatalf("approval_status: %v %v %v", out, settled, err)
	}
	// Asked again by its name, the computer has it already: no card.
	a = answer(t, f.request("tracker", "Again."))
	if a.Status != ConnectConnected || a.Approval != "" {
		t.Fatalf("asked again: %+v", a)
	}
}

func TestRequestDecline(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	f.svc.ConnectHold = 5 * time.Second
	ch := f.request("github", "To open a pull request.")
	card := f.pending(KindConnect)
	p, _ := ReadConnect(card)
	if len(p.Matches) == 0 || p.Matches[0].Kind != MatchTemplate || p.Matches[0].ID != "github" {
		t.Fatalf("matches: %+v", p.Matches)
	}
	f.decide(KindConnect, card, Decision{Action: Deny, Note: "Push through Studio's git review instead."})
	a := answer(t, ch)
	if a.Status != ConnectDeclined || a.Note != "Push through Studio's git review instead." || !strings.Contains(a.Message, "Their note: Push through") {
		t.Fatalf("answer: %+v", a)
	}
	decided, _ := f.st.Approval(f.ctx, f.sb.EnvironmentID, card.ID)
	out, settled, _ := f.svc.connectResult(f.ctx, decided)
	if !settled || out["status"] != ConnectDeclined || out["note"] != "Push through Studio's git review instead." {
		t.Fatalf("approval_status: %v", out)
	}
}

func TestRequestQueued(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	f.svc.ConnectHold = 50 * time.Millisecond
	m := f.createAs(up, "tracker", "Tracker", false)
	a := answer(t, f.request("tracker", "To read an issue."))
	if a.Status != "awaiting approval" || a.Approval == "" || !strings.Contains(a.Message, "studio wait "+a.Approval) {
		t.Fatalf("answer: %+v", a)
	}
	// The same request again counts an attempt of the card that waits.
	b := answer(t, f.request("Tracker", "To read an issue."))
	if b.Approval != a.Approval {
		t.Fatalf("a second card %s for the same request", b.Approval)
	}
	card := f.pending(KindConnect)
	pending, _, _ := f.svc.connectResult(f.ctx, card)
	if pending != nil {
		t.Fatalf("a pending card has an outcome: %v", pending)
	}
	// An off server is turned on when it is given.
	if err := f.st.SetMCPServerStatus(f.ctx, f.sb.EnvironmentID, m.ID, "off", ""); err != nil {
		t.Fatal(err)
	}
	f.decide(KindConnect, card, Decision{Action: Allow, Options: integrations.Options(ConnectOptions{MCPID: m.ID})})
	got, _ := f.st.MCPServer(f.ctx, f.sb.EnvironmentID, m.ID)
	if got.Status == "off" {
		t.Fatal("the server stayed off")
	}
	// More than three requests waiting read as a loop.
	for _, n := range []string{"linear", "sentry", "notion"} {
		answer(t, f.request(n, "Why not."))
	}
	if _, err := f.svc.requestMCP(f.ctx, f.sb, json.RawMessage(`{"name":"stripe","reason":"Why not."}`)); !integrations.IsToolError(err) {
		t.Fatalf("a fourth request: %v", err)
	}
	if _, err := f.svc.requestMCP(context.Background(), f.sb, json.RawMessage(`{"name":"stripe"}`)); !integrations.IsToolError(err) {
		t.Fatalf("no reason: %v", err)
	}
}

func TestTemplates(t *testing.T) {
	seen := map[string]bool{}
	for _, tp := range builtinTemplates {
		if seen[tp.ID] {
			t.Errorf("template %s twice", tp.ID)
		}
		seen[tp.ID] = true
		if !Slug.MatchString(tp.ID) || tp.Title == "" || tp.Description == "" || tp.Key == "" || tp.KeyHelp == "" ||
			!strings.HasPrefix(tp.Docs, "https://") || !strings.HasPrefix(tp.URL, "https://") {
			t.Errorf("template %s is missing something: %+v", tp.ID, tp)
		}
		p, err := ParseTemplate(tp)
		if err != nil {
			t.Errorf("template %s: %v", tp.ID, err)
			continue
		}
		if p.Slug != tp.ID || p.Title != tp.Title {
			t.Errorf("template %s parses as %s %q", tp.ID, p.Slug, p.Title)
		}
		for i, r := range p.Server.Remotes {
			fields := r.Fields()
			if tp.SignIn {
				if len(fields) > 0 {
					t.Errorf("template %s signs in, but takes %+v", tp.ID, fields)
				}
				continue
			}
			if !slices.ContainsFunc(fields, func(f SetupField) bool { return f.Secret && f.Required }) {
				t.Errorf("template %s remote %d takes no secret: %+v", tp.ID, i, fields)
			}
			if _, err := CheckValues(r, map[string]string{fields[0].Name: "key"}); err != nil {
				t.Errorf("template %s remote %d: %v", tp.ID, i, err)
			}
		}
	}
	if len(builtinTemplates) < 5 {
		t.Errorf("only %d templates", len(builtinTemplates))
	}
	s := &Service{ExtraTemplates: []Template{NewTemplate(Template{ID: "extra", Server: builtinTemplates[0].Server})}}
	if got, ok := s.Template("extra"); !ok || got.URL == "" {
		t.Errorf("extra template: %+v %v", got, ok)
	}
}
