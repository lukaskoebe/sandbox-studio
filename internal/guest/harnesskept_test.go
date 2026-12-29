//go:build linux

package guest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// keptFixture points the harnesses' places at a folder of the test's, with a fake npm that installs
// a codex which prints its version, and for 0.6.6 one that doesn't run.
func keptFixture(t *testing.T) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	set := func(p *string, v string) {
		old := *p
		*p = v
		t.Cleanup(func() { *p = old })
	}
	set(&harnessModules, filepath.Join(dir, "lib", "node_modules"))
	set(&harnessBin, filepath.Join(dir, "bin"))
	set(&keptHarnesses, filepath.Join(dir, "lib", "studio-kept"))
	set(&npmBinary, filepath.Join(dir, "npm"))
	set(&claudeHomeBin, filepath.Join(dir, "home", ".local", "bin", "claude"))
	files := harnessVersionFiles
	harnessVersionFiles = map[string]string{"opencode": filepath.Join(dir, "lib", "opencode", "version")}
	t.Cleanup(func() { harnessVersionFiles = files })
	must(t, os.MkdirAll(harnessModules, 0o755))
	must(t, os.MkdirAll(harnessBin, 0o755))
	must(t, os.WriteFile(npmBinary, []byte(`#!/bin/sh
prefix=""; spec=""
while [ $# -gt 0 ]; do
  [ "$1" = --prefix ] && { prefix="$2"; shift; }
  spec="$1"; shift
done
v="${spec##*@}"
[ "$v" = 9.9.9 ] && { echo "npm error code ECONNRESET" >&2; exit 1; }
p="$prefix/lib/node_modules/@openai/codex"
mkdir -p "$p/bin" "$prefix/bin"
printf '{"version":"%s"}' "$v" > "$p/package.json"
if [ "$v" = 0.6.6 ]; then printf '#!/bin/sh\necho "no such module" >&2\nexit 1\n' > "$p/bin/codex.js"
else printf '#!/bin/sh\necho "codex-cli %s"\n' "$v" > "$p/bin/codex.js"; fi
chmod +x "$p/bin/codex.js"
ln -s ../lib/node_modules/@openai/codex/bin/codex.js "$prefix/bin/codex"
`), 0o755))
	command := asAgent
	asAgent = func(_ *Agent, name string, args ...string) *exec.Cmd {
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), "HOME="+dir)
		return cmd
	}
	t.Cleanup(func() { asAgent = command })
	return &Agent{}, dir
}

func (a *Agent) testUpdate(t *testing.T, version string, keep bool) error {
	t.Helper()
	return a.installHarness(context.Background(), agentproto.HarnessUpdate{Harness: "codex", Version: version, Keep: keep})
}

// An update from npm keeps the old version when asked to, puts it back or forgets it, and a download
// that fails changes nothing.
func TestCodexUpdateKeepsTheOldVersion(t *testing.T) {
	a, _ := keptFixture(t)
	ctx := context.Background()
	must(t, a.testUpdate(t, "0.162.1", false))
	if v := installedHarness("codex"); v != "0.162.1" || brokenNow(t, a, "codex", v) != "" {
		t.Fatalf("installed %q: %s", v, brokenNow(t, a, "codex", v))
	}
	if _, err := os.Stat(keptDir("codex")); err == nil {
		t.Fatal("kept a version nobody asked to keep")
	}

	if err := a.testUpdate(t, "9.9.9", true); err == nil || !strings.Contains(err.Error(), "ECONNRESET") {
		t.Fatalf("a failed download: %v", err)
	}
	must(t, a.undoFailed("codex", "0.162.1"))
	if v := installedHarness("codex"); v != "0.162.1" {
		t.Fatalf("a failed download left %q", v)
	}

	must(t, a.testUpdate(t, "0.6.6", true))
	if why := brokenNow(t, a, "codex", "0.6.6"); !strings.Contains(why, "no such module") {
		t.Fatalf("a version that doesn't run: %q", why)
	}
	must(t, a.restoreHarness(ctx, "codex"))
	if v := installedHarness("codex"); v != "0.162.1" || brokenNow(t, a, "codex", v) != "" {
		t.Fatalf("put back %q: %s", v, brokenNow(t, a, "codex", v))
	}
	if err := a.restoreHarness(ctx, "codex"); err == nil {
		t.Fatal("put back a version that isn't kept any more")
	}

	must(t, a.testUpdate(t, "0.170.0", true))
	a.dropKept(ctx, "codex")
	if _, err := os.Stat(keptDir("codex")); err == nil || installedHarness("codex") != "0.170.0" {
		t.Fatalf("after settling: %q", installedHarness("codex"))
	}
	if why := brokenNow(t, a, "codex", "0.171.0"); !strings.Contains(why, "not 0.171.0") {
		t.Fatalf("another version than asked for: %q", why)
	}
}

func TestOpenCodeComesBack(t *testing.T) {
	a, _ := keptFixture(t)
	bin, file := filepath.Join(harnessBin, "opencode"), harnessVersionFiles["opencode"]
	if err := keepOpenCode(); err == nil {
		t.Fatal("kept an OpenCode that isn't there")
	}
	must(t, os.MkdirAll(filepath.Dir(file), 0o755))
	must(t, os.WriteFile(file, []byte("2.4.5\n"), 0o644))
	must(t, os.WriteFile(bin, []byte("old"), 0o755))
	must(t, keepOpenCode())
	// As the install script leaves it: another file in the program's place.
	must(t, os.WriteFile(bin+"-new", []byte("new"), 0o755))
	must(t, os.Rename(bin+"-new", bin))
	must(t, os.WriteFile(file, []byte("2.5.0\n"), 0o644))
	must(t, a.restoreHarness(context.Background(), "opencode"))
	if b, _ := os.ReadFile(bin); string(b) != "old" || installedHarness("opencode") != "2.4.5" {
		t.Fatalf("put back %q at %q", b, installedHarness("opencode"))
	}
}

// Claude Code's old build comes back although its installer cleaned up after itself.
func TestClaudeComesBack(t *testing.T) {
	a, dir := keptFixture(t)
	ctx := context.Background()
	versions := filepath.Join(dir, "home", ".local", "share", "claude", "versions")
	must(t, os.MkdirAll(versions, 0o755))
	must(t, os.MkdirAll(filepath.Dir(claudeHomeBin), 0o755))
	old, next := filepath.Join(versions, "2.1.325"), filepath.Join(versions, "2.1.340")
	must(t, os.WriteFile(old, []byte("old"), 0o755))
	must(t, os.Symlink(old, claudeHomeBin))
	update := func() {
		t.Helper()
		must(t, a.keepClaude(ctx))
		must(t, os.WriteFile(next, []byte("new"), 0o755))
		must(t, os.Remove(claudeHomeBin))
		must(t, os.Symlink(next, claudeHomeBin))
		must(t, os.Remove(old))
	}
	update()
	must(t, a.restoreHarness(ctx, "claude"))
	if b, _ := os.ReadFile(claudeHomeBin); string(b) != "old" || claudeHomeVersion() != "2.1.325" {
		t.Fatalf("put back %q at %q", b, claudeHomeVersion())
	}
	update()
	a.dropKept(ctx, "claude")
	if _, err := os.Stat(keptClaude("2.1.325")); err == nil || claudeHomeVersion() != "2.1.340" {
		t.Fatalf("after settling: %q", claudeHomeVersion())
	}
}

func brokenNow(t *testing.T, a *Agent, harness, version string) string {
	t.Helper()
	why, err := a.brokenHarness(context.Background(), harness, version)
	if err != nil {
		t.Fatal(err)
	}
	return why
}
