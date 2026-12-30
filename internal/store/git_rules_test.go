package store

import (
	"context"
	"testing"
	"time"
)

func TestGitRulesAreReadFromTheNarrowest(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	env, err := s.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.CreateForge(ctx, Forge{ID: NewID(), EnvironmentID: env.ID, Name: "forge", Kind: "forgejo", BaseURL: "https://forge.example"},
		Secret{ID: NewID(), Name: "TOKEN", Sealed: []byte("x"), Hosts: []string{"forge.example"}})
	if err != nil {
		t.Fatal(err)
	}
	want := func(repo, rule string) {
		t.Helper()
		if got, err := s.GitRuleFor(ctx, env.ID, f.ID, repo, "push_tag"); err != nil || got != rule {
			t.Fatalf("%s: %q, %v; want %q", repo, got, err, rule)
		}
	}
	set := func(repo, rule string, until *time.Time) {
		t.Helper()
		forge := f.ID
		if repo == "" {
			forge = ""
		}
		if err := s.SetGitRule(ctx, GitRule{EnvironmentID: env.ID, ForgeID: forge, Repository: repo, Action: "push_tag", Rule: rule, Origin: "manual", ExpiresAt: until}); err != nil {
			t.Fatal(err)
		}
	}
	past, soon := time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	want("a/b", GitAsk)
	set("", ActionAllow, nil)
	want("a/b", ActionAllow)
	set("a/b", ActionDeny, nil)
	want("A/B", ActionDeny)
	want("a/c", ActionAllow)
	set("a/b", ActionAllow, &past)
	want("a/b", ActionDeny)
	set("a/b", ActionAllow, &soon)
	want("a/b", ActionAllow)
	if err := s.ClearGitRule(ctx, env.ID, f.ID, "a/b", "push_tag", true); err != nil {
		t.Fatal(err)
	}
	want("a/b", ActionDeny)
	set("a/b", ActionAllow, &soon)
	set("a/b", GitAsk, nil) // what was set last holds
	want("a/b", GitAsk)
	if err := s.ClearGitRepository(ctx, env.ID, f.ID, "a/b"); err != nil {
		t.Fatal(err)
	}
	want("a/b", ActionAllow)
	if err := s.ClearGitRepository(ctx, env.ID, f.ID, "a/b"); err != ErrNotFound {
		t.Fatalf("clear again: %v", err)
	}
}
