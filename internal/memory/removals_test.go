package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
)

func TestRemovalWarnings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f.svc.now = func() time.Time { return now }
	facts := map[string][]Fact{}
	add := func(teammate string, n int) {
		for i := range n {
			facts[teammate] = append(facts[teammate], f.fact(f.env, TeammateScope(teammate), "fact", fmt.Sprintf("Shelf %d of %s", i, teammate), UserOrigin))
		}
	}
	forget := func(teammate string, n int) {
		t.Helper()
		for _, x := range facts[teammate][:n] {
			old, err := f.svc.SetFactStatus(ctx, f.env, x.ID, StatusRetracted)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.svc.Forgot(ctx, f.env, teammate, old); err != nil {
				t.Fatal(err)
			}
		}
		facts[teammate] = facts[teammate][n:]
	}
	removed := func(teammate string) RemovalWarning {
		t.Helper()
		w, err := f.svc.RemovalWarning(ctx, f.env, teammate)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}

	// Few of many are the teammate's business, ten in a day are not.
	add("a", 60)
	forget("a", 9)
	if w := removed("a"); len(w.Removed) != 0 {
		t.Fatalf("nine of sixty warned: %+v", w)
	}
	forget("a", 1)
	if w := removed("a"); len(w.Removed) != 10 || w.Left != 50 || w.Removed[0].Kind != RemovedFact {
		t.Fatalf("ten: %+v", w)
	}
	// Five are enough when they are a quarter of its memory.
	add("b", 20)
	forget("b", 4)
	if w := removed("b"); len(w.Removed) != 0 {
		t.Fatalf("four of twenty warned: %+v", w)
	}
	forget("b", 1)
	if w := removed("b"); len(w.Removed) != 5 {
		t.Fatalf("five of twenty: %+v", w)
	}
	// Spread over days they are not many.
	add("x", 60)
	for range 4 {
		forget("x", 4)
		now = now.Add(20 * time.Hour)
	}
	if w := removed("x"); len(w.Removed) != 0 {
		t.Fatalf("a few a day warned: %+v", w)
	}
	// The warning stays until answered, less what came back, and the answer counts as read.
	w := removed("a")
	if _, err := f.svc.SetFactStatus(ctx, f.env, w.Removed[0].Item, StatusActive); err != nil {
		t.Fatal(err)
	}
	if got := removed("a"); len(got.Removed) != 9 {
		t.Fatalf("after one came back: %d", len(got.Removed))
	}
	var ids []int64
	for _, r := range w.Removed {
		ids = append(ids, r.ID)
	}
	if err := f.svc.SettleRemovals(ctx, f.env, "a", ids); err != nil {
		t.Fatal(err)
	}
	forget("a", 2)
	if got := removed("a"); len(got.Removed) != 0 {
		t.Fatalf("two after the answer warned: %+v", got)
	}
	all, err := f.svc.RemovalWarnings(ctx, f.env)
	if err != nil || len(all) != 1 || all[0].TeammateID != "b" {
		t.Fatalf("all: %+v %v", all, err)
	}
}

func TestNotReworded(t *testing.T) {
	added := []string{"The staging server listens on port 8080, behind nginx", "Pat prefers dark mode", "The backups run at 4"}
	for old, reworded := range map[string]bool{
		"The staging server listens on 8080":  true,
		"Staging server behind nginx":         true,
		"The backups run at 3":                true, // changed, not gone
		"Pat prefers tabs":                    false,
		"Deploys go out on Tuesday mornings":  false,
		"The staging server has 2 GB of swap": false,
	} {
		if got := len(notReworded([]Removal{{Title: old}}, added)) == 0; got != reworded {
			t.Errorf("%q: %v", old, got)
		}
	}
	// One added fact of the same pattern stands for one that went, not for all of them.
	var lost []Removal
	for i := range 30 {
		lost = append(lost, Removal{Title: fmt.Sprintf("Door %d opens with key number %d%d", i, i, i)})
	}
	if got := notReworded(lost, []string{"Door 99 opens with key number 9999"}); len(got) != 29 {
		t.Errorf("%d of 30 doors are gone, want 29", len(got))
	}
	lost = nil
	for _, name := range []string{"payments", "search", "mail", "login"} {
		lost = append(lost, Removal{Title: "The " + name + " service uses a Postgres database"})
	}
	if got := notReworded(lost, []string{"The billing service uses a Postgres database"}); len(got) != 3 {
		t.Errorf("%d of 4 services are gone, want 3", len(got))
	}
}

func TestNotMoved(t *testing.T) {
	kept := func(slug, text string) Removal {
		b, err := json.Marshal(keptPage{Page: Page{Slug: slug, Title: "Overview", Compiled: text}})
		if err != nil {
			t.Fatal(err)
		}
		return Removal{Kind: RemovedPage, Item: slug, kept: string(b)}
	}
	page := func(title, text string) *memfile.Doc {
		return &memfile.Doc{Page: &memfile.Page{Title: title}, Compiled: text}
	}
	lost := func() []Removal {
		return []Removal{kept("project/a", "The first project sells tea"), kept("project/b", "The second one makes cups")}
	}
	for name, c := range map[string]struct {
		added []*memfile.Doc
		want  int
	}{
		"an empty page of the title": {[]*memfile.Doc{page("Overview", "")}, 2},
		"one moved":                  {[]*memfile.Doc{page("Overview", "The second one makes cups and plates")}, 1},
		"renamed":                    {[]*memfile.Doc{page("Tea", "The first project sells tea")}, 1},
		"both":                       {[]*memfile.Doc{page("Overview", "The second one makes cups"), page("Overview", "The first project sells tea")}, 0},
	} {
		if got := notMoved(lost(), c.added); len(got) != c.want {
			t.Errorf("%s: %d pages are gone, want %d", name, len(got), c.want)
		}
	}
}
