package gitreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// studioClone is a computer's ~/studio and the bare repository on the host, with real git.
type studioClone struct {
	t    *testing.T
	run  func(dir string, args ...string) (string, error)
	work string
	bare string
	url  string
}

func (c *studioClone) must(out string, err error) string {
	c.t.Helper()
	if err != nil {
		c.t.Fatalf("%v\n%s", err, out)
	}
	return out
}

func (c *studioClone) git(args ...string) (string, error) { return c.run(c.work, args...) }

func (c *studioClone) write(files map[string]string) {
	c.t.Helper()
	for p, content := range files {
		full := filepath.Join(c.work, filepath.FromSlash(p))
		if content == "<deleted>" {
			if err := os.Remove(full); err != nil {
				c.t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			c.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			c.t.Fatal(err)
		}
	}
}

// commit writes files and commits them.
func (c *studioClone) commit(msg string, files map[string]string) {
	c.t.Helper()
	c.write(files)
	c.must(c.git("add", "-A"))
	c.must(c.git("commit", "-q", "-m", msg))
}

func (c *studioClone) main() string {
	c.t.Helper()
	return strings.TrimSpace(c.must(c.run(c.bare, "rev-parse", "refs/heads/main")))
}

// objects counts the bare repository's object files: loose objects and packs.
func (c *studioClone) objects() int {
	c.t.Helper()
	n := 0
	_ = filepath.WalkDir(filepath.Join(c.bare, "objects"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(p, string(filepath.Separator)+"info"+string(filepath.Separator)) {
			n++
		}
		return nil
	})
	return n
}

func newStudioClone(t *testing.T, h *harness, gitEmail string) *studioClone {
	t.Helper()
	run := gitRunner(t)
	g, tm := studioGuest(t, h, true)
	if gitEmail != "" {
		tm.GitName, tm.GitEmail = "Agent", gitEmail
		if _, err := h.st.UpdateTeammate(h.ctx, tm); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	c := &studioClone{t: t, run: run, work: filepath.Join(home, "studio"), bare: h.svc.studioRepoPath(h.env.ID, tm.ID),
		url: g.srv.URL + "/studio/teammate.git"}
	c.must(run(home, "clone", "-q", "-c", "pull.rebase=true", "--", c.url, "studio"))
	return c
}

// studioCommit lands a commit by Studio on the bare repository's main, as automatic memory or
// an upgrade would.
func studioCommit(t *testing.T, bare string, files map[string]string) {
	t.Helper()
	repo, err := git.PlainOpen(bare)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := repo.Reference(plumbing.NewBranchReferenceName("main"), false)
	if err != nil {
		t.Fatal(err)
	}
	content := map[string][]byte{}
	for p, c := range files {
		content[p] = []byte(c)
	}
	sig := studiorepo.Studio
	sig.When = time.Now()
	h, err := studiorepo.CommitFiles(repo.Storer, ref.Hash(), content, sig, "Studio's change")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Storer.SetReference(plumbing.NewHashReference(ref.Name(), h)); err != nil {
		t.Fatal(err)
	}
}

func wants(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("want %q in:\n%s", w, out)
		}
	}
}

// A refused push leaves no objects in the repository: they wait in a quarantine that goes with
// the push.
func TestStudioPushQuarantine(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	before := c.objects()
	c.commit("Big", map[string]string{"memory/README.md": "mine\n", "projects/data/blob.txt": strings.Repeat("data ", 20000)})
	refused := strings.TrimSpace(c.must(c.git("rev-parse", "HEAD")))
	if out, err := c.git("push", "origin", "HEAD:main"); err == nil {
		t.Fatalf("the push went through:\n%s", out)
	}
	if after := c.objects(); after != before {
		t.Errorf("a refused push left %d object files (%d before)", after, before)
	}
	if _, err := c.run(c.bare, "cat-file", "-e", refused); err == nil {
		t.Error("the refused commit is in the repository")
	}
	if left, _ := filepath.Glob(filepath.Join(c.bare, quarantinePrefix+"*")); len(left) > 0 {
		t.Errorf("quarantines left: %v", left)
	}
	// An accepted push lands its objects, and git finds them.
	c.must(c.git("reset", "-q", "--hard", "HEAD~1"))
	c.commit("Data", map[string]string{"projects/data/blob.txt": strings.Repeat("data ", 20000)})
	c.must(c.git("push", "-q", "origin", "HEAD:main"))
	c.must(c.run(c.bare, "fsck", "--no-progress", "--strict"))
	if got := c.main(); got != strings.TrimSpace(c.must(c.git("rev-parse", "HEAD"))) {
		t.Errorf("main is %s", got)
	}
	// A fresh clone has everything.
	c.must(c.run(t.TempDir(), "clone", "-q", c.url, "again"))
}

// A push behind main is merged when main's newer commits change other files, and refused when
// they change the same ones.
func TestStudioPushMerge(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	c.commit("Pages", map[string]string{"memory/a.md": "a\n", "memory/b.md": "b\n"})
	c.must(c.git("push", "-q", "origin", "HEAD:main"))

	studioCommit(t, c.bare, map[string]string{"memory/a.md": "a, by Studio\n"})
	c.commit("Mine", map[string]string{"memory/b.md": "b, by me\n", "one-time/2026-12-12/r.md": "[a](../../memory/a.md)\n"})
	out := c.must(c.git("push", "origin", "HEAD:main"))
	wants(t, out, "remote: Sandbox Studio: main had 1 newer commit by Studio; Studio merged your push with them. git pull to get them.")
	merge := c.main()
	c.must(c.git("pull", "-q"))
	if got := strings.TrimSpace(c.must(c.git("rev-parse", "HEAD"))); got != merge {
		t.Errorf("after the pull HEAD is %s, main %s", got, merge)
	}
	if b, _ := os.ReadFile(filepath.Join(c.work, "memory", "a.md")); string(b) != "a, by Studio\n" {
		t.Errorf("memory/a.md: %q", b)
	}

	// The same file on both sides: refused, and main stays.
	studioCommit(t, c.bare, map[string]string{"memory/b.md": "b, by Studio\n"})
	c.commit("Again", map[string]string{"memory/b.md": "b, by me again\n"})
	before := c.main()
	out, err := c.git("push", "origin", "HEAD:main")
	if err == nil {
		t.Fatalf("an overlapping push went through:\n%s", out)
	}
	wants(t, out, "remote: Sandbox Studio: push to main refused: main has 1 newer commit by Studio that change files you change too: memory/b.md",
		"remote: git pull --rebase, then push again.")
	if c.main() != before {
		t.Error("a refused merge moved main")
	}
	// As told: pull --rebase and push. The rebase stops on the conflict; take ours.
	if out, err := c.git("pull", "--rebase", "-q"); err == nil {
		t.Fatalf("the rebase had no conflict:\n%s", out)
	}
	c.write(map[string]string{"memory/b.md": "b, by both\n"})
	c.must(c.git("add", "memory/b.md"))
	c.must(c.run(c.work, "-c", "core.editor=true", "rebase", "--continue"))
	out = c.must(c.git("push", "origin", "HEAD:main"))
	wants(t, out, "remote: Sandbox Studio: main updated; 1 file checked")

	// Pushing what main has already says so.
	out = c.must(c.git("push", "origin", "HEAD~1:refs/heads/main"))
	wants(t, out, "remote: Sandbox Studio: main has these commits already")
}

func TestStudioPushOptions(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	c.commit("Pages", map[string]string{
		"memory/deploys.md": "# Deploys\n",
		"memory/inbox.md":   "- see [deploys](deploys.md)\n",
	})
	c.must(c.git("push", "-q", "origin", "HEAD:main"))

	// Removing a linked page is refused, and with -o mark-stale lands with the links marked.
	c.commit("Gone", map[string]string{"memory/deploys.md": "<deleted>"})
	out, err := c.git("push", "origin", "HEAD:main")
	if err == nil {
		t.Fatalf("pushed:\n%s", out)
	}
	wants(t, out, "remote: memory/inbox.md:1: error[link]: links to memory/deploys.md, which this push removes; change the link in the same push, or push with -o mark-stale")
	gone := strings.TrimSpace(c.must(c.git("rev-parse", "--short=7", "HEAD")))
	out = c.must(c.git("push", "-o", "mark-stale", "origin", "HEAD:main"))
	wants(t, out, "remote: memory/inbox.md:1: warning[link]: links to memory/deploys.md, which this push removes; Studio marks the link stale",
		"remote: Studio marked the links to the removed files stale, in a commit on top: memory/inbox.md. git pull to get it.")
	c.must(c.git("pull", "-q"))
	inbox, _ := os.ReadFile(filepath.Join(c.work, "memory", "inbox.md"))
	if want := `- see [deploys](deploys.md "stale since ` + gone + `: page removed")` + "\n"; string(inbox) != want {
		t.Errorf("inbox.md: %q, want %q", inbox, want)
	}
	if who := strings.TrimSpace(c.must(c.git("log", "-1", "--format=%an: %s"))); who != "Studio: Mark the links to removed files stale" {
		t.Errorf("the marks' commit: %s", who)
	}

	// The page is back: Studio takes the marks off.
	c.commit("Back", map[string]string{"memory/deploys.md": "# Deploys, again\n"})
	out = c.must(c.git("push", "origin", "HEAD:main"))
	wants(t, out, "remote: Studio took the stale marks off links whose files are back, in a commit on top: memory/inbox.md.")
	c.must(c.git("pull", "-q"))
	if inbox, _ := os.ReadFile(filepath.Join(c.work, "memory", "inbox.md")); string(inbox) != "- see [deploys](deploys.md)\n" {
		t.Errorf("unmarked inbox.md: %q", inbox)
	}

	// skip=link lets a broken link past, says so, and notes it on the commit.
	c.commit("Broken", map[string]string{"one-time/2026-12-12/r.md": "[x](nowhere.md)\n"})
	out = c.must(c.git("push", "-o", "skip=link", "origin", "HEAD:main"))
	wants(t, out, "remote: one-time/2026-12-12/r.md:1: warning[link]: nowhere.md does not exist (pushed past it with -o skip=link)")
	pushed := strings.TrimSpace(c.must(c.git("rev-parse", "HEAD")))
	c.must(c.run(c.bare, "fetch", "-q", ".", "refs/notes/studio:refs/notes/commits"))
	if note := c.must(c.run(c.bare, "notes", "show", pushed)); !strings.Contains(note, "Pushed with -o skip=link, past:\none-time/2026-12-12/r.md:1: warning[link]") {
		t.Errorf("note: %s", note)
	}

	// Never skip a secret; an unknown option is refused.
	c.commit("Key", map[string]string{"memory/k.md": "sk-abcdefghijklmnopqrstuv\n"})
	out, _ = c.git("push", "-o", "skip=secret", "origin", "HEAD:main")
	wants(t, out, "remote: Sandbox Studio: push refused: -o skip=secret: a push may skip only the link and size checks")
	out, _ = c.git("push", "-o", "force", "origin", "HEAD:main")
	wants(t, out, `unknown push option "force"`)
}

func TestStudioPushAuthor(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "agent@example.com")
	c.commit("Mine", map[string]string{"memory/x.md": "x\n"})
	c.must(c.git("push", "-q", "origin", "HEAD:main"))
	c.write(map[string]string{"memory/y.md": "y\n"})
	c.must(c.git("add", "-A"))
	c.must(c.git("-c", "user.name=Ada", "-c", "user.email=ada@example.com", "commit", "-q", "--author=Ada <ada@example.com>", "-m", "Not mine"))
	out, err := c.git("push", "origin", "HEAD:main")
	if err == nil {
		t.Fatalf("pushed:\n%s", out)
	}
	wants(t, out, "remote: error[author]: authored by Ada <ada@example.com>; commits here are Iris's own, as <agent@example.com>.")
	c.must(c.git("commit", "-q", "--amend", "--no-edit", "--reset-author"))
	c.must(c.git("push", "-q", "origin", "HEAD:main"))
}

// TestStudioPushReservedAuthor: no push carries Studio's, Studio Memory's or the user's address,
// whose commits memory trusts, as author or committer: also from a teammate without a git
// email, whose author isn't otherwise checked (review finding 6).
func TestStudioPushReservedAuthor(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	c.commit("Mine", map[string]string{"memory/x.md": "x\n"})
	c.must(c.git("push", "-q", "origin", "HEAD:main"))
	for _, who := range []string{"Studio user <user@studio.internal>", "Studio Memory <memory@studio.internal>", "Studio <studio@studio.internal>"} {
		c.write(map[string]string{"memory/y.md": who + "\n"})
		c.must(c.git("add", "-A"))
		c.must(c.git("commit", "-q", "--author="+who, "-m", "As someone else"))
		out, err := c.git("push", "origin", "HEAD:main")
		if err == nil {
			t.Fatalf("pushed as %s:\n%s", who, out)
		}
		wants(t, out, "remote: error[author]: made as <")
		c.must(c.git("reset", "-q", "--hard", "HEAD~1"))
	}
	// As committer too: the runner's environment names the committer, so the commit is made
	// by hand.
	c.write(map[string]string{"memory/z.md": "z\n"})
	c.must(c.git("add", "-A"))
	tree := strings.TrimSpace(c.must(c.git("write-tree")))
	parent := strings.TrimSpace(c.must(c.git("rev-parse", "HEAD")))
	raw := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(raw, []byte("tree "+tree+"\nparent "+parent+"\nauthor Agent <agent@example.com> 1765500000 +0000\n"+
		"committer Studio user <user@studio.internal> 1765500000 +0000\n\nCommitted as the user\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash := strings.TrimSpace(c.must(c.git("hash-object", "-t", "commit", "-w", raw)))
	c.must(c.git("reset", "-q", "--hard", hash))
	if out, err := c.git("push", "origin", "HEAD:main"); err == nil || !strings.Contains(out, "made as <user@studio.internal>") {
		t.Fatalf("pushed with the user as committer: %v\n%s", err, out)
	}
}

// TestStudioPushReadsStorageUnderLock: a push that waited for the repository's lock while the
// teammate's memory moved into it is checked as memory (review finding 3): the teammate is
// read again under the lock, not taken from before it.
func TestStudioPushReadsStorageUnderLock(t *testing.T) {
	h := newHarness(t)
	run := gitRunner(t)
	g, tm := studioGuest(t, h, true)
	home := t.TempDir()
	c := &studioClone{t: t, run: run, work: filepath.Join(home, "studio"), bare: h.svc.studioRepoPath(h.env.ID, tm.ID), url: g.srv.URL + "/studio/teammate.git"}
	c.must(run(home, "clone", "-q", "--", c.url, "studio"))
	c.commit("Notes", map[string]string{"memory/topic/x.md": "no front matter\n"})
	// The client's pre-push hook runs between git's two requests: it says the refs were read,
	// then waits while the test takes the lock, so the push itself is read as it was and waits.
	signal := filepath.Join(home, "refs-read")
	hook := filepath.Join(c.work, ".git", "hooks", "pre-push")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+filepath.ToSlash(signal)+"'\nsleep 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pushed := make(chan string, 1)
	go func() {
		out, _ := c.git("push", "origin", "HEAD:main")
		pushed <- out
	}()
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(signal); err == nil {
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("the push never read the refs")
		}
	}
	held, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = h.svc.WriteStudioRepo(tm, func(*git.Repository, studiorepo.CommitFunc) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	time.Sleep(1500 * time.Millisecond) // the hook is done; the push waits for the lock
	if _, err := h.st.SetTeammateMemoryStorage(h.ctx, h.env.ID, tm.ID, store.MemoryInRepository); err != nil {
		t.Fatal(err)
	}
	close(release)
	wants(t, <-pushed, "remote: memory/topic/x.md:1: error[front-matter]")
}

// The guest's wip/ rescue: a commit of the working tree with the branch's last wip commit as a
// second parent, so each turn's push is a fast-forward.
func TestStudioWipBranch(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	for i, content := range []string{"first draft\n", "second draft\n"} {
		c.write(map[string]string{"one-time/2026-12-12/draft.md": content})
		c.must(c.git("add", "-A"))
		wt := strings.TrimSpace(c.must(c.git("write-tree")))
		c.must(c.git("reset", "-q"))
		args := []string{"commit-tree", wt, "-p", "HEAD", "-m", "Work in progress"}
		if i > 0 {
			args = append(args, "-p", "refs/remotes/origin/wip/c1")
		}
		commit := strings.TrimSpace(c.must(c.git(args...)))
		out := c.must(c.git("push", "origin", commit+":refs/heads/wip/c1"))
		wants(t, out, "remote: Sandbox Studio: wip/c1 updated")
	}
	if got := c.must(c.run(c.bare, "show", "wip/c1:one-time/2026-12-12/draft.md")); got != "second draft\n" {
		t.Errorf("wip/c1 has %q", got)
	}
}

// A later rescue whose HEAD took in what Studio and the user put on main since is checked for what
// the turn left, not for theirs.
func TestStudioWipAfterMain(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	rescue := func() (string, error) {
		c.must(c.git("add", "-A"))
		wt := strings.TrimSpace(c.must(c.git("write-tree")))
		c.must(c.git("reset", "-q"))
		args := []string{"commit-tree", wt, "-p", "HEAD", "-m", "Work in progress"}
		if _, err := c.git("rev-parse", "-q", "--verify", "refs/remotes/origin/wip/c1"); err == nil {
			args = append(args, "-p", "refs/remotes/origin/wip/c1")
		}
		return c.git("push", "origin", strings.TrimSpace(c.must(c.git(args...)))+":refs/heads/wip/c1")
	}
	c.write(map[string]string{"one-time/2026-12-12/draft.md": "first\n"})
	c.must(rescue())
	// Studio writes a generated file and one more, which the agent pulls.
	studioCommit(t, c.bare, map[string]string{"one-time/README.md": "Studio's own words\n", "memory/note.md": "a note\n"})
	c.must(c.git("pull", "-q"))
	c.write(map[string]string{"one-time/2026-12-12/draft.md": "second\n"})
	wants(t, c.must(rescue()), "remote: Sandbox Studio: wip/c1 updated")
	if got := c.must(c.run(c.bare, "show", "wip/c1:memory/note.md")); got != "a note\n" {
		t.Errorf("wip/c1 has %q", got)
	}
	// The turn's own change of a generated file is still refused.
	c.write(map[string]string{"one-time/README.md": "the agent's words\n"})
	out, err := rescue()
	if err == nil {
		t.Fatalf("a changed generated file went through: %s", out)
	}
	wants(t, out, "error[generated]")
	// And main takes nothing on the word of another branch: Studio's address stays Studio's.
	c.must(c.git("checkout", "-q", "--", "one-time/README.md"))
	c.write(map[string]string{"memory/forged.md": "x\n"})
	c.must(c.git("add", "memory/forged.md"))
	c.must(c.git("commit", "-q", "-m", "Forged", "--author", "Studio <"+studiorepo.Studio.Email+">"))
	if out, err = c.git("push", "origin", "HEAD:main"); err == nil {
		t.Fatalf("a commit as Studio went through: %s", out)
	}
	wants(t, out, "error[author]")
}

func TestStudioUpgradeAndRemove(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	// A repository of an older layout: Studio upgrades it when it is next used.
	studioCommit(t, c.bare, map[string]string{".studio/schema.yaml": "layout: 1\n", "one-time/README.md": "old\n"})
	c.must(c.git("pull", "-q"))
	if s := c.must(c.git("log", "-1", "--format=%an: %s")); strings.TrimSpace(s) != "Studio: Studio repository layout 9" {
		t.Errorf("last commit: %s", s)
	}
	if b, _ := os.ReadFile(filepath.Join(c.work, "one-time", "README.md")); !strings.Contains(string(b), "one-time/<date>/**") {
		t.Errorf("one-time/README.md:\n%s", b)
	}
	env := filepath.Dir(c.bare)
	if err := h.svc.RemoveStudioRepo(h.env.ID, strings.TrimSuffix(filepath.Base(c.bare), ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.bare); !os.IsNotExist(err) {
		t.Errorf("the repository is still there: %v", err)
	}
	if err := h.svc.RemoveStudioRepos(h.env.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(env); !os.IsNotExist(err) {
		t.Errorf("the environment's folder is still there: %v", err)
	}
}

// The clone's prepare-commit-msg hook names a chat's commits by their chat, also with -m.
func TestStudioCommitHook(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	hook := filepath.Join(c.work, ".git", "hooks", "prepare-commit-msg")
	if err := os.WriteFile(hook, []byte(StudioCommitHook), 0o755); err != nil {
		t.Fatal(err)
	}
	c.write(map[string]string{"memory/x.md": "x\n"})
	c.must(c.git("add", "-A"))
	t.Setenv(agentproto.ChatEnv, "c-42")
	c.must(c.git("commit", "-q", "-m", "Notes"))
	if msg := c.must(c.git("log", "-1", "--format=%B")); strings.TrimSpace(msg) != "Notes\n\nChat: c-42" {
		t.Errorf("message: %q", msg)
	}
	c.must(c.git("commit", "-q", "--amend", "--no-edit"))
	if msg := c.must(c.git("log", "-1", "--format=%B")); strings.Count(msg, "Chat:") != 1 {
		t.Errorf("amended: %q", msg)
	}
	t.Setenv(agentproto.ChatEnv, "")
	c.write(map[string]string{"memory/y.md": "y\n"})
	c.must(c.git("add", "-A"))
	c.must(c.git("commit", "-q", "-m", "By hand"))
	if msg := c.must(c.git("log", "-1", "--format=%B")); strings.TrimSpace(msg) != "By hand" {
		t.Errorf("without a chat: %q", msg)
	}
}
