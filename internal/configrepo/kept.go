package configrepo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Kept rules the file never had. Since phase 4 the user's lasting answer to a card for the
// teammate (origin approval) is network/rules.yaml's, as a rule made in Studio's settings is.
// Answers given before, or while the commit didn't take, are rows only: a landing of the file
// must not take them for rules the file removed, and Studio writes them into the file
// (adoptKept) before it lands anything for the teammate.

// historyWalk bounds the commits read to learn which rules network/rules.yaml has listed.
const historyWalk = 5000

// rulesHistory is when network/rules.yaml last listed each rule, across main's history.
type rulesHistory struct {
	listed []listedRule
}

type listedRule struct {
	rule store.Rule
	at   time.Time // the latest commit whose file lists it
}

// readRulesHistory reads the versions of network/rules.yaml in the commits reachable from tip.
func readRulesHistory(repo *git.Repository, tip plumbing.Hash, env, teammateID string) (*rulesHistory, error) {
	h := &rulesHistory{}
	if tip.IsZero() {
		return h, nil
	}
	iter, err := repo.Log(&git.LogOptions{From: tip})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	blobs := map[plumbing.Hash][]store.Rule{}
	n := 0
	err = iter.ForEach(func(c *object.Commit) error {
		if n++; n > historyWalk {
			return io.EOF
		}
		tree, err := c.Tree()
		if err != nil {
			return err
		}
		e, err := tree.FindEntry(studiorepo.RulesFile)
		if err != nil {
			return nil // not in this commit
		}
		rules, seen := blobs[e.Hash]
		if !seen {
			f, err := tree.TreeEntryFile(e)
			if err == nil {
				if b, err := f.Contents(); err == nil {
					list, _ := studiorepo.ParseRules([]byte(b))
					for _, x := range list {
						if r, err := x.StoreRule(env, teammateID); err == nil {
							rules = append(rules, r)
						}
					}
				}
			}
			blobs[e.Hash] = rules
		}
		at := c.Committer.When
		for _, r := range rules {
			h.note(r, at)
		}
		return nil
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return h, nil
}

func (h *rulesHistory) note(r store.Rule, at time.Time) {
	for i := range h.listed {
		if studiorepo.SameRule(h.listed[i].rule, r) {
			if at.After(h.listed[i].at) {
				h.listed[i].at = at
			}
			return
		}
	}
	h.listed = append(h.listed, listedRule{rule: r, at: at})
}

// owned reports whether the file has had r: listed it at all, and for the user's answer to a
// card (made as a row first, then committed) listed it once the row was there. A rule the file
// has had and doesn't list any more was removed through the file; one it never had is a row
// the file doesn't know yet, which a landing leaves alone.
func (h *rulesHistory) owned(r store.Rule) bool {
	for _, l := range h.listed {
		if !studiorepo.SameRule(l.rule, r) {
			continue
		}
		if r.Origin != store.OriginApproval {
			return true
		}
		// Commit times are in seconds: a second of slack.
		return !l.at.Before(r.CreatedAt.Truncate(time.Second).Add(-time.Second))
	}
	return false
}

// adoptKept writes into network/rules.yaml on main the teammate's kept rules the file never
// had, as Studio, so the file is the truth for all of them. It changes nothing when there are
// none. The caller holds the repository's lock.
func (s *Service) adoptKept(ctx context.Context, tm store.Teammate, repo *git.Repository, commit studiorepo.CommitFunc) error {
	all, err := s.Store.Rules(ctx, tm.EnvironmentID)
	if err != nil {
		return err
	}
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return err
	}
	c, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return err
	}
	var listed []studiorepo.Rule
	if f, err := c.File(studiorepo.RulesFile); err == nil {
		b, err := f.Contents()
		if err != nil {
			return err
		}
		var ds []studiorepo.Diagnostic
		if listed, ds = studiorepo.ParseRules([]byte(b)); studiorepo.Errors(ds) > 0 {
			return fmt.Errorf("network/rules.yaml doesn't read: %s", ds[0])
		}
	}
	var missing []store.Rule
	for _, r := range all {
		if !studiorepo.Kept(r, tm.ID) {
			continue
		}
		in := false
		for _, x := range listed {
			if want, err := x.StoreRule(tm.EnvironmentID, tm.ID); err == nil && studiorepo.SameRule(want, r) {
				in = true
				break
			}
		}
		if !in {
			missing = append(missing, r)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	hist, err := readRulesHistory(repo, ref.Hash(), tm.EnvironmentID, tm.ID)
	if err != nil {
		return err
	}
	n := 0
	for _, r := range missing {
		if hist.owned(r) {
			continue // removed through the file; its landing takes the row
		}
		listed = append(listed, studiorepo.RuleOf(r))
		n++
	}
	if n == 0 {
		return nil
	}
	sig := studiorepo.Studio
	sig.When = s.now()
	what := "1 lasting answer"
	if n != 1 {
		what = fmt.Sprintf("%d lasting answers", n)
	}
	msg := "Lasting answers moved into the file\n\n" + what + " to requests, kept in Studio's database until now, are in " +
		studiorepo.RulesFile + " from here on: change or remove them there."
	hash, err := commit(studiorepo.CommitRequest{Files: map[string][]byte{studiorepo.RulesFile: studiorepo.FormatRules(listed)},
		Author: sig, Message: msg, Settings: true, Gated: true})
	if err != nil || hash.IsZero() {
		return err
	}
	s.log().Info("settings: lasting answers moved into network/rules.yaml", "teammate", tm.ID, "rules", n)
	// The rows are what the new commit says.
	return s.markApplied(ctx, tm, repo, hash)
}
