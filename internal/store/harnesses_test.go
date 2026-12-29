package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// What a teammate also runs on is saved in order, keeps its ID through changes, and holds its
// provider.
func TestTeammateHarnesses(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	for _, id := range []string{"p1", "p2", "p3"} {
		if _, err := s.CreateProvider(ctx, Provider{ID: id, EnvironmentID: work.ID, Name: id, Kind: "anthropic_api"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	ada, err := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Ada", Harness: "claude", ProviderID: "p1", Model: "big", Harnesses: []TeammateHarness{
		{Harness: "codex", ProviderID: "p2", Model: "small", Models: []string{"mid"}}, {Harness: "opencode", ProviderID: "p3", Model: "other"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ada.Harnesses) != 2 || ada.Harnesses[0].ID == "" || ada.Harnesses[0].Harness != "codex" || !slices.Equal(ada.Harnesses[0].Models, []string{"mid"}) || ada.Harnesses[1].ProviderID != "p3" {
		t.Fatalf("created with %+v", ada.Harnesses)
	}
	codex, open := ada.Harnesses[0], ada.Harnesses[1]
	bob, err := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Bob", Harness: "claude", ProviderID: "p1"})
	if err != nil || bob.Harnesses == nil || len(bob.Harnesses) != 0 {
		t.Fatalf("bob %+v, %v", bob, err)
	}

	on, ok := ada.On(codex.ID)
	if !ok || on.Harness != "codex" || on.ProviderID != "p2" || on.Model != "small" || !on.Offers("mid") || on.Offers("big") {
		t.Fatalf("on codex %+v, %v", on, ok)
	}
	if on, ok := ada.ForChat(Chat{Harness: "claude", HarnessID: "gone"}); !ok || on.ProviderID != "p1" {
		t.Fatalf("a chat whose choice is gone: %+v, %v", on, ok)
	}
	if _, ok := ada.ForChat(Chat{Harness: "codex", HarnessID: "gone"}); ok {
		t.Fatal("a chat of a harness that is gone runs on another")
	}
	if got := ada.Providers(); !slices.Equal(got, []string{"p1", "p2", "p3"}) {
		t.Fatalf("providers %v", got)
	}

	if err := s.DeleteProvider(ctx, work.ID, "p2"); !errors.As(err, new(InUseError)) || !strings.Contains(err.Error(), "Ada") {
		t.Fatalf("deleted a provider Ada also runs on: %v", err)
	}

	// Nil keeps them; a list replaces them, and names the ones it keeps by ID or by what they are.
	ada.Harnesses = nil
	if ada, err = s.UpdateTeammate(ctx, ada); err != nil || len(ada.Harnesses) != 2 {
		t.Fatalf("kept %+v, %v", ada.Harnesses, err)
	}
	ada.Harnesses = []TeammateHarness{{Harness: "opencode", ProviderID: "p3", Model: "newer"}, {ID: codex.ID, Harness: "codex", ProviderID: "p1", Model: "small"}}
	if ada, err = s.UpdateTeammate(ctx, ada); err != nil {
		t.Fatal(err)
	}
	if h := ada.Harnesses; len(h) != 2 || h[0].ID != open.ID || h[0].Model != "newer" || h[1].ID != codex.ID || h[1].ProviderID != "p1" {
		t.Fatalf("changed to %+v", h)
	}
	// Another teammate's ID is not one of its own.
	bob.Harnesses = []TeammateHarness{{ID: codex.ID, Harness: "codex", ProviderID: "p2", Model: "x"}}
	if bob, err = s.UpdateTeammate(ctx, bob); err != nil || len(bob.Harnesses) != 1 || bob.Harnesses[0].ID == codex.ID {
		t.Fatalf("bob took %+v, %v", bob.Harnesses, err)
	}
	ada.Harnesses = []TeammateHarness{}
	if ada, err = s.UpdateTeammate(ctx, ada); err != nil || len(ada.Harnesses) != 0 {
		t.Fatalf("removed %+v, %v", ada.Harnesses, err)
	}
}

// One that was the default for a while comes back under its ID, so its chats go on; an ID of another
// teammate's isn't taken.
func TestTeammateHarnessComesBack(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	for _, id := range []string{"p1", "p2"} {
		if _, err := s.CreateProvider(ctx, Provider{ID: id, EnvironmentID: work.ID, Name: id, Kind: "anthropic_api"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	codex := []TeammateHarness{{Harness: "codex", ProviderID: "p2"}}
	ada, err := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Ada", Harness: "claude", ProviderID: "p1", Harnesses: codex})
	if err != nil {
		t.Fatal(err)
	}
	was := ada.Harnesses
	ada.Harnesses = []TeammateHarness{}
	if ada, err = s.UpdateTeammate(ctx, ada); err != nil || len(ada.Harnesses) != 0 {
		t.Fatalf("%+v, %v", ada.Harnesses, err)
	}
	ada.Harnesses = was
	if ada, err = s.UpdateTeammate(ctx, ada); err != nil || len(ada.Harnesses) != 1 || ada.Harnesses[0].ID != was[0].ID {
		t.Fatalf("came back as %+v, had %+v, %v", ada.Harnesses, was, err)
	}
	bob, err := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Bob", Harness: "claude", ProviderID: "p1", Harnesses: was})
	if err != nil || len(bob.Harnesses) != 1 || bob.Harnesses[0].ID == was[0].ID {
		t.Fatalf("bob %+v, %v", bob.Harnesses, err)
	}
}
