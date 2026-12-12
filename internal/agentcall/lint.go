package agentcall

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio lint` (docs/design/studio-repository.md#studio-lint): the checks a push to the
// teammate's Studio repository gets, before the push. The command only collects what changed
// and prints Studio's answer; the checks run on the host, so a guest of any version checks
// with the rules of the Studio it talks to.

// StudioLintCall is `studio lint`'s call. It stays out of Tools: the command and the
// repository's pre-push hook make it.
var StudioLintCall = Tool{agentproto.MethodStudioLint,
	"Check changes to the Studio repository (~/studio) with the checks a push gets.",
	obj([]string{"files"}, map[string]any{
		"base":   str("The commit the changes are against, such as origin/main's", "maxLength", 40),
		"branch": str("The branch they go to; main when empty", "maxLength", 200),
		"files":  map[string]any{"type": "array", "description": "The changed files"},
	})}

// lintHelpLine is `studio lint`'s line in `studio --help`.
var lintHelpLine = [2]string{"lint [--pre-push]", "Check changes to the Studio repository (~/studio) with the checks a push gets."}

const lintHelp = `usage: studio lint [--pre-push]

Checks your changes to the Studio repository (~/studio) with the checks Studio runs on a push:
where files go, files only Studio or the user change, read-only sections, comments in tool
files, sizes, credentials, and that every relative markdown link resolves.

Without arguments it checks the working tree, untracked files too, against origin/main.
--pre-push reads git's pre-push lines on stdin and checks what each branch would send; the
repository's pre-push hook runs it.

Exit codes: 0 no errors (warnings may be printed), 1 errors, 2 not in the Studio repository.`

// emptyTree is git's empty tree, the base of a repository without origin/main.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

const zeroSHA = "0000000000000000000000000000000000000000"

func runLint(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	prePush := false
	for _, a := range args {
		switch {
		case a == "--help" || a == "-h" || a == "help":
			fmt.Fprintln(env.Stdout, lintHelp)
			return ExitOK
		case a == "--pre-push":
			prePush = true
		case !prePush:
			// git passes the remote's name and URL to the hook; anything else is a mistake.
			fmt.Fprintf(env.Stderr, "studio lint: unknown argument %q\n%s\n", a, lintHelp)
			return ExitUsage
		}
	}
	top, err := env.Git(ctx, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		fmt.Fprintln(env.Stderr, "studio lint: not in a git repository; run it in ~/studio")
		return ExitUsage
	}
	if url, _ := env.Git(ctx, "-C", top, "remote", "get-url", "origin"); url != agentproto.StudioRemote {
		fmt.Fprintf(env.Stderr, "studio lint checks the Studio repository (~/studio), whose origin is %s\n", agentproto.StudioRemote)
		return ExitUsage
	}
	l := linter{ctx: ctx, env: env, top: top}
	if !prePush {
		req, err := l.workingTree()
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio lint: %v\n", err)
			return ExitFailed
		}
		return l.check(c, req, "")
	}
	code := ExitOK
	sc := bufio.NewScanner(env.Stdin)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 4 {
			continue
		}
		localSHA, remoteRef, remoteSHA := f[1], f[2], f[3]
		branch, ok := strings.CutPrefix(remoteRef, "refs/heads/")
		switch {
		case !ok:
			fmt.Fprintf(env.Stdout, "%s: only branches can be pushed to the Studio repository\n", remoteRef)
			code = ExitFailed
			continue
		case localSHA == zeroSHA:
			fmt.Fprintf(env.Stdout, "%s: a branch of the Studio repository is never deleted\n", branch)
			code = ExitFailed
			continue
		}
		req, err := l.commits(remoteSHA, localSHA, branch)
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio lint: %v\n", err)
			return ExitFailed
		}
		if c := l.check(c, req, branch); c != ExitOK {
			code = c
		}
	}
	if code != ExitOK {
		fmt.Fprintln(env.Stdout, "The push is stopped: Studio would refuse it. Fix these, commit, and push again.")
	}
	return code
}

type linter struct {
	ctx context.Context
	env CLIEnv
	top string
	// budget is what's left of the contents one call carries.
	budget int
}

// check sends req and prints Studio's answer.
func (l *linter) check(c Caller, req agentproto.LintRequest, branch string) int {
	ctx, cancel := context.WithTimeout(l.ctx, 2*time.Minute)
	defer cancel()
	var out agentproto.LintReply
	if err := c.Call(ctx, agentproto.MethodStudioLint, req, &out); err != nil {
		fmt.Fprintf(l.env.Stderr, "studio lint: %v\n", err)
		return ExitFailed
	}
	for _, line := range out.Lines {
		fmt.Fprintln(l.env.Stdout, line)
	}
	what := "the working tree"
	if branch != "" {
		what = "the push to " + branch
	}
	switch {
	case out.Errors > 0:
		fmt.Fprintf(l.env.Stdout, "studio lint: %d %s in %s (%d %s)\n", out.Errors, plural(out.Errors, "error", "errors"), what, out.Files, plural(out.Files, "file", "files"))
		return ExitFailed
	case out.Warnings > 0:
		fmt.Fprintf(l.env.Stdout, "studio lint: no errors in %s, %d %s\n", what, out.Warnings, plural(out.Warnings, "warning", "warnings"))
	default:
		fmt.Fprintf(l.env.Stdout, "studio lint: %s is fine (%d %s checked)\n", what, out.Files, plural(out.Files, "file", "files"))
	}
	return ExitOK
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// workingTree is what the working tree changes against origin/main, untracked files included.
func (l *linter) workingTree() (agentproto.LintRequest, error) {
	req := agentproto.LintRequest{Branch: "main"}
	if b, err := l.env.Git(l.ctx, "-C", l.top, "symbolic-ref", "--short", "-q", "HEAD"); err == nil && b != "" {
		req.Branch = b
	}
	base := emptyTree
	if h, err := l.env.Git(l.ctx, "-C", l.top, "rev-parse", "--verify", "-q", "origin/main^{commit}"); err == nil && h != "" {
		base, req.Base = h, h
	}
	diff, err := l.env.GitBytes(l.ctx, "-C", l.top, "diff", "--name-status", "-z", "--no-renames", base)
	if err != nil {
		return req, fmt.Errorf("git diff: %w", err)
	}
	untracked, err := l.env.GitBytes(l.ctx, "-C", l.top, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return req, fmt.Errorf("git ls-files: %w", err)
	}
	l.budget = agentproto.MaxLintBytes
	read := func(p string) ([]byte, error) { return l.env.ReadFile(filepath.Join(l.top, filepath.FromSlash(p))) }
	for _, e := range nameStatus(diff) {
		req.Files = append(req.Files, l.file(e.path, e.deleted, read))
	}
	for _, p := range strings.Split(string(untracked), "\x00") {
		if p != "" {
			req.Files = append(req.Files, l.file(p, false, read))
		}
	}
	return req, nil
}

// commits is what pushing local to branch, now at remote, sends.
func (l *linter) commits(remote, local, branch string) (agentproto.LintRequest, error) {
	req := agentproto.LintRequest{Branch: branch}
	base := remote
	if remote == zeroSHA || remote == "" {
		// A new branch: what it has that main hasn't.
		base = emptyTree
		if h, err := l.env.Git(l.ctx, "-C", l.top, "merge-base", local, "origin/main"); err == nil && h != "" {
			base = h
		}
	}
	if base != emptyTree {
		req.Base = base
	}
	diff, err := l.env.GitBytes(l.ctx, "-C", l.top, "diff", "--name-status", "-z", "--no-renames", base, local)
	if err != nil {
		return req, fmt.Errorf("git diff: %w", err)
	}
	l.budget = agentproto.MaxLintBytes
	read := func(p string) ([]byte, error) {
		return l.env.GitBytes(l.ctx, "-C", l.top, "cat-file", "blob", local+":"+p)
	}
	for _, e := range nameStatus(diff) {
		req.Files = append(req.Files, l.file(e.path, e.deleted, read))
	}
	return req, nil
}

// file is one changed file, with its contents while they fit in the call.
func (l *linter) file(p string, deleted bool, read func(string) ([]byte, error)) agentproto.LintFile {
	f := agentproto.LintFile{Path: p, Deleted: deleted}
	if deleted {
		return f
	}
	b, err := read(p)
	if err != nil {
		// A link, a folder of a submodule: its path is checked.
		f.Unread = true
		return f
	}
	f.Size = int64(len(b))
	// JSON escapes control characters and quotes: count the content twice to stay in the line.
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 || 2*len(b) > l.budget {
		f.Unread = true
		return f
	}
	l.budget -= 2 * len(b)
	f.Content = string(b)
	return f
}

type nameStatusEntry struct {
	path    string
	deleted bool
}

// nameStatus reads `git diff --name-status -z --no-renames`: a status and a path, each ended
// by a NUL.
func nameStatus(out []byte) []nameStatusEntry {
	parts := strings.Split(string(out), "\x00")
	var entries []nameStatusEntry
	for i := 0; i+1 < len(parts); i += 2 {
		if parts[i] == "" || parts[i+1] == "" {
			continue
		}
		entries = append(entries, nameStatusEntry{path: parts[i+1], deleted: parts[i][0] == 'D'})
	}
	return entries
}
