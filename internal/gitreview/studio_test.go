package gitreview

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// studioGuest is a teammate's computer whose teammate keeps a Studio repository.
func studioGuest(t *testing.T, h *harness, on bool) (*guest, store.Teammate) {
	t.Helper()
	h.svc.RepoDir = t.TempDir()
	tm, err := h.st.CreateTeammate(h.ctx, store.Teammate{EnvironmentID: h.env.ID, Name: "Iris", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if on {
		if tm, err = h.st.SetTeammateStudioRepo(h.ctx, h.env.ID, tm.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	sb, err := h.st.CreateSandbox(h.ctx, store.Sandbox{EnvironmentID: h.env.ID, Name: "iris-1", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	g := h.guest(t, h.env.ID, "unused")
	handler := h.svc.Serve(sb)
	g.sb = sb
	g.srv.Config.Handler = handler
	return g, tm
}

func TestStudioRepositoryPush(t *testing.T) {
	run := gitRunner(t)
	h := newHarness(t)
	var logged lockedBuffer
	h.svc.Log = slog.New(slog.NewTextHandler(&logged, nil))
	g, tm := studioGuest(t, h, true)
	defer func() {
		// The checker's own time, as Studio logs it: what a push waits for beyond git's work.
		for l := range strings.Lines(logged.String()) {
			if strings.Contains(l, "studio repository: push") {
				t.Log(strings.TrimSpace(l))
			}
		}
	}()
	must := func(out string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return out
	}
	home := t.TempDir()
	work := filepath.Join(home, "studio")
	must(run(home, "clone", "-q", "-c", "pull.rebase=true", "--", g.srv.URL+"/studio/teammate.git", "studio"))
	if _, err := os.Stat(filepath.Join(work, "memory", "README.md")); err != nil {
		t.Fatalf("the clone has no memory/README.md: %v", err)
	}
	bare := h.svc.studioRepoPath(h.env.ID, tm.ID)
	mainOf := func() string { return strings.TrimSpace(must(run(bare, "rev-parse", "refs/heads/main"))) }
	first := mainOf()
	write := func(p, content string) {
		t.Helper()
		full := filepath.Join(work, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// A refused push prints the checker's lines and leaves main where it was.
	write("memory/README.md", "my notes\n")
	write("memory/deploys.md", "# Deploys\n\nSee [the runbook](runbok.md).\n")
	write("memory/runbook.md", "# Runbook\n")
	must(run(work, "add", "-A"))
	must(run(work, "commit", "-q", "-m", "Notes"))
	out, err := run(work, "push", "origin", "HEAD:main")
	if err == nil {
		t.Fatalf("the push went through:\n%s", out)
	}
	for _, want := range []string{
		"remote: Sandbox Studio: push to main refused, 2 problems",
		"remote: memory/README.md: error[generated]: Studio writes this file",
		"remote: memory/deploys.md:3: error[link]: runbok.md does not exist; did you mean runbook.md?",
		"remote: Fix these and push again. `studio lint` runs the same checks before you commit.",
		"! [remote rejected] HEAD -> main (refused by Studio's checks)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if mainOf() != first {
		t.Fatal("a refused push moved main")
	}

	// Fixed, it lands.
	must(run(work, "reset", "-q", "--soft", "HEAD~1"))
	must(run(work, "checkout", "-q", "HEAD", "--", "memory/README.md"))
	write("memory/deploys.md", "# Deploys\n\nSee [the runbook](runbook.md).\n")
	must(run(work, "add", "-A"))
	must(run(work, "commit", "-q", "-m", "Notes"))
	start := time.Now()
	out = must(run(work, "push", "origin", "HEAD:main"))
	t.Logf("an accepted push of 1 commit, 2 files took %s with git's own work", time.Since(start))
	if !strings.Contains(out, "remote: Sandbox Studio: main updated; 2 files checked") {
		t.Errorf("accepted push:\n%s", out)
	}
	if got, want := mainOf(), strings.TrimSpace(must(run(work, "rev-parse", "HEAD"))); got != want {
		t.Fatalf("main is %s, want %s", got, want)
	}

	// Gated files go to other branches. Branches are offered as .have lines only, so git sends
	// every push and Studio merges one behind main; a delete names a branch git doesn't see.
	write("soul.md", "Be brief.\n")
	must(run(work, "add", "-A"))
	must(run(work, "commit", "-q", "-m", "Soul"))
	out, _ = run(work, "push", "origin", "HEAD:main")
	if !strings.Contains(out, "remote: soul.md: error[gated]") {
		t.Errorf("gated push to main:\n%s", out)
	}
	out = must(run(work, "push", "origin", "HEAD:refs/heads/propose/soul"))
	if !strings.Contains(out, "propose/soul updated") {
		t.Errorf("gated push to a branch:\n%s", out)
	}
	must(run(work, "reset", "-q", "--hard", "HEAD~2"))
	write("memory/other.md", "x\n")
	must(run(work, "add", "-A"))
	must(run(work, "commit", "-q", "-m", "Other"))
	landed := mainOf()
	out = must(run(work, "push", "-f", "origin", "HEAD:main"))
	if !strings.Contains(out, "remote: Sandbox Studio: main had 1 newer commit by Agent; Studio merged your push with them. git pull to get them.") {
		t.Errorf("a push behind main:\n%s", out)
	}
	if parents := strings.Fields(must(run(bare, "log", "-1", "--format=%P %an", "main"))); len(parents) != 3 ||
		parents[0] != landed || parents[2] != "Studio" {
		t.Errorf("the merge: %v", parents)
	}
	if out, err := run(work, "push", "origin", ":propose/soul"); err == nil || !strings.Contains(out, "remote ref does not exist") {
		t.Errorf("delete: %v\n%s", err, out)
	}
	must(run(bare, "rev-parse", "refs/heads/propose/soul"))

	// The lint call answers with the same lines.
	params, _ := json.Marshal(agentproto.LintRequest{Base: mainOf(), Files: []agentproto.LintFile{
		{Path: "README.md", Content: "mine\n"},
		{Path: "one-time/2026-12-12/report.md", Content: "[x](../../memory/nope.md)\n"},
	}})
	res, err := h.svc.studioLint(h.ctx, g.sb, params)
	if err != nil {
		t.Fatal(err)
	}
	reply := res.(agentproto.LintReply)
	if reply.Errors != 2 || !strings.Contains(strings.Join(reply.Lines, "\n"), "one-time/2026-12-12/report.md:1: error[link]: ../../memory/nope.md does not exist") {
		t.Errorf("lint: %+v", reply)
	}
}

func TestStudioRepositoryNeedsTheSwitch(t *testing.T) {
	run := gitRunner(t)
	h := newHarness(t)
	g, _ := studioGuest(t, h, false)
	out, err := run(t.TempDir(), "clone", "-q", g.srv.URL+"/studio/teammate.git", "studio")
	if err == nil || !strings.Contains(out, `no forge "studio"`) {
		t.Fatalf("a clone without the switch: %v\n%s", err, out)
	}
	if _, err := h.svc.studioLint(h.ctx, g.sb, json.RawMessage(`{"files":[]}`)); err == nil || !strings.Contains(err.Error(), "no Studio repository") {
		t.Fatalf("lint without the switch: %v", err)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// cloneGuest records what setting up ~/studio asks of a computer.
type cloneGuest struct {
	mu      sync.Mutex
	version string
	runs    [][]string
	files   []agentproto.HomeFile
	stderr  string
	exit    int
}

func (c *cloneGuest) Connected(string) (agentproto.Hello, bool) {
	return agentproto.Hello{Version: c.version}, true
}

func (c *cloneGuest) Run(_ context.Context, _ string, req agentproto.RunRequest) (agentproto.RunResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs = append(c.runs, req.Args)
	return agentproto.RunResult{ExitCode: c.exit, Stderr: c.stderr}, nil
}

func (c *cloneGuest) WriteHomeFiles(_ context.Context, _ string, files []agentproto.HomeFile) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files = append(c.files, files...)
	return nil
}

// hooks are the clone's hooks among the files written; live/approvals goes beside them.
func (c *cloneGuest) hooks() []agentproto.HomeFile {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []agentproto.HomeFile
	for _, f := range c.files {
		if strings.HasPrefix(f.Path, "studio/.git/hooks/") {
			out = append(out, f)
		}
	}
	return out
}

func TestCloneStudioRepo(t *testing.T) {
	h := newHarness(t)
	g, tm := studioGuest(t, h, true)
	cg := &cloneGuest{version: version.Version}
	h.svc.Studio = cg
	if err := h.svc.CloneStudioRepo(h.ctx, g.sb); err != nil {
		t.Fatal(err)
	}
	want := "git clone -c pull.rebase=true -c rebase.autoStash=true -- https://git.studio.internal/studio/teammate.git studio"
	if len(cg.runs) != 1 || strings.Join(cg.runs[0], " ") != want {
		t.Fatalf("runs: %q", cg.runs)
	}
	hooks := cg.hooks()
	if len(hooks) != 2 || hooks[0].Path != "studio/.git/hooks/pre-push" || hooks[0].Mode != 0o755 ||
		!strings.Contains(hooks[0].Content, "exec studio lint --pre-push") || hooks[1].Path != "studio/.git/hooks/prepare-commit-msg" {
		t.Fatalf("files: %+v", cg.files)
	}
	if _, err := os.Stat(filepath.Join(h.svc.studioRepoPath(h.env.ID, tm.ID), "HEAD")); err != nil {
		t.Fatalf("no repository: %v", err)
	}

	// A computer that has ~/studio keeps it and gets the hook; an older guest gets no hook.
	cg.exit, cg.stderr = 128, "fatal: destination path 'studio' already exists and is not an empty directory.\n"
	cg.version = "0.0.1"
	if err := h.svc.CloneStudioRepo(h.ctx, g.sb); err != nil {
		t.Fatal(err)
	}
	if len(cg.hooks()) != 2 {
		t.Fatalf("an older guest got the hooks: %+v", cg.files)
	}
	cg.stderr = "fatal: unable to access\n"
	if err := h.svc.CloneStudioRepo(h.ctx, g.sb); err == nil {
		t.Fatal("a failed clone passed")
	}

	// Off, nothing is cloned.
	if _, err := h.st.SetTeammateStudioRepo(h.ctx, h.env.ID, tm.ID, false); err != nil {
		t.Fatal(err)
	}
	cg.runs = nil
	if err := h.svc.CloneStudioRepo(h.ctx, g.sb); err != nil || len(cg.runs) != 0 {
		t.Fatalf("off: %v, runs %q", err, cg.runs)
	}
}
