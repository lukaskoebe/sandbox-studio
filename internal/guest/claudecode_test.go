//go:build linux

package guest

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Claude Code's sign-in stays in the computer: Files neither lists nor reads it, no command
// Studio runs may name it, and an export file leaves it out while a rebase's copy keeps it.
func TestClaudeSignInStaysInTheComputer(t *testing.T) {
	home := t.TempDir()
	old := signInHome
	signInHome = home
	t.Cleanup(func() { signInHome = old })
	put(t, home, map[string]string{".claude/.credentials.json": `{"claudeAiOauth":{}}`, ".claude/settings.json": "{}"})
	me := [2]int{os.Getuid(), os.Getgid()}

	r, err := browse(home, me, agentproto.FilesRequest{Op: agentproto.FilesList, Path: ".claude"})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range r.Entries {
		names = append(names, e.Name)
	}
	if !slices.Equal(names, []string{"settings.json"}) {
		t.Fatalf("listed %v", names)
	}
	for _, op := range []string{agentproto.FilesRead, agentproto.FilesReadRange} {
		if _, err := browse(home, me, agentproto.FilesRequest{Op: op, Path: ".claude/.credentials.json", Limit: 10}); !errors.Is(err, errPrivate) {
			t.Fatalf("%s: %v", op, err)
		}
	}
	// From the computer's root, as Files' "/" root reaches it.
	if _, err := browse(filepath.Dir(home), me, agentproto.FilesRequest{Op: agentproto.FilesRead, Path: filepath.Base(home) + "/.claude/.credentials.json"}); !errors.Is(err, errPrivate) {
		t.Fatalf("read from the root: %v", err)
	}

	if err := checkRun(agentproto.RunRequest{Args: []string{"cat", "/home/agent/.claude/.credentials.json"}, TimeoutSec: 5}); !errors.Is(err, errPrivate) {
		t.Fatalf("cat: %v", err)
	}

	for _, c := range []Compression{Gzip, Zstd} {
		var archive bytes.Buffer
		must(t, ExportHomeAs(home, &archive, &bytes.Buffer{}, c))
		dst := t.TempDir()
		must(t, ImportHome(dst, &archive, nil))
		_, err := os.Stat(filepath.Join(dst, ".claude", ".credentials.json"))
		if kept := err == nil; kept != (c == Zstd) {
			t.Fatalf("compression %v: kept %v", c, kept)
		}
		if _, err := os.Stat(filepath.Join(dst, ".claude", "settings.json")); err != nil {
			t.Fatalf("compression %v: settings: %v", c, err)
		}
	}
}

func TestClaudeHomeVersion(t *testing.T) {
	dir := t.TempDir()
	old := claudeHomeBin
	claudeHomeBin = filepath.Join(dir, "claude")
	t.Cleanup(func() { claudeHomeBin = old })
	if got := withHomeClaude(nil); len(got) != 0 {
		t.Fatalf("without an install: %v", got)
	}
	must(t, os.Symlink(filepath.Join(dir, "versions", "2.1.325"), claudeHomeBin))
	if got := withHomeClaude(nil); len(got) != 1 || got[0] != (agentproto.HarnessVersion{Harness: "claude", Version: "2.1.325"}) {
		t.Fatalf("got %v", got)
	}
	npm := []agentproto.HarnessVersion{{Harness: "claude", Version: "2.1.300"}}
	if got := withHomeClaude(npm); len(got) != 1 || got[0].Version != "2.1.300" {
		t.Fatalf("the image's copy wins: %v", got)
	}
}

// The sign-in is refused by any name: a hard link to it, and the copy Claude Code keeps in
// $CLAUDE_CONFIG_DIR where that is set.
func TestClaudeSignInByAnotherName(t *testing.T) {
	home := t.TempDir()
	old := signInHome
	signInHome = home
	t.Cleanup(func() { signInHome = old })
	config := filepath.Join(home, "elsewhere")
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	put(t, home, map[string]string{".claude/.credentials.json": `{"claudeAiOauth":{}}`, "elsewhere/.credentials.json": `{"claudeAiOauth":{}}`, "notes.txt": "hello"})
	must(t, os.Link(filepath.Join(home, ".claude/.credentials.json"), filepath.Join(home, "linked.txt")))
	must(t, os.Link(filepath.Join(home, "elsewhere/.credentials.json"), filepath.Join(home, "linked-too.txt")))
	me := [2]int{os.Getuid(), os.Getgid()}
	for _, p := range []string{"linked.txt", "linked-too.txt", "elsewhere/.credentials.json"} {
		for _, op := range []string{agentproto.FilesRead, agentproto.FilesReadRange} {
			if _, err := browse(home, me, agentproto.FilesRequest{Op: op, Path: p, Limit: 10}); !errors.Is(err, errPrivate) {
				t.Errorf("%s %s: %v", op, p, err)
			}
		}
	}
	r, err := browse(home, me, agentproto.FilesRequest{Op: agentproto.FilesList, Path: "elsewhere"})
	if err != nil || len(r.Entries) != 0 {
		t.Fatalf("listed %+v %v", r.Entries, err)
	}
	if r, err := browse(home, me, agentproto.FilesRequest{Op: agentproto.FilesRead, Path: "notes.txt"}); err != nil || string(r.Data) != "hello" {
		t.Fatalf("an ordinary file: %q %v", r.Data, err)
	}
}

// The install checks Claude Code against Studio's pins, or a release manifest's checksums for a
// version it doesn't pin, and the copy the installer leaves.
func TestClaudeChecksums(t *testing.T) {
	for platform, sums := range agentproto.ClaudeCodeChecksums {
		if !sha256Hex.MatchString(sums.Zst) || !sha256Hex.MatchString(sums.Binary) {
			t.Errorf("%s: %+v", platform, sums)
		}
	}
	if p, err := claudePlatform(); err != nil || agentproto.ClaudeCodeChecksums[p] == (agentproto.ClaudeCodeChecksum{}) {
		t.Errorf("no pin for this platform: %q %v", p, err)
	}
	manifest := []byte(`{"version":"9.9.9","platforms":{"linux-x64":{"checksum":"` + strings.Repeat("a", 64) + `"},"linux-arm64":{"checksum":"nope"}}}`)
	if sum, err := manifestChecksum(manifest, "linux-x64"); err != nil || sum != strings.Repeat("a", 64) {
		t.Errorf("x64: %q %v", sum, err)
	}
	for _, p := range []string{"linux-arm64", "darwin-x64"} {
		if _, err := manifestChecksum(manifest, p); err == nil {
			t.Errorf("%s: no error", p)
		}
	}
	f := filepath.Join(t.TempDir(), "claude")
	must(t, os.WriteFile(f, []byte("hello"), 0o755))
	if err := checkSHA256(f, "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"); err != nil {
		t.Error(err)
	}
	if err := checkSHA256(f, strings.Repeat("0", 64)); err == nil {
		t.Error("a wrong checksum passed")
	}
}
