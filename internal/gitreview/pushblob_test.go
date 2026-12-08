package gitreview

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestPushBlob: the versions a push review's diff names in its index lines, and the ones
// its commits change, read back whole for the diff to show the lines between its hunks;
// other objects of the staging repository, large files and binary ones aren't read.
func TestPushBlob(t *testing.T) {
	h := newHarness(t)
	h.svc.Limits.MaxBlob = 4 << 10
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	long := func(changed map[int]string) string {
		var b strings.Builder
		for i := 1; i <= 60; i++ {
			if s, ok := changed[i]; ok {
				b.WriteString(s + "\n")
			} else {
				b.WriteString("line " + strings.Repeat("x", i%7) + "\n")
			}
		}
		return b.String()
	}
	first, second := long(map[int]string{5: "first"}), long(map[int]string{5: "first", 50: "second"})
	commitFile(t, repo, "long.txt", long(nil), "Add long")
	if err := push(repo, "refs/heads/main:refs/heads/main", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	h.decide(t, h.approvals(t, KindPush, store.StatusPending)[0], integrations.Allow, "")
	commitFile(t, repo, "long.txt", first, "Edit five")
	commitFile(t, repo, "long.txt", second, "Edit fifty")
	commitFile(t, repo, "big.txt", strings.Repeat("y", 5<<10), "Add big")
	commitFile(t, repo, "bin.dat", "a\x00b\n", "Add binary")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	a := h.approvals(t, KindPush, store.StatusPending)[0]
	d, _ := h.svc.GitDetail(h.ctx, a)
	index := regexp.MustCompile(`(?m)^index ([0-9a-f]+)\.\.([0-9a-f]+)`)
	_, longDiff, _ := strings.Cut(d.Review.Diff, "diff --git a/long.txt")
	m := index.FindStringSubmatch(longDiff)
	if m == nil || !agentproto.IsObjectID(m[1]) || !agentproto.IsObjectID(m[2]) {
		t.Fatalf("diff without whole IDs:\n%s", d.Review.Diff)
	}
	for _, c := range []struct{ id, want string }{{m[1], long(nil)}, {m[2], second}} {
		got, err := h.svc.PushBlob(h.ctx, h.env.ID, a.ID, c.id)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %v %q", c.id, err, got)
		}
	}
	// The middle version shows only in the diffs of the commits that make and replace it.
	if len(d.Review.Commits) != 4 {
		t.Fatalf("commits = %+v", d.Review.Commits)
	}
	cd, err := h.svc.CommitDiff(h.ctx, h.env.ID, a.ID, d.Review.Commits[3].SHA)
	if err != nil {
		t.Fatal(err)
	}
	mid := index.FindStringSubmatch(cd.Diff)
	if mid == nil {
		t.Fatalf("commit diff without IDs:\n%s", cd.Diff)
	}
	if got, err := h.svc.PushBlob(h.ctx, h.env.ID, a.ID, mid[2]); err != nil || string(got) != first {
		t.Errorf("a commit's version: %v %q", err, got)
	}
	// Large and binary files aren't shown.
	for _, name := range []string{"big.txt", "bin.dat"} {
		if _, err := h.svc.PushBlob(h.ctx, h.env.ID, a.ID, blobOf(t, repo, name)); !errors.Is(err, ErrNotShown) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Objects the review doesn't show aren't read: the forge's README, a folder, a commit.
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{
		blobOf(t, repo, "README.md"), commit.TreeHash.String(), head.Hash().String(),
		strings.Repeat("0", 40), "HEAD", m[1][:12], strings.ToUpper(m[1]),
	} {
		if _, err := h.svc.PushBlob(h.ctx, h.env.ID, a.ID, id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
	}
	// It stays readable once approved.
	h.decide(t, a, integrations.Allow, "")
	if got, err := h.svc.PushBlob(h.ctx, h.env.ID, a.ID, m[2]); err != nil || string(got) != second {
		t.Errorf("after approval: %v %q", err, got)
	}
}

// blobOf is the ID of file name at the head of repo.
func blobOf(t *testing.T, repo *git.Repository, name string) string {
	t.Helper()
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	c, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.File(name)
	if err != nil {
		t.Fatal(err)
	}
	return f.Hash.String()
}
