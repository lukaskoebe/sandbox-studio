package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// A kept answer for a time holds until then, and is gone from every read after it.
func TestBrowserPatternForATime(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	tm := grantTeammate(t, s, work)
	past, soon := time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	click := BrowserPattern{EnvironmentID: work.ID, TeammateID: tm.ID, Action: "click", Origin: "https://shop.example", Verdict: BrowserAllow, Source: PatternApproval}
	click.ExpiresAt = &soon
	kept, err := s.AddBrowserPattern(ctx, click)
	if err != nil || kept.Source != PatternApproval || kept.ExpiresAt == nil || !kept.ExpiresAt.Equal(soon.Truncate(time.Second)) {
		t.Fatalf("a pattern for an hour: %+v %v", kept, err)
	}
	fill := click
	fill.Action, fill.ExpiresAt = "fill", &past
	if _, err := s.AddBrowserPattern(ctx, fill); err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string]func() ([]BrowserPattern, error){
		"the teammate's":    func() ([]BrowserPattern, error) { return s.BrowserPatterns(ctx, work.ID, tm.ID) },
		"the environment's": func() ([]BrowserPattern, error) { return s.EnvironmentBrowserPatterns(ctx, work.ID) },
	} {
		got, err := list()
		if err != nil || len(got) != 1 || got[0].ID != kept.ID {
			t.Fatalf("%s patterns: %+v %v", name, got, err)
		}
	}
	// The same answer again for less long changes nothing; for good, it is the one pattern
	// for good, which an answer for an hour doesn't cut short, nor make a card's.
	shorter := time.Now().Add(time.Minute)
	click.ExpiresAt = &shorter
	if again, err := s.AddBrowserPattern(ctx, click); err != nil || again.ID != kept.ID || again.ExpiresAt == nil || !again.ExpiresAt.Equal(*kept.ExpiresAt) {
		t.Fatalf("the pattern again, for a minute: %+v %v", again, err)
	}
	click.ExpiresAt, click.Source = nil, PatternManual
	again, err := s.AddBrowserPattern(ctx, click)
	if err != nil || again.ID != kept.ID || again.ExpiresAt != nil || again.Source != PatternManual {
		t.Fatalf("the pattern again, for good: %+v %v", again, err)
	}
	click.ExpiresAt, click.Source = &soon, PatternApproval
	if again, err = s.AddBrowserPattern(ctx, click); err != nil || again.ExpiresAt != nil || again.Source != PatternManual {
		t.Fatalf("the pattern for good, answered for an hour: %+v %v", again, err)
	}
	// Adding drops what is over.
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM browser_patterns").Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d rows, %v", n, err)
	}
}

func TestCredentialGrantForATime(t *testing.T) {
	ctx := context.Background()
	s, work, other := openTeammateStore(t)
	tm := grantTeammate(t, s, work)
	if _, err := s.CreateSecret(ctx, Secret{ID: "s1", EnvironmentID: work.ID, Name: "CLOUD", Sealed: []byte("x"), Placeholder: "studio-a"}); err != nil {
		t.Fatal(err)
	}
	past, soon := time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	g := CredentialGrant{EnvironmentID: work.ID, SecretID: "s1", TeammateID: tm.ID, ExpiresAt: &soon}
	if err := s.GrantCredential(ctx, g); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CredentialGranted(ctx, work.ID, "s1", "sb1", tm.ID); err != nil || !ok {
		t.Fatalf("within the hour: %v %v", ok, err)
	}
	list, err := s.CredentialGrants(ctx, work.ID)
	if err != nil || len(list) != 1 || list[0].TeammateID != tm.ID || list[0].ExpiresAt == nil {
		t.Fatalf("grants: %+v %v", list, err)
	}
	if list, _ := s.CredentialGrants(ctx, other.ID); len(list) != 0 {
		t.Fatalf("another environment's grants: %+v", list)
	}
	// Granted again for less long, it holds as long as it did.
	shorter := time.Now().Add(time.Minute)
	g.ExpiresAt = &shorter
	if err := s.GrantCredential(ctx, g); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.CredentialGrants(ctx, work.ID); len(list) != 1 || !list[0].ExpiresAt.Equal(soon.Truncate(time.Second)) {
		t.Fatalf("after a shorter grant: %+v", list)
	}
	// A grant whose time is up holds no more, and isn't listed.
	if err := s.RevokeCredentialGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	g.ExpiresAt = &past
	if err := s.GrantCredential(ctx, g); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.CredentialGranted(ctx, work.ID, "s1", "sb1", tm.ID); ok {
		t.Fatal("a grant whose time is up still holds")
	}
	if list, _ := s.CredentialGrants(ctx, work.ID); len(list) != 0 {
		t.Fatalf("grants after the time: %+v", list)
	}
	// Granted anew for an hour it holds again; then for good, which an hour doesn't cut short.
	g.ExpiresAt = &soon
	if err := s.GrantCredential(ctx, g); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.CredentialGranted(ctx, work.ID, "s1", "sb1", tm.ID); !ok {
		t.Fatal("a grant renewed after its time doesn't hold")
	}
	g.ExpiresAt = nil
	if err := s.GrantCredential(ctx, g); err != nil {
		t.Fatal(err)
	}
	g.ExpiresAt = &soon
	if err := s.GrantCredential(ctx, g); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.CredentialGrants(ctx, work.ID); len(list) != 1 || list[0].ExpiresAt != nil {
		t.Fatalf("a grant for good, granted for an hour: %+v", list)
	}
	if err := s.RevokeCredentialGrant(ctx, CredentialGrant{EnvironmentID: other.ID, SecretID: "s1", TeammateID: tm.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked from another environment: %v", err)
	}
	if err := s.RevokeCredentialGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.CredentialGranted(ctx, work.ID, "s1", "sb1", tm.ID); ok {
		t.Fatal("a revoked grant still holds")
	}
	if err := s.RevokeCredentialGrant(ctx, g); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked twice: %v", err)
	}
}

// A tool allowed for a time reads as at review once the time is up, and a policy says who
// set it for as long as it stays.
func TestMCPToolPolicyForATime(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	def := json.RawMessage(`{"name":"create"}`)
	m, err := s.CreateMCPServer(ctx, MCPServer{EnvironmentID: work.ID, Slug: "tracker", Title: "Tracker", Source: "custom",
		ServerJSON: json.RawMessage(`{"name":"x"}`), Target: "remote:0", Auth: "none", Status: "ready"},
		[]MCPTool{{Name: "create", Def: def, Hash: "h1", Policy: MCPReview, State: MCPToolSeen}})
	if err != nil {
		t.Fatal(err)
	}
	tool := func() MCPTool {
		t.Helper()
		got, err := s.MCPTool(ctx, m.ID, "create")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := tool(); got.PolicySource != "" || got.PolicyUntil != nil || !got.PolicyAt.IsZero() {
		t.Fatalf("a pinned tool: %+v", got)
	}
	soon := time.Now().Add(time.Hour)
	if err := s.AllowMCPToolAsSeen(ctx, m.ID, "create", "h1", &soon); err != nil {
		t.Fatal(err)
	}
	if got := tool(); got.Policy != MCPAllow || got.PolicySource != MCPPolicyApproval || got.PolicyUntil == nil || got.PolicyAt.IsZero() {
		t.Fatalf("allowed for an hour: %+v", got)
	}
	// The server lists the tool again, unchanged: who allowed it, and until when, stays.
	if err := s.PutMCPTools(ctx, []MCPTool{{MCPID: m.ID, Name: "create", Def: def, Hash: "h1", Policy: MCPAllow, State: MCPToolSeen}}); err != nil {
		t.Fatal(err)
	}
	if got := tool(); got.PolicySource != MCPPolicyApproval || got.PolicyUntil == nil {
		t.Fatalf("after an unchanged listing: %+v", got)
	}
	// Allowed again for less long, it stays allowed as long as it was.
	shorter := time.Now().Add(time.Minute)
	if err := s.AllowMCPToolAsSeen(ctx, m.ID, "create", "h1", &shorter); err != nil {
		t.Fatal(err)
	}
	if got := tool(); got.PolicyUntil == nil || !got.PolicyUntil.Equal(soon.Truncate(time.Second)) {
		t.Fatalf("after a shorter allow: %+v", got)
	}
	// Its time up, it reads as at review; a new hour then holds from the new answer.
	if _, err := s.db.ExecContext(ctx, "UPDATE mcp_tools SET policy_until = ? WHERE mcp_id = ? AND name = 'create'", time.Now().Add(-time.Minute).Unix(), m.ID); err != nil {
		t.Fatal(err)
	}
	if got := tool(); got.Policy != MCPReview || got.PolicyUntil != nil || got.PolicySource != "" {
		t.Fatalf("after the time: %+v", got)
	}
	if err := s.AllowMCPToolAsSeen(ctx, m.ID, "create", "h1", &shorter); err != nil {
		t.Fatal(err)
	}
	if got := tool(); got.Policy != MCPAllow || got.PolicyUntil == nil || !got.PolicyUntil.Equal(shorter.Truncate(time.Second)) {
		t.Fatalf("allowed anew after the time: %+v", got)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE mcp_tools SET policy_until = ? WHERE mcp_id = ? AND name = 'create'", time.Now().Add(-time.Minute).Unix(), m.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.MCPTools(ctx, m.ID); len(list) != 1 || list[0].Policy != MCPReview {
		t.Fatalf("listed after the time: %+v", list)
	}
	// A person's policy is for good, and a changed tool's drop to review forgets who allowed it.
	if err := s.SetMCPToolPolicy(ctx, m.ID, "create", MCPAllow); err != nil {
		t.Fatal(err)
	}
	if got := tool(); got.Policy != MCPAllow || got.PolicySource != MCPPolicyManual || got.PolicyUntil != nil {
		t.Fatalf("set on the page: %+v", got)
	}
	// An hour from a card doesn't cut that short, nor make it the card's.
	if err := s.AllowMCPToolAsSeen(ctx, m.ID, "create", "h1", &soon); err != nil {
		t.Fatal(err)
	}
	if got := tool(); got.Policy != MCPAllow || got.PolicySource != MCPPolicyManual || got.PolicyUntil != nil {
		t.Fatalf("allowed for good, answered for an hour: %+v", got)
	}
	if err := s.PutMCPTools(ctx, []MCPTool{{MCPID: m.ID, Name: "create", Def: json.RawMessage(`{"name":"create","description":"new"}`), Hash: "h2",
		Policy: MCPReview, State: MCPToolChanged}}); err != nil {
		t.Fatal(err)
	}
	if got := tool(); got.Policy != MCPReview || got.PolicySource != "" {
		t.Fatalf("after a change: %+v", got)
	}
}

func grantTeammate(t *testing.T, s *Store, env Environment) Teammate {
	t.Helper()
	ctx := context.Background()
	p, err := s.CreateProvider(ctx, Provider{ID: NewID(), EnvironmentID: env.ID, Name: "anthropic", Kind: "anthropic_api"}, providerSecret(env.ID, NewID(), "PROVIDER_ANTHROPIC_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	tm, err := s.CreateTeammate(ctx, Teammate{EnvironmentID: env.ID, Name: "ada", Harness: "claude", ProviderID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	return tm
}
