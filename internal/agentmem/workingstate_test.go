package agentmem

import (
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestWorkingState(t *testing.T) {
	for _, s := range []string{
		"In sandbox tektara, the example house is committed on branch beispielhaus in the tektara and tektara-system repos, not pushed, and both checkouts stay on that branch.",
		"In sandbox tektara, steps 1 and 2 are committed on branch bim-schritt-1 and not pushed.",
		"The fix is committed to the feature branch.",
		"The repo has fix-login checked out.",
		"In sandbox dev, api is checked out on branch main.",
		"The parser rewrite is uncommitted.",
		"Three commits are unpushed.",
		"The branch is ahead of origin by 2 commits.",
		"The api repo is currently on branch release-2.",
		"PR #42 is still open.",
		"The migration changes are stashed.",
		"The work has not yet been pushed.",
	} {
		if !WorkingState(s) {
			t.Errorf("not working state: %q", s)
		}
	}
	for _, s := range []string{
		"In sandbox tektara, the repository is checked out at ~/work/tektara.",
		"The project's tests run with make test.",
		"The dev server listens on port 5173.",
		"The user prefers squash merges.",
		"Releases are pushed to the release branch first.",
		"The api service is written in Go.",
		"Commits are signed with the user's SSH key.",
		"The release branch is never pushed before review.",
	} {
		if WorkingState(s) {
			t.Errorf("working state: %q", s)
		}
	}
}

func TestExtractionDropsWorkingState(t *testing.T) {
	transcript := "user: commit it on beispielhaus but don't push. The tests run with make test."
	got, _, err := parseFacts(`{"facts": [
		{"text": "In sandbox tektara, the example house is committed on branch beispielhaus, not pushed.", "kind": "fact", "tier": "inferred", "reach": "project", "entities": ["tektara"], "attribute": "", "evidence": "commit it on beispielhaus but don't push"},
		{"text": "The fix for the login bug is in progress.", "kind": "fact", "tier": "inferred", "reach": "task", "entities": ["tektara"], "attribute": "", "evidence": "commit it on beispielhaus"},
		{"text": "In sandbox tektara, tests run with make test.", "kind": "fact", "tier": "inferred", "reach": "project", "entities": ["tektara"], "attribute": "test_command", "evidence": "The tests run with make test."}
	], "summary": "Committed the example house."}`, transcript)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Attribute != "test_command" {
		t.Fatalf("kept %+v", got)
	}
}

func TestDreamTidiesConflicts(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)

	// A conflict's card closes when one of its facts is retracted elsewhere.
	tabs := f.mk(ada, "Use tabs", memory.TierInferred, "", "style", "indent", day(1))
	spaces := f.mk(ada, "Use spaces", memory.TierInferred, "", "style", "indent", day(2))
	f.llm.respond = judge([3]string{"tabs", "spaces", VerdictContradiction})
	f.dream(ada)
	cards := f.pending(ConflictApprovalKind)
	if len(cards) != 1 {
		t.Fatalf("cards %+v", cards)
	}
	if _, err := f.mem.SetFactStatus(f.ctx, f.env, tabs.ID, memory.StatusRetracted); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.Approval(f.ctx, f.env, cards[0].ID); got.Status != store.StatusDismissed {
		t.Fatalf("card %s", got.Status)
	}
	if got := f.get(spaces.ID); got.Status != memory.StatusActive {
		t.Fatalf("spaces %s", got.Status)
	}

	// Dreaming retracts inferred working-state facts, which closes their conflict, keeps a
	// user's, and asks about an open conflict that never got a card.
	a := f.mk(ada, "In sandbox tektara, steps 1 and 2 are committed on branch bim-schritt-1 and not pushed.", memory.TierInferred, "", "tektara", "", day(3))
	b := f.mk(ada, "In sandbox tektara, the example house is committed on branch beispielhaus, not pushed.", memory.TierInferred, "", "tektara", "", day(3))
	mine := f.mk(ada, "The release branch is never pushed before review.", memory.TierUser, "", "release", "", day(3))
	if _, _, err := f.mem.OpenConflict(f.ctx, f.env, a.ID, b.ID, "contradiction", ""); err != nil {
		t.Fatal(err)
	}
	x := f.mk(ada, "Deploys run on Fridays", memory.TierUser, "", "deploy", "day", day(3))
	y := f.mk(ada, "Deploys run on Mondays", memory.TierUser, "", "deploy", "day", day(3))
	orphan, _, err := f.mem.OpenConflict(f.ctx, f.env, x.ID, y.ID, "contradiction", "")
	if err != nil {
		t.Fatal(err)
	}
	f.llm.respond = judge()
	r := f.dream(ada)
	if r.Stats.Forgotten != 2 || f.get(a.ID).Status != memory.StatusRetracted || f.get(b.ID).Status != memory.StatusRetracted {
		t.Fatalf("forgotten %d: %s %s", r.Stats.Forgotten, f.get(a.ID).Status, f.get(b.ID).Status)
	}
	if got := f.get(mine.ID); got.Status != memory.StatusActive {
		t.Fatalf("user fact %s", got.Status)
	}
	got, _ := f.mem.Conflict(f.ctx, f.env, orphan.ID)
	if got.ApprovalID == "" {
		t.Fatal("orphan conflict has no card")
	}
	if open, _ := f.mem.OpenConflicts(f.ctx, f.env, ada); len(open) != 1 || open[0].ID != orphan.ID {
		t.Fatalf("open %+v", open)
	}
}
