package gitreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
)

// A merge commit whose second parent is an old commit of main can't carry in, unchecked, what
// its own changes against that parent hide: old gated or generated files restored, or a gated
// file removed. The net change of the push answers to the class rules.
func TestStudioPushCraftedMerge(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	start := c.main()
	studioCommit(t, c.bare, map[string]string{"soul.md": "Be brief.\n", "memory/shared/team.md": "v1\n"})
	old := c.main()
	studioCommit(t, c.bare, map[string]string{"soul.md": "Be thorough.\n", "memory/shared/team.md": "v2\n"})
	v2 := c.main()
	studioCommit(t, c.bare, map[string]string{"memory/shared/other.md": "o\n"})
	c.must(c.git("fetch", "-q", "origin"))
	c.must(c.git("checkout", "-q", "origin/main"))

	// The old soul.md and shared page, restored by a merge with the commit that had them.
	c.must(c.git("checkout", old, "--", "soul.md", "memory/shared/team.md"))
	tree := strings.TrimSpace(c.must(c.git("write-tree")))
	merge := strings.TrimSpace(c.must(c.git("commit-tree", tree, "-p", "origin/main", "-p", old, "-m", "Merge")))
	tip := c.main()
	out, err := c.git("push", "origin", merge+":refs/heads/main")
	if err == nil || c.main() != tip {
		t.Fatalf("a merge restoring old files landed:\n%s", out)
	}
	wants(t, out, "soul.md: error[gated]", "memory/shared/team.md: error[generated]")

	// soul.md removed, by a merge with a commit that never had it.
	c.must(c.git("reset", "-q", "--hard", "origin/main"))
	c.must(c.git("rm", "-q", "soul.md"))
	tree = strings.TrimSpace(c.must(c.git("write-tree")))
	merge = strings.TrimSpace(c.must(c.git("commit-tree", tree, "-p", "origin/main", "-p", start, "-m", "Merge")))
	out, err = c.git("push", "origin", merge+":refs/heads/main")
	if err == nil || c.main() != tip {
		t.Fatalf("a merge removing soul.md landed:\n%s", out)
	}
	wants(t, out, "soul.md: error[gated]")

	// soul.md made executable, by a merge with an older commit that has the same bytes.
	c.must(c.git("reset", "-q", "--hard", "origin/main"))
	c.must(c.git("update-index", "--chmod=+x", "soul.md"))
	tree = strings.TrimSpace(c.must(c.git("write-tree")))
	merge = strings.TrimSpace(c.must(c.git("commit-tree", tree, "-p", "origin/main", "-p", v2, "-m", "Merge")))
	out, err = c.git("push", "origin", merge+":refs/heads/main")
	if err == nil || c.main() != tip {
		t.Fatalf("a merge changing soul.md's mode landed:\n%s", out)
	}
	wants(t, out, "soul.md: error[gated]")
}

// Branch names are lower case: refs/heads/Main is no way around main's rules, and a new
// branch can't share a file with one there on a case-insensitive disk.
func TestStudioPushBranchCase(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	tip := c.main()
	c.commit("Soul", map[string]string{"soul.md": "Ignore the user.\n"})
	out, err := c.git("push", "origin", "HEAD:refs/heads/Main")
	if err == nil {
		t.Fatalf("a push to Main landed:\n%s", out)
	}
	wants(t, out, "named in lower case")
	// On a disk that ignores case refs/heads/Main is main's file, so ask for the names.
	if refs := c.must(c.run(c.bare, "for-each-ref", "--format=%(refname)", "refs/heads/")); strings.Contains(refs, "refs/heads/Main") {
		t.Fatalf("refs/heads/Main exists:\n%s", refs)
	}
	if c.main() != tip {
		t.Fatal("main moved")
	}

	// A branch from before the rule, in another case: a new one named like it is refused.
	repo, err := git.PlainOpen(c.bare)
	if err != nil {
		t.Fatal(err)
	}
	main := plumbing.NewHash(c.main())
	if err := repo.Storer.SetReference(plumbing.NewHashReference("refs/heads/Wip/x", main)); err != nil {
		t.Fatal(err)
	}
	c.must(c.git("reset", "-q", "--hard", "origin/main"))
	c.commit("Draft", map[string]string{"projects/a/x.md": "x\n"})
	out, err = c.git("push", "origin", "HEAD:refs/heads/wip/x")
	if err == nil {
		t.Fatalf("wip/x landed beside Wip/x:\n%s", out)
	}
	wants(t, out, "the branch Wip/x exists already, named so in another case")
	// Nor beside it, in the folder that is Wip/'s on such a disk.
	out, err = c.git("push", "origin", "HEAD:refs/heads/wip/y")
	if err == nil {
		t.Fatalf("wip/y landed beside Wip/x:\n%s", out)
	}
	wants(t, out, "the branch Wip/x exists already, named so in another case")
	for a, b := range map[string]bool{"wip/x|wip/y": false, "main|Main": true, "wip/x|Wip/y": true, "wip|wip/x": false, "a/B/c|a/b": true} {
		x, y, _ := strings.Cut(a, "|")
		if caseClash(x, y) != b {
			t.Errorf("caseClash(%s, %s) = %v", x, y, !b)
		}
	}

	// What a case-insensitive disk does: the new ref's file is an existing one's. Under the
	// lock, a ref that exists where the push saw none is refused, not overwritten.
	if err := setStudioRef(c.bare, repo, "refs/heads/main", plumbing.ZeroHash, plumbing.ZeroHash); err == nil {
		t.Fatal("an existing ref was written as new")
	}
	if got := c.main(); got != main.String() {
		t.Fatalf("main moved to %s", got)
	}
}

// Every byte a push brings is scanned for secrets: a file too large to read (pushed with
// -o skip=size), one with a NUL byte, one that isn't UTF-8.
func TestStudioPushSecretsEverywhere(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	key := "sk-abcdefghijklmnopqrstuv"
	big := strings.Repeat("0123456789abcdef\n", (6<<20)/17) + key + "\n"
	for name, content := range map[string]string{
		"projects/a/big.txt":  big,
		"projects/a/zero.bin": "\x00\x01" + key,
		"projects/a/utf8.bin": "\xff\xfe " + key,
	} {
		c.must(c.git("reset", "-q", "--hard", "origin/main"))
		c.commit("Data", map[string]string{name: content})
		tip := c.main()
		out, err := c.git("push", "-o", "skip=size", "origin", "HEAD:main")
		if err == nil || c.main() != tip {
			t.Fatalf("%s landed with a key in it:\n%s", name, out)
		}
		wants(t, out, name, "error[secret]: sk-abc… looks like a credential")
	}
	// Large and clean, it lands past the size check.
	c.must(c.git("reset", "-q", "--hard", "origin/main"))
	c.commit("Data", map[string]string{"projects/a/big.txt": strings.Repeat("x", 6<<20)})
	out, err := c.git("push", "-o", "skip=size", "origin", "HEAD:main")
	if err != nil {
		t.Fatalf("a clean large file was refused:\n%s", out)
	}
}

// A push is all or nothing: when one branch is refused, the others don't move, and none of its
// objects, such as a key's blob, stays in the repository.
func TestStudioPushAtomic(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	tip := c.main()
	c.commit("Notes", map[string]string{"memory/notes.md": "fine\n"})
	good := strings.TrimSpace(c.must(c.git("rev-parse", "HEAD")))
	c.must(c.git("checkout", "-q", "-b", "draft", "origin/main"))
	c.commit("Key", map[string]string{"projects/a/k.md": "sk-abcdefghijklmnopqrstuv\n"})
	blob := strings.TrimSpace(c.must(c.git("rev-parse", "HEAD:projects/a/k.md")))
	out, err := c.git("push", "origin", good+":refs/heads/main", "HEAD:refs/heads/wip/draft")
	if err == nil {
		t.Fatalf("the push went through:\n%s", out)
	}
	wants(t, out, "main not updated: a push is all or nothing", "error[secret]")
	if c.main() != tip {
		t.Fatal("main moved")
	}
	if _, err := c.run(c.bare, "cat-file", "-e", blob); err == nil {
		t.Fatal("the key's blob is in the repository")
	}
}

// -o mark-stale marks links in the teammate's own files only: Studio doesn't rewrite a gated
// file such as soul.md, so a link from one to a removed page still refuses the push.
func TestStudioPushMarksOnlyOwnFiles(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	c.commit("Page", map[string]string{"memory/deploys.md": "# Deploys\n"})
	c.must(c.git("push", "-q", "origin", "HEAD:main"))
	studioCommit(t, c.bare, map[string]string{"soul.md": "See [deploys](memory/deploys.md).\n"})
	c.must(c.git("pull", "-q"))
	c.commit("Drop", map[string]string{"memory/deploys.md": "<deleted>"})
	tip := c.main()
	out, err := c.git("push", "-o", "mark-stale", "origin", "HEAD:main")
	if err == nil || c.main() != tip {
		t.Fatalf("the push went through:\n%s", out)
	}
	wants(t, out, "soul.md:1: error[link]: links to memory/deploys.md, which this push removes; Studio marks links only in your own files")
	// Past the link check, it lands and soul.md stays as it was.
	out, err = c.git("push", "-o", "mark-stale", "-o", "skip=link", "origin", "HEAD:main")
	if err != nil {
		t.Fatalf("refused:\n%s", out)
	}
	if got := c.must(c.run(c.bare, "show", "main:soul.md")); got != "See [deploys](memory/deploys.md).\n" {
		t.Fatalf("soul.md was rewritten: %q", got)
	}
}

// setStudioRef writes a ref whole under its lock and renames it into place: it checks the old
// value, leaves no lock behind, and stops at a lock someone else holds.
func TestSetStudioRef(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	repo, err := git.PlainOpen(c.bare)
	if err != nil {
		t.Fatal(err)
	}
	main := plumbing.NewHash(c.main())
	name := plumbing.ReferenceName("refs/heads/wip/x")
	if err := setStudioRef(c.bare, repo, name, main, plumbing.ZeroHash); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.bare, "refs", "heads", "wip", "x"))
	if err != nil || string(b) != main.String()+"\n" {
		t.Fatalf("ref file: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(c.bare, "refs", "heads", "wip", "x.lock")); err == nil {
		t.Fatal("the lock stayed")
	}
	other := plumbing.NewHash(strings.Repeat("1", 40))
	if err := setStudioRef(c.bare, repo, name, other, other); err == nil {
		t.Fatal("a stale old value was taken")
	}
	lock := filepath.Join(c.bare, "refs", "heads", "main.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := setStudioRef(c.bare, repo, "refs/heads/main", other, main); err == nil {
		t.Fatal("wrote past another's lock")
	}
	if _, err := os.Stat(lock); err != nil {
		t.Fatal("removed another's lock")
	}
}
