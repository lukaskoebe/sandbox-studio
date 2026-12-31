package configrepo

import (
	"context"
	"fmt"
	"slices"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// browser/rules.yaml: the teammate's lasting browser rules. Rows of a Studio older than the file,
// which it never listed, are written into it first (adoptBrowser), so that a row the file
// doesn't have is one it lost.

// keptPatterns are the teammate's browser rules that hold for good, oldest first.
func (s *Service) keptPatterns(ctx context.Context, tm store.Teammate) ([]store.BrowserPattern, error) {
	all, err := s.Store.BrowserPatterns(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(p store.BrowserPattern) bool { return !studiorepo.KeptPattern(p) }), nil
}

func browserRules(list []store.BrowserPattern) []studiorepo.BrowserRule {
	var out []studiorepo.BrowserRule
	for _, p := range list {
		out = append(out, studiorepo.BrowserRuleOf(p))
	}
	return out
}

// patternsAt are the browser rules the file at commit lists; none where there is no file.
func patternsAt(repo *git.Repository, commit plumbing.Hash, tm store.Teammate) ([]store.BrowserPattern, error) {
	c, err := repo.CommitObject(commit)
	if err != nil {
		return nil, err
	}
	f, err := c.File(studiorepo.BrowserRulesFile)
	if err != nil {
		return nil, nil // not in this commit
	}
	b, err := f.Contents()
	if err != nil {
		return nil, err
	}
	return parsePatterns([]byte(b), tm)
}

func parsePatterns(b []byte, tm store.Teammate) ([]store.BrowserPattern, error) {
	listed, ds := studiorepo.ParseBrowserRules(b)
	if studiorepo.Errors(ds) > 0 {
		return nil, fmt.Errorf("%s: %s", studiorepo.BrowserRulesFile, ds[0])
	}
	var out []store.BrowserPattern
	for _, r := range listed {
		p, err := r.Pattern(tm.EnvironmentID, tm.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func hasPattern(list []store.BrowserPattern, p store.BrowserPattern) bool {
	return slices.ContainsFunc(list, func(x store.BrowserPattern) bool { return studiorepo.SamePattern(x, p) })
}

// patternWasListed says which rows browser/rules.yaml has had, as of what Studio last applied: one
// of those that main doesn't list any more was removed through the file. Every row counts while
// a change of the file waits to apply.
func patternWasListed(repo *git.Repository, prev store.SettingsApplied, tm store.Teammate) func(store.BrowserPattern) bool {
	if slices.Contains(prev.Pending, studiorepo.BrowserRulesFile) {
		return func(store.BrowserPattern) bool { return true }
	}
	var listed []store.BrowserPattern
	if prev.Commit != "" {
		listed, _ = patternsAt(repo, plumbing.NewHash(prev.Commit), tm)
	}
	return func(p store.BrowserPattern) bool { return hasPattern(listed, p) }
}

// adoptBrowser writes into browser/rules.yaml on main the teammate's lasting browser rules the
// file never had, as Studio. It changes nothing when there are none. The caller holds the
// repository's lock.
func (s *Service) adoptBrowser(ctx context.Context, tm store.Teammate, repo *git.Repository, commit studiorepo.CommitFunc) error {
	have, err := s.keptPatterns(ctx, tm)
	if err != nil || len(have) == 0 {
		return err
	}
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return err
	}
	listed, err := patternsAt(repo, ref.Hash(), tm)
	if err != nil {
		return err
	}
	prev, err := s.Store.SettingsAppliedOf(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return err
	}
	was, n := patternWasListed(repo, prev, tm), 0
	for _, p := range have {
		if !hasPattern(listed, p) && !was(p) {
			listed = append(listed, p)
			n++
		}
	}
	if n == 0 {
		return nil
	}
	sig := studiorepo.Studio
	sig.When = s.now()
	what := "1 lasting rule"
	if n != 1 {
		what = fmt.Sprintf("%d lasting rules", n)
	}
	msg := "Browser rules moved into the file\n\n" + what + " for the browser, kept in Studio's database until now, " +
		"stand in " + studiorepo.BrowserRulesFile + " from here on: change or remove them there."
	hash, err := commit(studiorepo.CommitRequest{Files: map[string][]byte{studiorepo.BrowserRulesFile: studiorepo.FormatBrowserRules(browserRules(listed))},
		Author: sig, Message: msg, Settings: true, Gated: true})
	if err != nil || hash.IsZero() {
		return err
	}
	s.log().Info("settings: browser rules moved into "+studiorepo.BrowserRulesFile, "teammate", tm.ID, "rules", n)
	return s.markApplied(ctx, tm, repo, hash)
}

// landBrowser makes the teammate's lasting browser rules what browser/rules.yaml lists. A row it
// doesn't list goes when owned says the file has had it.
func (s *Service) landBrowser(ctx context.Context, tm store.Teammate, read func(string) ([]byte, bool), owned func(store.BrowserPattern) bool) error {
	b, _ := read(studiorepo.BrowserRulesFile)
	listed, err := parsePatterns(b, tm)
	if err != nil {
		return err
	}
	have, err := s.keptPatterns(ctx, tm)
	if err != nil {
		return err
	}
	var add []store.BrowserPattern
	var remove []string
	for _, p := range listed {
		if !hasPattern(have, p) {
			add = append(add, p)
		}
	}
	for _, p := range have {
		if hasPattern(listed, p) {
			continue
		}
		if !owned(p) {
			s.log().Warn("settings: a browser rule browser/rules.yaml never had stays", "teammate", tm.ID, "rule", p.ID, "site", p.Origin)
			continue
		}
		remove = append(remove, p.ID)
	}
	return s.Store.ChangeBrowserPatterns(ctx, tm.EnvironmentID, tm.ID, add, remove)
}
