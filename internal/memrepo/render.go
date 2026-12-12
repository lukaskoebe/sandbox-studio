package memrepo

import (
	"context"
	"slices"
	"unicode/utf8"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// rendered is what the files of a scope should become: the changed ones by path, nil for one
// that goes.
type rendered struct {
	Files map[string][]byte
	// Removes are files of memory/ that go: no page of memory's has them.
	Removes []string
	// Docs are the memory files as they are after the change.
	Docs map[string]*memfile.Doc
	// Placed are the facts no file had yet, by ID, with the file they go to.
	Placed map[string]string
}

// render is the teammate's memory rows as files, against main's: those that differ. With
// export, the rows are the database memory moving into the repository: a page loses the block
// a dream compiled into it (its facts are on the page themselves), and every fact finds its
// file anew.
func (s *Service) render(ctx context.Context, tm store.Teammate, repo *git.Repository, export bool) (rendered, error) {
	out := rendered{Files: map[string][]byte{}, Docs: map[string]*memfile.Doc{}, Placed: map[string]string{}}
	tip, err := mainTip(repo)
	if err != nil {
		return out, err
	}
	docs, err := memoryDocs(tip)
	if err != nil {
		return out, err
	}
	cur := map[string]*memfile.Doc{}
	for _, d := range docs {
		cur[d.Path] = d
	}
	wants, err := s.wants(ctx, tm.EnvironmentID, memory.TeammateScope(tm.ID), export)
	if err != nil {
		return out, err
	}
	out.Placed = wants.placed
	for p, w := range wants.files {
		if p == memfile.Inbox && len(w.Facts) == 0 && cur[p] == nil {
			continue
		}
		b, changed := memfile.Reconcile(cur[p], *w, wants.toFile(p))
		if changed {
			out.Files[p] = b
			out.Docs[p] = memfile.Parse(p, b, memOptions)
		} else {
			out.Docs[p] = cur[p]
		}
	}
	for p := range cur {
		if _, ok := wants.files[p]; !ok && p != memfile.Inbox {
			out.Files[p] = nil
			out.Removes = append(out.Removes, p)
		}
	}
	slices.Sort(out.Removes)
	return out, nil
}

// scopeWants are the files a scope's rows make.
type scopeWants struct {
	files  map[string]*memfile.Want
	placed map[string]string // facts without a file yet: the file they go to
	pages  map[string]bool   // own slugs
	shared map[string]bool   // shared slugs, for links into memory/shared/
}

// toFile writes memory's [[slug]] links as relative links from the file at p.
func (w scopeWants) toFile(p string) func(string) string {
	return func(text string) string {
		return memfile.ToFile(p, text, func(slug string) (string, bool) {
			switch {
			case w.pages[slug]:
				return memfile.PagePath(slug), true
			case w.shared[slug]:
				return memfile.SharedDir + slug + ".md", true
			}
			return "", false
		})
	}
}

// wants are the files of scope's rows: a page's file holds its page and the facts placed on
// it, memory/inbox.md the others. A fact keeps the file it is in; one that has none yet goes
// to its entity's page if there is one, and the core pages have room, else to the inbox.
func (s *Service) wants(ctx context.Context, envID, scope string, export bool) (scopeWants, error) {
	w := scopeWants{files: map[string]*memfile.Want{}, placed: map[string]string{}, pages: map[string]bool{}, shared: map[string]bool{}}
	pages, err := s.Mem.Pages(ctx, envID, scope)
	if err != nil {
		return w, err
	}
	if scope != memory.SharedScope {
		shared, err := s.Mem.Pages(ctx, envID, memory.SharedScope)
		if err != nil {
			return w, err
		}
		for _, p := range shared {
			w.shared[p.Slug] = true
		}
	}
	core := 0
	coreOf := map[string]bool{}
	for _, p := range pages {
		if memfile.Reserved(p.Slug) {
			continue
		}
		compiled := p.Compiled
		if export {
			compiled = memory.WithoutCompiledBlock(compiled)
		}
		pg := memfile.Page{Title: p.Title, Kind: p.Kind, Core: p.AlwaysLoad}
		if p.Tier != memory.TierInferred {
			pg.Source = p.Tier
		}
		want := &memfile.Want{Page: &pg, Compiled: compiled}
		entries, err := s.Mem.Timeline(ctx, envID, p.ID)
		if err != nil {
			return w, err
		}
		for _, e := range entries {
			want.Timeline = append(want.Timeline, memfile.WantEntry{Date: e.At, Text: e.Text})
		}
		path := memfile.PagePath(p.Slug)
		w.files[path] = want
		w.pages[p.Slug] = true
		if p.AlwaysLoad {
			coreOf[path] = true
			core += utf8.RuneCountInString(compiled)
		}
	}
	inbox := &memfile.Want{}
	w.files[memfile.Inbox] = inbox
	facts, err := s.Mem.LiveFacts(ctx, envID, scope)
	if err != nil {
		return w, err
	}
	for _, f := range facts {
		if memory.LooksSecret(f.Text) {
			continue // the checks refuse it, and memory keeps none
		}
		path := f.RepoPath
		if export {
			path = ""
		}
		_, has := w.files[path]
		placed := !has || path == ""
		if placed {
			path = memfile.Inbox
			if slug := memory.FactPageSlug(f); w.pages[slug] {
				p := memfile.PagePath(slug)
				size := utf8.RuneCountInString(f.Text) + 1
				if !coreOf[p] || core+size <= memory.CoreBudget {
					path = p
					if coreOf[p] {
						core += size
					}
				}
			}
		}
		if placed {
			w.placed[f.ID] = path
		}
		slug, _ := memfile.SlugOf(path)
		w.files[path].Facts = append(w.files[path].Facts, wantFact(f, slug))
	}
	return w, nil
}

// wantFact is a fact as its file should say it, on the page slug ("" for the inbox): every
// field memory keeps in its mark, but for the entities when they are the file's default.
func wantFact(f memory.Fact, slug string) memfile.WantFact {
	m := memfile.Mark{Kind: f.Kind, Source: f.Tier, Observed: f.ObservedAt, Context: f.Context, Attr: f.Attribute}
	if f.ValidFrom != nil {
		m.ValidFrom = *f.ValidFrom
	}
	if f.ValidUntil != nil {
		m.ValidUntil = *f.ValidUntil
	}
	switch {
	case slug == "" && len(f.EntityIDs) == 0:
	case slug != "" && memory.FactPageSlug(f) == slug:
	default:
		m.Entities = slices.Clone(f.EntityIDs)
		if m.Entities == nil {
			m.Entities = []string{}
		}
	}
	return memfile.WantFact{Text: f.Text, Mark: m}
}
