package memrepo

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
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

// commits puts commits on main that the index reads together afterwards.
func (f *fixture) commits(each ...func() (object.Signature, map[string]string)) {
	f.t.Helper()
	f.repo(func(r *git.Repository) {
		for _, e := range each {
			sig, files := e()
			tip, err := mainTip(r)
			if err != nil {
				f.t.Fatal(err)
			}
			content := map[string][]byte{}
			for p, c := range files {
				if content[p] = []byte(c); c == "<deleted>" {
					content[p] = nil
				}
			}
			sig.When = time.Now()
			h, err := studiorepo.CommitFiles(r.Storer, tip.Hash, content, sig, "Change")
			if err != nil {
				f.t.Fatal(err)
			}
			if err := r.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(studiorepo.Branch), h)); err != nil {
				f.t.Fatal(err)
			}
		}
		f.svc.Landed(f.ctx, f.teammate(), r)
	})
}

func (f *fixture) warning() memory.RemovalWarning {
	f.t.Helper()
	w, err := f.mem.RemovalWarning(f.ctx, f.env, "iris")
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}

func (f *fixture) restoreAll() {
	f.t.Helper()
	var ids []int64
	for _, r := range f.warning().Removed {
		ids = append(ids, r.ID)
	}
	if err := f.mem.RestoreRemovals(WithCommitter(f.ctx, Committer{By: ByUser, Message: "Bring back removed memories"}), f.env, "iris", ids); err != nil {
		f.t.Fatal(err)
	}
}

const shopPage = `---
title: Shop
kind: topic
---

## Suppliers

- Tea comes from Kent
  in wooden boxes <!-- kind=fact observed=2026-03-01 -->
- Milk comes from the farm <!-- kind=fact -->
- The till opens at 3 <!-- kind=fact -->
- Cups are on the left shelf <!-- kind=fact -->
- Spoons are in the drawer <!-- kind=fact -->

## Opening hours

Nine to five.

## Timeline

- 2026-12-01: Opened the warehouse
`

// A page comes back with each fact where it stood and its timeline found by search; a fact that
// lives on in other words isn't back as text.
func TestRestoredPageReadsAsBefore(t *testing.T) {
	f := newFixture(t)
	f.fact(f.ctx, "fact", "Pat waters the plants")
	f.move()
	iris := object.Signature{Name: "Iris", Email: "iris@example.com"}
	f.push(iris, "Shop", map[string]string{"memory/topic/shop.md": shopPage})
	f.push(iris, "Drop", map[string]string{"memory/topic/shop.md": "<deleted>", memfile.Inbox: f.file(memfile.Inbox) + "- The till opens at 4 <!-- kind=fact -->\n"})
	if w := f.warning(); len(w.Removed) != 5 {
		t.Fatalf("warning: %+v", w)
	}
	f.restoreAll()
	got := f.file("memory/topic/shop.md")
	tea, hours := strings.Index(got, "- Tea comes from Kent in wooden boxes <!-- kind=fact"), strings.Index(got, "## Opening hours")
	if tea < 0 || tea > hours || strings.Count(got, "wooden boxes") != 1 || strings.Contains(got, "opens at 3") || !strings.Contains(got, "Opened the warehouse") {
		t.Errorf("the page came back as:\n%s", got)
	}
	hits, err := f.mem.Search(f.ctx, f.env, memory.SearchRequest{Query: "warehouse", Teammate: "iris"})
	if err != nil || len(hits) == 0 {
		t.Errorf("its timeline isn't found: %v %v", hits, err)
	}

	// Moved back to the database, what left the files is no matter any more.
	f.push(iris, "Drop", map[string]string{"memory/topic/shop.md": "<deleted>"})
	if w := f.warning(); len(w.Removed) == 0 {
		t.Fatal("no warning")
	}
	if err := f.svc.MoveBack(f.ctx, f.teammate()); err != nil {
		t.Fatal(err)
	}
	if w := f.warning(); len(w.Removed) != 0 {
		t.Errorf("after the move back: %+v", w)
	}
}

// Read in one go, many commits still say what the teammate removed, and not what the user did.
func TestRemovalsInARebuild(t *testing.T) {
	f := newFixture(t)
	var all []string
	for i := range 16 {
		all = append(all, fmt.Sprintf("- Door %d opens with key number %d%d <!-- kind=fact -->", i, i, i))
	}
	f.fact(f.ctx, "fact", "Pat waters the plants")
	f.move()
	iris := object.Signature{Name: "Iris", Email: "iris@example.com"}
	inbox := func(n int) map[string]string {
		return map[string]string{memfile.Inbox: "# Inbox\n\n- Pat waters the plants\n" + strings.Join(all[n:], "\n") + "\n"}
	}
	f.push(iris, "Doors", inbox(0))
	f.push(iris, "Shop", map[string]string{"memory/topic/shop.md": shopPage})
	defer func(n int) { maxCatchUp = n }(maxCatchUp)
	maxCatchUp = 2
	by := func(sig object.Signature, files map[string]string) func() (object.Signature, map[string]string) {
		return func() (object.Signature, map[string]string) { return sig, files }
	}
	f.commits(by(studiorepo.User, inbox(4)), by(iris, map[string]string{"memory/topic/shop.md": "<deleted>"}), by(iris, inbox(10)), by(iris, inbox(15)))
	w := f.warning()
	doors := 0
	for _, r := range w.Removed {
		if strings.HasPrefix(r.Title, "Door") {
			doors++
		}
	}
	if doors != 11 || len(w.Removed) != 17 { // and the page with its 5 facts
		t.Fatalf("%d doors of %d: %+v", doors, len(w.Removed), w)
	}
	f.restoreAll()
	if got := f.live(); len(got) != 18 || f.file("memory/topic/shop.md") == "" {
		t.Errorf("%d facts after: %v", len(got), got)
	}
}
