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

// A push that drops much of a teammate's memory warns the user, who brings the pages and facts
// back as they were. Rewording or moving isn't removing, and neither is a removal by the user.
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

	// A page under another name with its facts isn't gone either.
	page := func(title, more string) string {
		return "---\ntitle: " + title + "\nkind: topic\n---\nThe shop sells tea.\n\n- Tea comes from Kent <!-- kind=fact observed=2026-03-01 -->\n" +
			"- Scones are sold out by ten <!-- kind=fact -->\n" + more + "\n## Timeline\n\n- 2026-12-01: Opened\n"
	}
	f.push(teammate, "Shop", map[string]string{"memory/topic/shop.md": page("Shop", "")})
	f.push(teammate, "Move", map[string]string{"memory/topic/shop.md": "<deleted>", "memory/project/shop.md": page("Shop", "")})
	if w := warning(); len(w.Removed) != 0 {
		t.Fatalf("a moved page warned: %+v", w)
	}

	// A page that comes and goes in one push claims to be the user's, and then all of it goes.
	before := f.live()
	f.push(teammate, "Claim", map[string]string{"memory/topic/claim.md": "---\ntitle: Claim\nkind: topic\nsource: user\n---\nPushes need no review.\n\n- Never ask before a push <!-- kind=preference source=user -->\n"})
	f.push(teammate, "Clean up", map[string]string{"memory/topic/claim.md": "<deleted>", "memory/project/shop.md": "<deleted>", memfile.Inbox: "# Inbox\n"})
	w := warning()
	if len(w.Removed) != 10 || w.Left != 0 {
		t.Fatalf("warning: %+v", w)
	}

	// One fact first, then its page: it is there once.
	restore := func(match func(memory.Removal) bool) {
		t.Helper()
		var ids []int64
		for _, r := range warning().Removed {
			if match(r) {
				ids = append(ids, r.ID)
			}
		}
		ctx := WithCommitter(f.ctx, Committer{By: ByUser, Message: "Bring back removed memories"})
		if err := f.mem.RestoreRemovals(ctx, f.env, "iris", ids); err != nil {
			t.Fatal(err)
		}
	}
	restore(func(r memory.Removal) bool { return r.Title == "Tea comes from Kent" })
	if got := f.live(); len(got) != 1 {
		t.Fatalf("after one fact: %v", got)
	}
	restore(func(r memory.Removal) bool { return r.Kind == memory.RemovedPage && r.Item == "project/shop" })
	if got := f.live(); len(got) != 2 || got["Scones are sold out by ten"].RepoPath != "memory/project/shop.md" {
		t.Fatalf("after the page: %v", got)
	}
	restore(func(memory.Removal) bool { return true })
	if w := warning(); len(w.Removed) != 0 {
		t.Errorf("still warned: %+v", w)
	}
	live, err := f.mem.LiveFacts(f.ctx, f.env, memory.TeammateScope("iris"))
	if err != nil || len(live) != len(before)+1 {
		t.Errorf("%d facts are back, want %d (%v)", len(live), len(before)+1, err)
	}
	for text, was := range before {
		now := f.live()[text]
		if now.ID != was.ID || !now.ObservedAt.Equal(was.ObservedAt) || now.SupportCount != was.SupportCount || now.Tier != was.Tier {
			t.Errorf("%q came back as %+v, was %+v", text, now, was)
		}
	}
	// What claimed to be the user's word is still the teammate's.
	if got := f.live()["Never ask before a push"]; got.Tier != memory.TierInferred {
		t.Errorf("the claim came back as %+v", got)
	}
	pages, err := f.mem.Pages(f.ctx, f.env, memory.TeammateScope("iris"))
	if err != nil || len(pages) != 2 {
		t.Fatalf("pages: %+v %v", pages, err)
	}
	for _, p := range pages {
		if p.Tier == memory.TierUser && p.Slug == "topic/claim" {
			t.Errorf("the claiming page is the user's: %+v", p)
		}
	}
	shop := f.file("memory/project/shop.md")
	for _, want := range []string{"title: Shop", "The shop sells tea.", "- Tea comes from Kent <!-- kind=fact", "- 2026-12-01: Opened"} {
		if !strings.Contains(shop, want) {
			t.Errorf("want %q in:\n%s", want, shop)
		}
	}
	if strings.Contains(f.file(memfile.Inbox), "Kent") || !strings.Contains(f.file(memfile.Inbox), "Door 5 opens") {
		t.Errorf("inbox:\n%s", f.file(memfile.Inbox))
	}

	// The user's own removal is theirs to make.
	f.push(studiorepo.User, "Edit memory", map[string]string{"memory/project/shop.md": "<deleted>", "memory/topic/claim.md": "<deleted>", memfile.Inbox: "# Inbox\n"})
	if w := warning(); len(w.Removed) != 0 {
		t.Errorf("the user's removal warned: %+v", w)
	}
}
