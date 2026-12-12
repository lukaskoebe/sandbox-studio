package agentcall

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// lintRepo is a clone of the Studio repository: origin/main has README.md and memory/a.md.
func lintRepo(t *testing.T) (dir string, git func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git binary")
	}
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": home, "GIT_CONFIG_NOSYSTEM": "1", "LC_ALL": "C",
		"GIT_AUTHOR_NAME": "Iris", "GIT_AUTHOR_EMAIL": "iris@example.com", "GIT_COMMITTER_NAME": "Iris", "GIT_COMMITTER_EMAIL": "iris@example.com"} {
		t.Setenv(k, v)
	}
	dir = filepath.Join(t.TempDir(), "studio")
	git = func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(filepath.Join(dir, "memory"), 0o755); err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", "main")
	git("remote", "add", "origin", agentproto.StudioRemote)
	writeFile(t, dir, "README.md", "# Studio\n")
	writeFile(t, dir, "memory/a.md", "# A\n")
	git("add", "-A")
	git("commit", "-q", "-m", "Start")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	return dir, git
}

func writeFile(t *testing.T, dir, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, p), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runLintIn runs `studio lint args` in dir, answering the call with reply.
func runLintIn(t *testing.T, dir, stdin string, reply agentproto.LintReply, args ...string) (int, string, []agentproto.LintRequest) {
	t.Helper()
	var reqs []agentproto.LintRequest
	fc := &fakeCaller{reply: func(method string, params json.RawMessage) (any, error) {
		if method != agentproto.MethodStudioLint {
			t.Fatalf("called %s", method)
		}
		var req agentproto.LintRequest
		if err := json.Unmarshal(params, &req); err != nil {
			t.Fatal(err)
		}
		reqs = append(reqs, req)
		return reply, nil
	}}
	var out bytes.Buffer
	env := OSEnv()
	env.Stdin, env.Stdout, env.Stderr = strings.NewReader(stdin), &out, &out
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	code := RunCLI(context.Background(), fc, append([]string{"lint"}, args...), env)
	return code, out.String(), reqs
}

func TestLintSendsTheWorkingTree(t *testing.T) {
	dir, git := lintRepo(t)
	base := git("rev-parse", "HEAD")
	writeFile(t, dir, "memory/a.md", "# A\n\n[b](b.md)\n")
	writeFile(t, dir, "memory/b.md", "# B\n")
	writeFile(t, dir, "projects/blob.bin", "\x00\x01")
	if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
	reply := agentproto.LintReply{Lines: []string{"README.md: error[generated]: Studio writes this file"}, Errors: 1, Files: 4}
	code, out, reqs := runLintIn(t, dir, "", reply)
	if code != ExitFailed || !strings.Contains(out, "README.md: error[generated]") || !strings.Contains(out, "1 error in the working tree (4 files)") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if len(reqs) != 1 {
		t.Fatalf("%d calls", len(reqs))
	}
	req := reqs[0]
	if req.Base != base || req.Branch != "main" {
		t.Errorf("base %q branch %q", req.Base, req.Branch)
	}
	got := map[string]agentproto.LintFile{}
	for _, f := range req.Files {
		got[f.Path] = f
	}
	if f := got["memory/a.md"]; f.Content != "# A\n\n[b](b.md)\n" {
		t.Errorf("memory/a.md: %+v", f)
	}
	if f := got["memory/b.md"]; f.Content != "# B\n" {
		t.Errorf("the untracked memory/b.md: %+v", f)
	}
	if f := got["projects/blob.bin"]; !f.Unread || f.Size != 2 || f.Content != "" {
		t.Errorf("a binary file: %+v", f)
	}
	if f := got["README.md"]; !f.Deleted {
		t.Errorf("README.md: %+v", f)
	}

	code, out, _ = runLintIn(t, dir, "", agentproto.LintReply{Lines: []string{}, Files: 4})
	if code != ExitOK || !strings.Contains(out, "the working tree is fine (4 files checked)") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestLintPrePush(t *testing.T) {
	dir, git := lintRepo(t)
	base := git("rev-parse", "HEAD")
	writeFile(t, dir, "memory/a.md", "# A, changed\n")
	git("commit", "-q", "-am", "A")
	writeFile(t, dir, "memory/c.md", "# C\n")
	git("add", "-A")
	git("commit", "-q", "-m", "C")
	// Uncommitted changes don't go with the push.
	writeFile(t, dir, "memory/d.md", "# D\n")
	local := git("rev-parse", "HEAD")
	stdin := "refs/heads/main " + local + " refs/heads/main " + base + "\n" +
		"refs/heads/main " + local + " refs/heads/new " + zeroSHA + "\n" +
		"(delete) " + zeroSHA + " refs/heads/old " + base + "\n"
	reply := agentproto.LintReply{Lines: []string{"memory/c.md:1: error[link]: x does not exist"}, Errors: 1, Files: 2}
	code, out, reqs := runLintIn(t, dir, stdin, reply, "--pre-push", "origin", agentproto.StudioRemote)
	if code != ExitFailed || !strings.Contains(out, "1 error in the push to main") || !strings.Contains(out, "old: a branch of the Studio repository is never deleted") ||
		!strings.Contains(out, "The push is stopped") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if len(reqs) != 2 {
		t.Fatalf("%d calls", len(reqs))
	}
	for _, req := range reqs {
		var paths []string
		for _, f := range req.Files {
			paths = append(paths, f.Path)
			if f.Path == "memory/a.md" && f.Content != "# A, changed\n" {
				t.Errorf("memory/a.md: %+v", f)
			}
		}
		slices.Sort(paths)
		if req.Base != base || strings.Join(paths, " ") != "memory/a.md memory/c.md" {
			t.Errorf("%s: base %q files %v", req.Branch, req.Base, paths)
		}
	}
	if reqs[1].Branch != "new" {
		t.Errorf("the second ref's branch: %q", reqs[1].Branch)
	}
}

func TestLintOutsideTheStudioRepository(t *testing.T) {
	dir, git := lintRepo(t)
	git("remote", "set-url", "origin", "https://example.com/other.git")
	code, out, reqs := runLintIn(t, dir, "", agentproto.LintReply{})
	if code != ExitUsage || len(reqs) != 0 || !strings.Contains(out, "checks the Studio repository") {
		t.Fatalf("exit %d, %d calls:\n%s", code, len(reqs), out)
	}
}

func TestLintInHelp(t *testing.T) {
	r := runCLI(t, &fakeCaller{}, "", nil, "--help")
	if !strings.Contains(r.stdout, "  lint [--pre-push]") || !strings.Contains(r.stdout, "Check changes to the Studio repository (~/studio)") {
		t.Errorf("studio --help:\n%s", r.stdout)
	}
	if r := runCLI(t, &fakeCaller{}, "", nil, "help", "lint"); !strings.HasPrefix(r.stdout, "usage: studio lint [--pre-push]") {
		t.Errorf("studio help lint:\n%s", r.stdout)
	}
}
