package repobackup_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/lukaskoebe/sandbox-studio/internal/repobackup"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

func commit(t *testing.T, dir, text string) {
	t.Helper()
	repo, err := studiorepo.Init(dir, "Iris", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := studiorepo.CommitChecked(repo, studiorepo.CommitRequest{Files: map[string][]byte{"projects/a/note.md": []byte(text)},
		Author: studiorepo.Studio, Message: "Note"}, nil); err != nil {
		t.Fatal(err)
	}
}

func note(t *testing.T, dir string) string {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		t.Fatal(err)
	}
	c, err := repo.CommitObject(ref.Hash())
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.File("projects/a/note.md")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := f.Contents()
	return s
}

func TestCopyKeepsWhatWasThere(t *testing.T) {
	data := t.TempDir()
	src, dst := filepath.Join(data, "studio-repos"), repobackup.For(filepath.Join(data, "studio-1.db"))
	repo := filepath.Join(src, "env", "iris.git")
	commit(t, repo, "first\n")
	// What a push leaves half-written isn't copied.
	for _, p := range []string{"refs/heads/main.lock", "objects/pack/tmp_pack_1"} {
		p = filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := repobackup.Copy(src, dst); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "refs/heads/main.lock")); err != nil {
		t.Fatal(err)
	}
	commit(t, repo, "second\n")
	copied := filepath.Join(dst, "env", "iris.git")
	if got := note(t, copied); got != "first\n" {
		t.Errorf("the copy says %q", got)
	}
	for _, p := range []string{"refs/heads/main.lock", "objects/pack/tmp_pack_1"} {
		if _, err := os.Stat(filepath.Join(copied, p)); err == nil {
			t.Errorf("%s was copied", p)
		}
	}
	// The copy stands by itself once the repository is gone.
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	if got := note(t, copied); got != "first\n" {
		t.Errorf("without the original, the copy says %q", got)
	}
	if err := repobackup.Copy(dst, dst); err == nil {
		t.Error("a copy over one that is there went through")
	}
	if err := repobackup.Copy(src, filepath.Join(data, "none.repos")); err != nil {
		t.Errorf("no repositories: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "none.repos")); err == nil {
		t.Error("a copy of nothing was made")
	}
}
