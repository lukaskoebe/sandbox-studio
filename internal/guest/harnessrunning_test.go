//go:build linux

package guest

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// harnessProcs points procDir at a folder of processes, and returns what adds one, or gives one that
// is there another program.
func harnessProcs(t *testing.T) func(pid int, start, exe string) {
	t.Helper()
	dir := t.TempDir()
	before := procDir
	procDir = dir
	t.Cleanup(func() { procDir = before; ran.m = nil })
	return func(pid int, start, exe string) {
		t.Helper()
		p := filepath.Join(dir, strconv.Itoa(pid))
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		stat := fmt.Sprintf("%d (codex) S 1 1 1 0 0 0 0 0 0 0 0 0 0 0 20 0 1 0 %s 0", pid, start)
		if err := os.WriteFile(filepath.Join(p, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(p, "exe"))
		if err := os.Symlink(exe, filepath.Join(p, "exe")); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	codexExe    = "/usr/local/lib/node_modules/@openai/codex/vendor/x86_64-unknown-linux-musl/bin/codex"
	codexDaemon = codexDaemonHome + "0.162.1-x86_64-unknown-linux-musl/bin/codex"
)

// After an update, the processes that started before it still count as the version they run.
func TestRunningHarnesses(t *testing.T) {
	proc := harnessProcs(t)
	installed := []agentproto.HarnessVersion{{Harness: "claude", Version: "2.1.340"}, {Harness: "codex", Version: "0.162.1"}, {Harness: "opencode", Version: "2.4.5"}}
	proc(1, "1", "/usr/bin/bash")
	proc(10, "100", codexExe)
	proc(11, "110", Home+"/.local/share/claude/versions/2.1.325")
	proc(12, "120", "/usr/local/bin/opencode")
	want := []agentproto.HarnessVersion{{Harness: "claude", Version: "2.1.325"}, {Harness: "codex", Version: "0.162.1"}, {Harness: "opencode", Version: "2.4.5"}}
	if got := runningHarnesses(installed); !reflect.DeepEqual(got, want) {
		t.Fatalf("before: %+v", got)
	}

	noteRunning("codex", "0.162.1")
	installed[1].Version = "0.170.0"
	proc(10, "100", codexExe+deletedExe)
	proc(20, "200", codexExe)                             // started since
	proc(21, "210", codexDaemon)                          // its path says it
	proc(22, "220", "/usr/local/bin/opencode"+deletedExe) // nothing knows its version
	want = []agentproto.HarnessVersion{{Harness: "claude", Version: "2.1.325"}, {Harness: "codex", Version: "0.162.1"}, {Harness: "codex", Version: "0.170.0"}, {Harness: "opencode", Version: "2.4.5"}}
	if got := runningHarnesses(installed); !reflect.DeepEqual(got, want) {
		t.Fatalf("after: %+v", got)
	}

	// While an update keeps the version it replaced, its files are elsewhere.
	proc(10, "100", keptHarnesses+"/codex/package/vendor/x86_64-unknown-linux-musl/bin/codex")
	if got := runningHarnesses(installed); !reflect.DeepEqual(got, want) {
		t.Fatalf("while the old one is kept: %+v", got)
	}

	// A second update keeps the first's version for a process that is still there.
	noteRunning("codex", "0.170.0")
	if got := ran.m[harnessProc{10, "100", "codex"}]; got != "0.162.1" {
		t.Errorf("the oldest process is at %q", got)
	}
	if got := ran.m[harnessProc{20, "200", "codex"}]; got != "0.170.0" {
		t.Errorf("the second process is at %q", got)
	}
	if got := oldCodexDaemons("0.170.0"); !reflect.DeepEqual(got, []int{21}) {
		t.Errorf("old background servers %v", got)
	}
	if got := oldCodexDaemons("0.162.1"); len(got) != 0 {
		t.Errorf("one of the installed version is old: %v", got)
	}
}

func TestCodexDaemonBusy(t *testing.T) {
	harnessProcs(t)
	dir, now := t.TempDir(), time.Now()
	socket := "/tmp/codex-daemon-1000/abc"
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	control := filepath.Join(dir, "app-server-control")
	if err := os.MkdirAll(control, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(socket, filepath.Join(control, "app-server-control.sock")); err != nil {
		t.Fatal(err)
	}
	// As /proc/net/unix lists the server's own socket, and one more for each terminal connected.
	listens := "Num       RefCount Protocol Flags    Type St Inode Path\n0000000000000000: 00000002 00000000 00010000 0001 01 878492399 " + socket + "\n"
	write(filepath.Join(procDir, "net", "unix"), listens)
	if codexDaemonBusy(dir, now) {
		t.Error("busy with no terminal and no session")
	}
	write(filepath.Join(procDir, "net", "unix"), listens+"0000000000000000: 00000003 00000000 00000000 0001 03 878576085 "+socket+"\n")
	if !codexDaemonBusy(dir, now) {
		t.Error("free with a terminal connected")
	}
	write(filepath.Join(procDir, "net", "unix"), listens)
	rollout := filepath.Join(dir, "sessions", "2026", "12", "28", "rollout.jsonl")
	write(rollout, "{}\n")
	if !codexDaemonBusy(dir, now) {
		t.Error("free while a session is written")
	}
	if codexDaemonBusy(dir, now.Add(codexDaemonQuiet+time.Minute)) {
		t.Error("busy long after the last write")
	}
}
