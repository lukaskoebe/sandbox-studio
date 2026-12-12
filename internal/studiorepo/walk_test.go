package studiorepo

import (
	"slices"
	"strings"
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

// A path a clone on Windows couldn't check out is refused: device names with any extension, a
// trailing dot or space, characters Windows doesn't take. Removing one is fine.
func TestUnportableNames(t *testing.T) {
	for p, bad := range map[string]bool{
		"projects/a/nul.bin":     true,
		"projects/CON/x.md":      true,
		"memory/aux.md":          true,
		"projects/a/com1.txt":    true,
		"projects/a/LPT9":        true,
		"projects/a/x.":          true,
		"projects/a /x.md":       true,
		"projects/a/what?.md":    true,
		"projects/a/a:b.md":      true,
		"projects/a/zero.bin":    false,
		"projects/a/console.md":  false,
		"projects/a/nullable.md": false,
		"projects/a/com10.md":    false,
		"projects/a/.hidden":     false,
	} {
		ds := checkChange(Input{Branch: Branch}, Change{Path: p, New: []byte("x\n"), Size: 2}, scanSecrets)
		got := slices.ContainsFunc(ds, func(d Diagnostic) bool {
			return d.Code == CodeLayout && strings.Contains(d.Message, "Windows")
		})
		if got != bad {
			t.Errorf("%s: %v", p, ds)
		}
	}
	if ds := checkChange(Input{Branch: Branch}, Change{Path: "projects/a/nul.bin", Deleted: true}, scanSecrets); len(ds) != 0 {
		t.Errorf("removing one: %v", ds)
	}
}
