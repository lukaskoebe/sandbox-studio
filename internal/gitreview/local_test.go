package gitreview

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// gitRunner runs the host's git with a config of its own, as an agent in a sandbox would.
func gitRunner(t *testing.T) func(dir string, args ...string) (string, error) {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git binary")
	}
	home := t.TempDir()
	return func(dir string, args ...string) (string, error) {
		cmd := exec.Command(gitBin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/bin/false", "LC_ALL=C",
			"GIT_AUTHOR_NAME=Agent", "GIT_AUTHOR_EMAIL=agent@example.com",
			"GIT_COMMITTER_NAME=Agent", "GIT_COMMITTER_EMAIL=agent@example.com")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
}

// TestLocalForgeEndToEnd: a sandbox clones a working copy and a bare repository from a
// folder on this computer, over protocol v2 and v0, and its pushes reach them once approved.
// A push to the branch the working copy has checked out is refused by git, as a push to the
// folder would be.
func TestLocalForgeEndToEnd(t *testing.T) {
	run := gitRunner(t)
	h := newHarness(t)
	folder := t.TempDir()
	proj := filepath.Join(folder, "proj")
	must := func(out string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return out
	}
	must(run(folder, "init", "-q", "-b", "main", proj))
	if err := os.WriteFile(filepath.Join(proj, "README"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(run(proj, "add", "README"))
	must(run(proj, "commit", "-q", "-m", "First"))
	must(run(folder, "clone", "-q", "--bare", proj, filepath.Join(folder, "bare.git")))

	u, err := CheckForge("local", KindLocal, folder, "")
	if err != nil {
		t.Fatal(err)
	}
	f, err := h.st.CreateForge(h.ctx, store.Forge{ID: store.NewID(), EnvironmentID: h.env.ID, Name: "local", Kind: KindLocal, BaseURL: u.Base, Auth: store.ForgeAuthNone}, store.Secret{})
	if err != nil {
		t.Fatal(err)
	}
	if c, err := h.svc.TestForge(h.ctx, f, "proj"); err != nil || c.Branches != 1 {
		t.Fatalf("test forge: %+v %v", c, err)
	}
	if _, err := h.svc.TestForge(h.ctx, f, "missing"); err == nil {
		t.Fatal("a missing repository passed the test")
	}
	g := h.guest(t, h.env.ID, "one")
	home := t.TempDir()

	for _, c := range []struct{ repo, protocol, branch string }{
		{"proj", "2", "agent"},
		{"bare", "0", "agent-v0"},
	} {
		work := filepath.Join(home, c.repo)
		must(run(home, "-c", "protocol.version="+c.protocol, "clone", "-q", g.srv.URL+"/local/"+c.repo+".git", work))
		if err := os.WriteFile(filepath.Join(work, "agent.txt"), []byte("from the agent\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		must(run(work, "add", "agent.txt"))
		must(run(work, "commit", "-q", "-m", "Agent change"))
		if out := must(run(work, "push", "origin", "HEAD:refs/heads/"+c.branch)); !strings.Contains(out, "queued for review") {
			t.Fatalf("push: %s", out)
		}
		pending := h.approvals(t, KindPush, store.StatusPending)
		if len(pending) != 1 {
			t.Fatalf("%s: approvals = %d", c.repo, len(pending))
		}
		h.decide(t, pending[0], integrations.Allow, "")
		dir := proj
		if c.repo == "bare" {
			dir = filepath.Join(folder, "bare.git")
		}
		got := strings.TrimSpace(must(run(dir, "rev-parse", "refs/heads/"+c.branch)))
		if want := strings.TrimSpace(must(run(work, "rev-parse", "HEAD"))); got != want {
			t.Fatalf("%s: %s is %s, want %s", c.repo, c.branch, got, want)
		}
		// A fetch sees the approved branch.
		must(run(work, "-c", "protocol.version="+c.protocol, "fetch", "-q", "origin"))
		if out := must(run(work, "branch", "-r")); !strings.Contains(out, "origin/"+c.branch) {
			t.Fatalf("%s: fetched branches: %s", c.repo, out)
		}
	}

	// The branch the working copy has checked out: the review says so. Approved without
	// updating the copy, git refuses it.
	work := filepath.Join(home, "proj")
	must(run(work, "push", "-q", "origin", "HEAD:refs/heads/main"))
	pushMain := func() store.Approval {
		t.Helper()
		pending := h.approvals(t, KindPush, store.StatusPending)
		if len(pending) != 1 {
			t.Fatalf("approvals = %d", len(pending))
		}
		var rv PushReview
		if err := json.Unmarshal(pending[0].Payload, &rv); err != nil || !rv.CheckedOut {
			t.Fatalf("the review of a push to main doesn't say it is checked out: %+v %v", rv, err)
		}
		return pending[0]
	}
	a := pushMain()
	no := false
	k, _ := integrations.Set{h.svc}.Kind(KindPush)
	if err := k.Decide(h.ctx, a, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(PushOptions{UpdateCheckedOut: &no})}); err != nil {
		t.Fatal(err)
	}
	p, err := h.st.GitPushByApproval(h.ctx, h.env.ID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.State != store.PushFailed || !strings.Contains(p.Result, "checked out") {
		t.Fatalf("push to the checked-out branch: %s %q", p.State, p.Result)
	}

	// Pushed again, it updates the working copy's files, as approving does by default.
	p, err = h.svc.PushAgain(h.ctx, h.env.ID, a.ID)
	if err != nil || p.State != store.PushPushed || !strings.Contains(p.Result, "updated the files checked out") {
		t.Fatalf("push again: %+v %v", p, err)
	}
	// Git checks the file out with the working copy's line endings: CRLF on Windows.
	if b, err := os.ReadFile(filepath.Join(proj, "agent.txt")); err != nil || strings.ReplaceAll(string(b), "\r\n", "\n") != "from the agent\n" {
		t.Fatalf("the working copy's agent.txt = %q %v", b, err)
	}
	// Status as the user's git sees it, with the config Studio's push ran with: Windows' system
	// config sets core.autocrlf, which the test's own git leaves out.
	status := exec.Command("git", "-C", proj, "status", "--porcelain")
	status.Env = gitEnv("")
	if out, err := status.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("the working copy has changes after the push: %s %v", out, err)
	}

	// With changes of its own in the copy, git refuses to update it, and nothing is lost.
	if err := os.WriteFile(filepath.Join(proj, "README"), []byte("edited here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "second.txt"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(run(work, "add", "second.txt"))
	must(run(work, "commit", "-q", "-m", "Second"))
	must(run(work, "push", "-q", "origin", "HEAD:refs/heads/main"))
	a = pushMain()
	h.decide(t, a, integrations.Allow, "")
	if p, _ = h.st.GitPushByApproval(h.ctx, h.env.ID, a.ID); p.State != store.PushFailed || !strings.Contains(p.Result, "refused") {
		t.Fatalf("push into a changed working copy: %s %q", p.State, p.Result)
	}
	if b, _ := os.ReadFile(filepath.Join(proj, "README")); string(b) != "edited here\n" {
		t.Fatalf("the copy's own change is gone: %q", b)
	}
	if out, err := run(home, "clone", "-q", g.srv.URL+"/local/missing.git", filepath.Join(home, "missing")); err == nil || !strings.Contains(out, "no repository missing") {
		t.Fatalf("clone of a missing repository: %v\n%s", err, out)
	}
}

func TestCheckLocalPath(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if u, err := CheckLocalPath(" " + dir + "/sub/.. "); err != nil || u.Base != dir {
		t.Fatalf("%v %+v", err, u)
	}
	if u, err := CheckLocalPath("file://" + dir); err != nil || u.Base != dir {
		t.Fatalf("file URL: %v %+v", err, u)
	}
	home, _ := os.UserHomeDir()
	if u, err := CheckLocalPath("~"); err != nil || u.Base != filepath.Clean(home) {
		t.Fatalf("~: %v %+v", err, u)
	}
	for _, bad := range []string{"", "git", "./git", "~other/git", "/", filepath.Join(dir, "missing"), file} {
		if _, err := CheckLocalPath(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestParseLocalRepoURL(t *testing.T) {
	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "proj.git"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := ParseRepoURL(filepath.Join(folder, "proj.git"))
	if err != nil {
		t.Fatal(err)
	}
	if want := (RepoURL{Kind: KindLocal, BaseURL: folder, Name: "local", Path: "proj", Auth: store.ForgeAuthNone}); r != want {
		t.Fatalf("%+v, want %+v", r, want)
	}
	if _, err := ParseRepoURL(filepath.Join(folder, "missing")); err == nil {
		t.Fatal("a missing folder was parsed")
	}
	// A folder with a repository in it is the forge itself.
	if err := os.Mkdir(filepath.Join(folder, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "app", ".git"), []byte("gitdir: elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err = ParseRepoURL(folder)
	if err != nil {
		t.Fatal(err)
	}
	if want := (RepoURL{Kind: KindLocal, BaseURL: folder, Name: "local", Auth: store.ForgeAuthNone}); r != want {
		t.Fatalf("folder of repositories: %+v, want %+v", r, want)
	}
	// The repository itself is still one of the folder's.
	if r, err := ParseRepoURL(filepath.Join(folder, "app")); err != nil || r.BaseURL != folder || r.Path != "app" {
		t.Fatalf("repository: %+v %v", r, err)
	}
}
