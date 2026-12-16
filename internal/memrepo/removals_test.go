package memrepo

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// A push that drops much of a teammate's memory warns the user, and Restore brings the pages
// back as they were, then the facts. Rewording isn't removing, and neither is a removal by the
// user or Studio.
func TestRemovalsWarnAndRestore(t *testing.T) {
	f := newFixture(t)
	f.page("topic/shop", "Shop", "The shop sells tea.")
	for i := range 6 {
		f.fact(f.ctx, "fact", fmt.Sprintf("Door %d opens with key number %d%d", i, i, i))
	}
	f.move()
	teammate := object.Signature{Name: "Iris", Email: "iris@example.com"}
	warning := func() memory.RemovalWarning {
		t.Helper()
		w, err := f.mem.RemovalWarning(f.ctx, f.env, "iris")
		if err != nil {
			t.Fatal(err)
		}
		return w
	}

	// The same facts in other words, two of them in one line: nothing is gone.
	var b strings.Builder
	b.WriteString("# Inbox\n\n- Door 0 opens with key number 00, door 1 opens with key number 11\n")
	for i := 2; i < 6; i++ {
		fmt.Fprintf(&b, "- Door %d opens with the key number %d%d\n", i, i, i)
	}
	f.push(teammate, "Reword", map[string]string{memfile.Inbox: b.String()})
	if w := warning(); len(w.Removed) != 0 {
		t.Fatalf("rewording warned: %+v", w)
	}

	// The shop's page with facts of its own, then both files go.
	shop := "---\ntitle: Shop\nkind: topic\n---\nThe shop sells tea.\n\n- Tea comes from Kent <!-- kind=fact -->\n- Scones are sold out by ten <!-- kind=fact -->\n\n## Timeline\n\n- 2026-12-01: Opened\n"
	f.push(teammate, "Shop", map[string]string{"memory/topic/shop.md": shop})
	f.push(teammate, "Clean up", map[string]string{"memory/topic/shop.md": "<deleted>", memfile.Inbox: "# Inbox\n"})
	w := warning()
	if len(w.Removed) != 8 || w.Left != 0 {
		t.Fatalf("warning: %+v", w)
	}

	if err := f.svc.Restore(f.ctx, f.teammate(), w.Removed); err != nil {
		t.Fatal(err)
	}
	if got := f.file("memory/topic/shop.md"); got != shop {
		t.Errorf("the page came back as\n%s", got)
	}
	if live := f.live(); len(live) != 7 || live["Tea comes from Kent"].RepoPath != "memory/topic/shop.md" {
		t.Errorf("live: %v", live)
	}
	if !strings.Contains(f.file(memfile.Inbox), "Door 5 opens") {
		t.Errorf("inbox:\n%s", f.file(memfile.Inbox))
	}
	if w := warning(); len(w.Removed) != 0 {
		t.Errorf("still warned: %+v", w)
	}

	// The user's own removal is theirs to make.
	f.push(studiorepo.User, "Edit memory", map[string]string{"memory/topic/shop.md": "<deleted>", memfile.Inbox: "# Inbox\n"})
	if w := warning(); len(w.Removed) != 0 {
		t.Errorf("the user's removal warned: %+v", w)
	}
}
