package studiorepo

import (
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

// Commits of one second are walked in no particular order: one the boundary reaches is still
// not taken as new, also when the walk got to it first through a merge's second parent.
func TestNewCommitsSameSecond(t *testing.T) {
	tr := newRepo(t)
	sig := iris
	commit := func(parent plumbing.Hash, p string) plumbing.Hash {
		h, err := CommitFiles(tr.r.Storer, parent, map[string][]byte{p: []byte(p + "\n")}, sig, p)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	root := commit(plumbing.ZeroHash, "memory/root.md")
	a := commit(root, "memory/a.md")
	b := commit(a, "memory/b.md")
	c := commit(b, "memory/c.md")
	tc, err := tr.r.CommitObject(c)
	if err != nil {
		t.Fatal(err)
	}
	merge, err := MergeCommit(tr.r, c, a, tc.TreeHash, sig, "Merge")
	if err != nil {
		t.Fatal(err)
	}
	got, err := newCommits(tr.r, merge, []plumbing.Hash{c})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Hash != merge {
		var names []string
		for _, g := range got {
			names = append(names, g.Message)
		}
		t.Fatalf("new commits: %v", names)
	}
}
