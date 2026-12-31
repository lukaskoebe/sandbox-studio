package studiorepo

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// Server-side merge (docs/design/studio-repository.md#the-checker): Studio commits to main too,
// so a push often starts from an older main. When the files it changes are not the files main
// changed since, Studio merges it, with a merge commit by Studio, instead of refusing it.
// Overlapping changes are refused with `git pull --rebase`: a file-level merge needs no
// content merge.

// ErrNoMergeBase refuses a merge of two histories without one common commit, or with several.
var ErrNoMergeBase = errors.New("the push and the branch have no single commit in common")

// Merge is how a push behind its branch merges with the branch's newer commits.
type Merge struct {
	// Base is the commit both start from.
	Base plumbing.Hash
	// Overlap are the files both sides change, and differently: the push is refused.
	Overlap []string
	// Since are the branch's commits the push doesn't have, newest first, at most MaxCommits.
	Since []*object.Commit
	// Tree is the merged tree: the branch's with the push's changes on top. Zero on an overlap.
	Tree plumbing.Hash
}

// MergeTrees merges pushed into current, file by file, from their merge base.
func MergeTrees(repo *git.Repository, current, pushed plumbing.Hash) (Merge, error) {
	var m Merge
	cur, err := repo.CommitObject(current)
	if err != nil {
		return m, err
	}
	push, err := repo.CommitObject(pushed)
	if err != nil {
		return m, err
	}
	bases, err := cur.MergeBase(push)
	if err != nil {
		return m, err
	}
	if len(bases) != 1 {
		return m, ErrNoMergeBase
	}
	m.Base = bases[0].Hash
	since, err := newCommits(repo, current, []plumbing.Hash{m.Base})
	if err != nil && !errors.Is(err, ErrTooManyCommits) {
		return m, err
	}
	slices.Reverse(since)
	m.Since = since
	flat := func(c *object.Commit) (map[string]entry, error) {
		t, err := c.Tree()
		if err != nil {
			return nil, err
		}
		return flatten(t)
	}
	base, err := flat(bases[0])
	if err != nil {
		return m, err
	}
	theirs, err := flat(cur)
	if err != nil {
		return m, err
	}
	ours, err := flat(push)
	if err != nil {
		return m, err
	}
	theirChanges := changed(base, theirs)
	merged := theirs
	for p, e := range changed(base, ours) {
		if t, ok := theirChanges[p]; ok && t != e {
			m.Overlap = append(m.Overlap, p)
			continue
		}
		if e == (entry{}) {
			delete(merged, p)
		} else {
			merged[p] = e
		}
	}
	// A file one side adds where the other has a folder, or the other way round.
	dirs := map[string]bool{}
	for p := range merged {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	for p := range merged {
		if dirs[p] {
			m.Overlap = append(m.Overlap, p)
		}
	}
	if len(m.Overlap) > 0 {
		sort.Strings(m.Overlap)
		m.Overlap = slices.Compact(m.Overlap)
		return m, nil
	}
	m.Tree, err = writeTree(repo.Storer, "", merged)
	return m, err
}

// changed are the files that differ from a to b, a removed one as the zero entry.
func changed(a, b map[string]entry) map[string]entry {
	out := map[string]entry{}
	for p, e := range a {
		if be, ok := b[p]; !ok {
			out[p] = entry{}
		} else if be != e {
			out[p] = be
		}
	}
	for p, e := range b {
		if _, ok := a[p]; !ok {
			out[p] = e
		}
	}
	return out
}

// MergeCommit writes the merge of pushed into current with tree, as Studio.
func MergeCommit(repo *git.Repository, current, pushed, tree plumbing.Hash, sig object.Signature, message string) (plumbing.Hash, error) {
	return writeCommit(repo.Storer, &object.Commit{Author: sig, Committer: sig, Message: message + "\n",
		TreeHash: tree, ParentHashes: []plumbing.Hash{current, pushed}})
}

// MergeInput is the Input of a push that Studio merges: its commits are those the branch,
// at current, doesn't have, and its net change is from current's tree to the merged tree,
// where links are checked. What known has, as in PushInput, is left out of both.
func MergeInput(repo *git.Repository, branch string, current, pushed, tree plumbing.Hash, known []plumbing.Hash) (Input, error) {
	in := Input{Branch: branch}
	commits, err := newCommits(repo, pushed, append([]plumbing.Hash{current}, known...))
	if err != nil {
		return in, err
	}
	b := &budget{left: MaxRead}
	if err := in.addCommits(commits, b); err != nil {
		return in, err
	}
	cur, err := repo.CommitObject(current)
	if err != nil {
		return in, err
	}
	curTree, err := cur.Tree()
	if err != nil {
		return in, err
	}
	mergedTree, err := object.GetTree(repo.Storer, tree)
	if err != nil {
		return in, err
	}
	in.Tip = TreeOf(mergedTree)
	if in.Final, err = treeChanges(curTree, mergedTree, b); err != nil || len(known) == 0 {
		return in, err
	}
	head, err := repo.CommitObject(pushed)
	if err != nil {
		return in, err
	}
	for _, h := range known {
		if err := in.leaveOutKnown(repo, head, mergedTree, h); err != nil {
			return in, err
		}
	}
	return in, nil
}

// Who names the authors of commits, for an answer: "Studio and Iris".
func Who(commits []*object.Commit) string {
	var names []string
	for _, c := range commits {
		if !slices.Contains(names, c.Author.Name) {
			names = append(names, c.Author.Name)
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// Plural is n and the word for it.
func Plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
