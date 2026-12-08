//go:build linux

package guest

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// TestGitBlob: the two versions a change's diff names in its index line read back whole, the
// staged ones from git and the working tree's from the file while it still hashes the same;
// anything but a whole object ID is refused, and large or binary versions say so.
func TestGitBlob(t *testing.T) {
	git := hostGit(t)
	ws := t.TempDir()
	me := [2]int{os.Getuid(), os.Getgid()}
	app := filepath.Join(ws, "app")
	run := func(args ...string) string {
		t.Helper()
		out, err := git(context.Background(), app, args...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(app, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lines := func(from, to int, changed map[int]string) string {
		var b strings.Builder
		for i := from; i <= to; i++ {
			if s, ok := changed[i]; ok {
				b.WriteString(s + "\n")
				continue
			}
			b.WriteString("line " + strings.Repeat("x", i%7) + "\n")
		}
		return b.String()
	}
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	run("init", "-q", "-b", "main")
	committed := lines(1, 60, nil)
	write("long.txt", committed)
	write("big.txt", strings.Repeat("y", agentproto.MaxReadBytes+1))
	write("bin.dat", "a\x00b")
	run("add", ".")
	run("commit", "-q", "-m", "First")
	staged := lines(1, 60, map[int]string{5: "staged five"})
	write("long.txt", staged)
	run("add", "long.txt")
	worktree := lines(1, 60, map[int]string{5: "staged five", 50: "edited fifty"})
	write("long.txt", worktree)

	index := regexp.MustCompile(`(?m)^index ([0-9a-f]+)\.\.([0-9a-f]+)`)
	ids := func(area string) (string, string) {
		t.Helper()
		d, err := gitDiff(context.Background(), ws, agentproto.FilesRequest{Path: "app", File: "long.txt", Area: area}, git)
		if err != nil {
			t.Fatal(err)
		}
		m := index.FindStringSubmatch(d.Diff)
		if m == nil || !agentproto.IsObjectID(m[1]) || !agentproto.IsObjectID(m[2]) {
			t.Fatalf("%s diff without whole IDs:\n%s", area, d.Diff)
		}
		return m[1], m[2]
	}
	read := func(blob, file string) (agentproto.FilesReply, error) {
		return gitBlob(context.Background(), ws, me, agentproto.FilesRequest{Path: "app", Blob: blob, File: file}, git)
	}
	stagedOld, stagedNew := ids(agentproto.GitStaged)
	unstagedOld, unstagedNew := ids(agentproto.GitUnstaged)
	for _, c := range []struct {
		name, blob, want string
	}{
		{"staged old", stagedOld, committed},
		{"staged new", stagedNew, staged},
		{"unstaged old", unstagedOld, staged},
		{"unstaged new, the working tree's", unstagedNew, worktree},
	} {
		r, err := read(c.blob, "long.txt")
		if err != nil || string(r.Data) != c.want || r.Size != int64(len(c.want)) {
			t.Errorf("%s: %v %+v", c.name, err, r)
		}
	}
	// The working tree's version is no object: without the file it can't be found, and once the
	// file changes again it is gone.
	if _, err := read(unstagedNew, ""); err == nil {
		t.Error("the working tree's version came without its file")
	}
	write("other.txt", "other\n")
	if _, err := read(unstagedNew, "other.txt"); err == nil {
		t.Error("another file stood in for the working tree's version")
	}
	write("long.txt", worktree+"more\n")
	if _, err := read(unstagedNew, "long.txt"); err == nil {
		t.Error("a file edited since the diff was read as its version")
	}
	// Large and binary versions say so, without data.
	big := run("rev-parse", "HEAD:big.txt")
	if r, err := read(big, ""); err != nil || !r.TooLarge || r.Data != nil || r.Size != agentproto.MaxReadBytes+1 {
		t.Errorf("big: %v %+v", err, r)
	}
	bin := run("rev-parse", "HEAD:bin.dat")
	if r, err := read(bin, ""); err != nil || !r.Binary || r.Data != nil {
		t.Errorf("binary: %v %+v", err, r)
	}
	// Only whole object IDs of blobs, in the workspace's repositories.
	tree := run("rev-parse", "HEAD^{tree}")
	for _, bad := range []agentproto.FilesRequest{
		{Path: "app", Blob: "HEAD"},
		{Path: "app", Blob: "HEAD:long.txt"},
		{Path: "app", Blob: stagedOld[:12]},
		{Path: "app", Blob: strings.ToUpper(stagedOld)},
		{Path: "app", Blob: "--output=/tmp/x" + strings.Repeat("0", 25)},
		{Path: "app", Blob: tree},
		{Path: "../x", Blob: stagedOld},
		{Path: "app", Blob: strings.Repeat("0", 40), File: "../../etc/passwd"},
	} {
		if r, err := gitBlob(context.Background(), ws, me, bad, git); err == nil {
			t.Errorf("%+v was taken: %+v", bad, r)
		}
	}
}

func TestIsObjectID(t *testing.T) {
	for s, want := range map[string]bool{
		strings.Repeat("a", 40):       true,
		strings.Repeat("0", 64):       true,
		strings.Repeat("a", 39):       false,
		strings.Repeat("a", 41):       false,
		strings.Repeat("A", 40):       false,
		strings.Repeat("g", 40):       false,
		"":                            false,
		"-" + strings.Repeat("a", 39): false,
	} {
		if got := agentproto.IsObjectID(s); got != want {
			t.Errorf("IsObjectID(%q) = %v", s, got)
		}
	}
}
