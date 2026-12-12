package memrepo

import (
	"encoding/json"
	"os"
	"sort"
	"testing"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestRetrievalEvalFiles runs memory's retrieval eval (internal/memory/testdata/eval) on a
// teammate's memory in the database and on the index of the same memory exported as files,
// the user's word and keywords only as in memory's own eval, and wants the files to hold:
// recall@5 within a point and MRR within two (Holds).
func TestRetrievalEvalFiles(t *testing.T) {
	raw, err := os.ReadFile("../memory/testdata/eval/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Facts   []struct{ Key, Kind, Text string }
		Pages   []struct{ Key, Slug, Title, Kind, Compiled string }
		Queries []struct {
			Query string
			Want  []string
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	scope := memory.TeammateScope("iris")
	// Keys by side: a fact by its normalized text, a page by its slug.
	keyOf := map[string]string{}
	for _, x := range c.Facts {
		if _, err := f.mem.CreateFact(f.ctx, f.env, memory.FactInput{Scope: scope, Kind: x.Kind, Text: x.Text}, memory.UserOrigin); err != nil {
			t.Fatal(err)
		}
		keyOf[x.Key] = "f:" + memfile.Normalize(x.Text)
	}
	for _, p := range c.Pages {
		if _, err := f.mem.CreatePage(f.ctx, f.env, memory.PageInput{Scope: scope, Slug: p.Slug, Title: p.Title, Kind: p.Kind, Compiled: p.Compiled}, memory.UserOrigin); err != nil {
			t.Fatal(err)
		}
		keyOf[p.Key] = "p:" + p.Slug
	}

	var exp rendered
	f.repo(func(r *git.Repository) {
		if exp, err = f.svc.render(f.ctx, f.tm, r, true); err != nil {
			t.Fatal(err)
		}
	})
	scratch, err := store.Open(f.ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer scratch.Close()
	env, err := scratch.CreateEnvironment(f.ctx, "eval")
	if err != nil {
		t.Fatal(err)
	}
	files := memory.New(scratch.DB(), nil, nil)
	var in []memory.IndexFile
	for p, d := range exp.Docs {
		in = append(in, memory.IndexFile{Path: p, Doc: d})
	}
	sort.Slice(in, func(i, j int) bool { return in[i].Path < in[j].Path })
	if _, err := files.IndexFiles(f.ctx, env.ID, scope, in, memory.IndexOptions{Full: true}); err != nil {
		t.Fatal(err)
	}

	measure := func(m searcher, envID string) (r3, r5, mrr float64) {
		for _, q := range c.Queries {
			want := map[string]bool{}
			for _, k := range q.Want {
				want[keyOf[k]] = true
			}
			hits, err := m.Search(f.ctx, envID, memory.SearchRequest{Query: q.Query, Teammate: "iris", Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			found3, found5, first := 0, 0, 0.0
			for i, h := range hits {
				key := ""
				if h.Fact != nil {
					key = "f:" + memfile.Normalize(h.Fact.Text)
				} else if h.Page != nil {
					key = "p:" + h.Page.Slug
				}
				if !want[key] {
					continue
				}
				if first == 0 {
					first = 1 / float64(i+1)
				}
				if i < 3 {
					found3++
				}
				if i < 5 {
					found5++
				}
			}
			r3 += float64(found3) / float64(len(want))
			r5 += float64(found5) / float64(len(want))
			mrr += first
		}
		n := float64(len(c.Queries))
		return r3 / n, r5 / n, mrr / n
	}
	d3, d5, dm := measure(f.mem, f.env)
	f3, f5, fm := measure(files, env.ID)
	t.Logf("%d items, %d queries, keywords: database recall@3 %.3f recall@5 %.3f MRR %.3f; files recall@3 %.3f recall@5 %.3f MRR %.3f",
		len(c.Facts)+len(c.Pages), len(c.Queries), d3, d5, dm, f3, f5, fm)
	if !Holds(Score{RecallAt5: d5, MRR: dm}, Score{RecallAt5: f5, MRR: fm}) {
		t.Errorf("recall doesn't hold with the files")
	}
}
