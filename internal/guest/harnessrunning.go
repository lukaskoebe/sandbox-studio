//go:build linux

package guest

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// A process that runs keeps the harness it started with when an update replaces the files: the
// tools list says which versions run, and Codex's own background server is stopped once nothing
// uses it (docs/harnesses.md#updating-a-harness).

// procDir is where the kernel lists the processes; tests point it elsewhere.
var procDir = "/proc"

const (
	deletedExe      = " (deleted)" // what the kernel adds to the path of a replaced program
	claudeVersions  = "/.local/share/claude/versions/"
	codexDaemonHome = Home + "/.codex/packages/app-server-daemon/releases/"
)

// ran are the processes that ran a harness as an update replaced it, by process, with their version:
// their file is gone, so nothing else tells it.
var ran struct {
	sync.Mutex
	m map[harnessProc]string
}

// harnessProc is a process, whose start time tells it from a later one with its ID.
type harnessProc struct {
	pid     int
	start   string
	harness string
}

// harnessOf is the harness a program at exe is, and its version when the path says it. replaced
// is set for a program an update has taken away or put aside since it started.
func harnessOf(exe string) (harness, version string, replaced bool) {
	exe, replaced = strings.CutSuffix(exe, deletedExe)
	if _, rest, ok := strings.Cut(exe, claudeVersions); ok {
		version, _, _ = strings.Cut(rest, "/")
		return "claude", version, replaced
	}
	if v := codexDaemonVersion(exe); v != "" {
		return "codex", v, replaced
	}
	// A version an update keeps is moved there, with the processes that run it.
	kept := strings.HasPrefix(exe, keptHarnesses+"/")
	replaced = replaced || kept
	switch {
	case (kept || strings.Contains(exe, "/node_modules/@openai/")) && filepath.Base(exe) == "codex":
		return "codex", "", replaced
	case exe == "/usr/local/bin/opencode":
		return "opencode", "", replaced
	}
	return "", "", false
}

// codexDaemonVersion is the version of Codex's background server at exe, "" for another program.
// Codex copies itself to releases/<version>-<platform> in the home for it.
func codexDaemonVersion(exe string) string {
	rest, ok := strings.CutPrefix(strings.TrimSuffix(exe, deletedExe), codexDaemonHome)
	if !ok {
		return ""
	}
	dir, _, _ := strings.Cut(rest, "/")
	for _, arch := range []string{"-x86_64-", "-aarch64-"} {
		if v, _, ok := strings.Cut(dir, arch); ok {
			return v
		}
	}
	return dir
}

// eachHarnessProc calls do for each process that runs a harness.
func eachHarnessProc(do func(p harnessProc, exe, version string, replaced bool)) {
	entries, err := os.ReadDir(procDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		exe, err := os.Readlink(filepath.Join(procDir, e.Name(), "exe"))
		if err != nil {
			continue // a kernel thread, or it just ended
		}
		harness, version, replaced := harnessOf(exe)
		if harness == "" {
			continue
		}
		if f, ok := procStat(procDir, pid); ok {
			do(harnessProc{pid, f[19], harness}, exe, version, replaced)
		}
	}
}

// noteRunning keeps the version of the processes that run harness, which is about to be replaced
// and is installed at version now, and forgets the processes that ended.
func noteRunning(harness, version string) {
	ran.Lock()
	defer ran.Unlock()
	now := map[harnessProc]string{}
	eachHarnessProc(func(p harnessProc, _, v string, replaced bool) {
		switch before, ok := ran.m[p]; {
		case v != "": // its path says it
		case ok:
			now[p] = before
		case p.harness == harness && !replaced && version != "":
			now[p] = version
		}
	})
	ran.m = now
}

// runningHarnesses are the versions of the harnesses that processes run now, given the installed
// ones, by harness and version. One whose version isn't known any more is left out.
func runningHarnesses(installed []agentproto.HarnessVersion) []agentproto.HarnessVersion {
	ran.Lock()
	defer ran.Unlock()
	var out []agentproto.HarnessVersion
	eachHarnessProc(func(p harnessProc, _, v string, replaced bool) {
		if v == "" {
			v = ran.m[p]
		}
		if v == "" && !replaced {
			v = versionOf(installed, p.harness)
		}
		h := agentproto.HarnessVersion{Harness: p.harness, Version: clip(v, 64)}
		if v != "" && !slices.Contains(out, h) {
			out = append(out, h)
		}
	})
	slices.SortFunc(out, func(a, b agentproto.HarnessVersion) int {
		if c := strings.Compare(a.Harness, b.Harness); c != 0 {
			return c
		}
		return strings.Compare(a.Version, b.Version)
	})
	return out
}

func versionOf(list []agentproto.HarnessVersion, harness string) string {
	for _, h := range list {
		if h.Harness == harness {
			return h.Version
		}
	}
	return ""
}

// Codex's background server: a `codex` the user types in a shell starts one from its own copy in
// the home, and it outlives the terminal. An update of Codex leaves it on the old version, and later
// terminals join it. Studio's config keeps new ones from starting (harness.Codex.Render).
const codexDaemonQuiet = 10 * time.Minute // how long its sessions wrote nothing before it is stopped

// codexDaemonLook is how often retireCodexDaemon looks whether the server is free.
var codexDaemonLook = 30 * time.Second

// codexRetiring holds while retireCodexDaemon waits.
var codexRetiring sync.Mutex

// retireCodexDaemon stops Codex's background servers of another version than the installed one,
// each once no terminal is connected to it and no session wrote for a while: stopping it earlier
// would end a turn, or leave the terminal without its answers. It returns once none is left.
func retireCodexDaemon() {
	if !codexRetiring.TryLock() {
		return
	}
	defer codexRetiring.Unlock()
	for {
		old := oldCodexDaemons(versionOf(harnessVersions(harnessModules, nil), "codex"))
		if len(old) == 0 {
			return
		}
		if !codexDaemonBusy(Home+"/.codex", time.Now()) {
			for _, pid := range old {
				_ = syscall.Kill(pid, syscall.SIGTERM) // gone already is fine
			}
		}
		time.Sleep(codexDaemonLook)
	}
}

// oldCodexDaemons are the processes of Codex's background server, and of the updater beside it, that
// run another version than installed.
func oldCodexDaemons(installed string) []int {
	var pids []int
	eachHarnessProc(func(p harnessProc, exe, _ string, _ bool) {
		if v := codexDaemonVersion(exe); v != "" && v != installed {
			pids = append(pids, p.pid)
		}
	})
	return pids
}

// codexDaemonBusy says whether a terminal is connected to the background server of the CODEX_HOME
// at dir, or one of its sessions was written to lately, as by a turn whose terminal was closed.
func codexDaemonBusy(dir string, now time.Time) bool {
	socket := filepath.Join(dir, "app-server-control", "app-server-control.sock")
	if to, err := os.Readlink(socket); err == nil { // Codex keeps the socket itself in /tmp
		socket = to
	}
	if f, err := os.Open(filepath.Join(procDir, "net", "unix")); err == nil {
		defer f.Close()
		for sc := bufio.NewScanner(f); sc.Scan(); {
			// Num RefCount Protocol Flags Type St Inode Path; St 03 is a connected socket.
			if c := strings.Fields(sc.Text()); len(c) == 8 && c[5] == "03" && c[7] == socket {
				return true
			}
		}
	}
	lately := false
	_ = filepath.WalkDir(filepath.Join(dir, "sessions"), func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // a folder that went meanwhile holds no turn
		}
		if i, err := d.Info(); err == nil && now.Sub(i.ModTime()) < codexDaemonQuiet {
			lately = true
			return filepath.SkipAll
		}
		return nil
	})
	return lately
}
