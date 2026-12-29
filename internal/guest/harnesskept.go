//go:build linux

package guest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Studio updates harnesses by itself too (internal/harnessupdates), with nobody there to notice one
// that doesn't work. Such an update keeps the version it replaces (agentproto.HarnessUpdate.Keep)
// until Studio has tried the new one, and settles it then (agentproto.KindHarnessKept): the old
// version goes, or comes back from the kept copy without a download.

var (
	// keptHarnesses holds a directory per harness with the version an update replaced. It is on
	// the disk of harnessModules and harnessBin, so that a version moves there and back by a
	// rename. Tests point the three elsewhere.
	keptHarnesses = "/usr/local/lib/studio-kept"
	// harnessBin is where the harnesses' commands are.
	harnessBin = "/usr/local/bin"
	// asAgent builds a command that runs as the agent user; tests, which aren't root, run it as
	// themselves.
	asAgent = (*Agent).command
)

// What a kept version's directory holds.
const (
	keptVersion = "version" // its version
	keptPackage = "package" // an npm package's directory
	keptBin     = "bin"     // the package's links in harnessBin, or OpenCode's program
	keptLink    = "link"    // where Claude Code's launcher in the home pointed
)

// claudeKeepScript keeps, as the agent user, the build at $1 as $2: a second name of the file, which
// Claude Code's own clean-up of old versions leaves alone.
const claudeKeepScript = `set -eu
mkdir -p "$(dirname "$2")"
ln -f "$1" "$2"`

// claudeRestoreScript puts the build kept as $2 back at $1 and points the launcher $3 at it.
const claudeRestoreScript = `set -eu
mkdir -p "$(dirname "$1")"
[ -e "$1" ] || ln "$2" "$1"
ln -sfn "$1" "$3.studio"
mv -fT "$3.studio" "$3"
rm -f "$2"`

func keptDir(harness string) string { return filepath.Join(keptHarnesses, harness) }

// keptClaude is where the home keeps the build of version.
func keptClaude(version string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(claudeHomeBin))), ".local/share/claude/studio-kept", version)
}

// dropKept forgets the version of harness an update kept.
func (a *Agent) dropKept(ctx context.Context, harness string) {
	dir := keptDir(harness)
	if _, err := os.Readlink(filepath.Join(dir, keptLink)); err == nil {
		if v := fileVersion(filepath.Join(dir, keptVersion)); v != "" {
			_ = a.script(ctx, `rm -f "$1"`, keptClaude(v))
		}
	}
	_ = os.RemoveAll(dir)
}

// startKeeping makes the empty directory for the version of harness that is about to be replaced.
func startKeeping(harness, version string) (string, error) {
	dir := keptDir(harness)
	if version == "" {
		return "", fmt.Errorf("this computer has no %s to keep", harness)
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(dir, keptBin), 0o755); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, keptVersion), []byte(version+"\n"), 0o644)
}

// installPackage installs version of harness from npm beside the one in place and swaps the two, so
// that a download that fails changes nothing and the command is missing only for a moment. With keep
// the old one stays in keptDir.
func installPackage(ctx context.Context, harness, version string, keep bool) error {
	pkg := agentproto.HarnessPackages[harness]
	if err := os.MkdirAll(keptHarnesses, 0o755); err != nil {
		return err
	}
	stage := filepath.Join(keptHarnesses, "."+harness+"-new")
	_ = os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if err := npmInstall(ctx, pkg+"@"+version, "--prefix", stage); err != nil {
		return err
	}
	modules := filepath.Join(stage, "lib", "node_modules")
	if got := packageVersion(modules, pkg); got != version {
		return fmt.Errorf("npm installed %s at %q, not %s", pkg, got, version)
	}
	next := filepath.Join(modules, filepath.FromSlash(pkg))
	live := filepath.Join(harnessModules, filepath.FromSlash(pkg))
	old := packageVersion(harnessModules, pkg)
	links, err := os.ReadDir(filepath.Join(stage, "bin"))
	if err != nil {
		return err
	}
	if old == "" {
		if keep {
			return fmt.Errorf("this computer has no %s to keep", harness)
		}
		if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
			return err
		}
		_ = os.RemoveAll(live)
		if err := os.Rename(next, live); err != nil {
			return err
		}
		return linkBins(filepath.Join(stage, "bin"), links)
	}
	dir, err := startKeeping(harness, old)
	if err != nil {
		return err
	}
	for _, l := range links {
		if to, err := os.Readlink(filepath.Join(harnessBin, l.Name())); err == nil {
			if err := os.Symlink(to, filepath.Join(dir, keptBin, l.Name())); err != nil {
				return err
			}
		}
	}
	if err := moveDir(ctx, live, filepath.Join(dir, keptPackage)); err != nil {
		return err
	}
	if err := os.Rename(next, live); err != nil {
		return errors.Join(err, os.Rename(filepath.Join(dir, keptPackage), live))
	}
	if err := linkBins(filepath.Join(stage, "bin"), links); err != nil {
		return err
	}
	if !keep {
		_ = os.RemoveAll(dir)
	}
	return nil
}

// moveDir moves a directory. One that is still the image's can't be renamed on the root disk, an
// overlay of the image's layers (EXDEV), so it is copied.
func moveDir(ctx context.Context, from, to string) error {
	err := os.Rename(from, to)
	if !errors.Is(err, unix.EXDEV) {
		return err
	}
	if out, err := exec.CommandContext(ctx, "/bin/cp", "-a", from, to).CombinedOutput(); err != nil {
		return fmt.Errorf("copying %s: %v: %s", from, err, tail(string(out), 512))
	}
	// Both are whole now. Without its package.json the one left behind has no version, so should the
	// computer stop while it is deleted, Studio puts the copy back (harnessupdates.Service.finish).
	unix.Sync()
	if err := os.Remove(filepath.Join(from, "package.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.RemoveAll(from)
}

// undoFailed leaves harness at the version before after an update that failed: it is still there,
// or comes back from the kept copy.
func (a *Agent) undoFailed(harness, before string) error {
	ctx, cancel := context.WithTimeout(context.Background(), toolsTimeout)
	defer cancel()
	if installedHarness(harness) != before && fileVersion(filepath.Join(keptDir(harness), keptVersion)) != "" {
		return a.restoreHarness(ctx, harness)
	}
	a.dropKept(ctx, harness)
	return nil
}

// linkBins makes the links of dir in harnessBin, each in one step.
func linkBins(dir string, links []os.DirEntry) error {
	for _, l := range links {
		to, err := os.Readlink(filepath.Join(dir, l.Name()))
		if err != nil {
			continue
		}
		at := filepath.Join(harnessBin, l.Name())
		if was, err := os.Readlink(at); err == nil && was == to {
			continue
		}
		tmp := filepath.Join(harnessBin, ".studio-"+l.Name())
		_ = os.Remove(tmp)
		if err := os.Symlink(to, tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, at); err != nil {
			return err
		}
	}
	return nil
}

// keepOpenCode keeps OpenCode's program, whose update puts another file in its place.
func keepOpenCode() error {
	dir, err := startKeeping("opencode", fileVersion(harnessVersionFiles["opencode"]))
	if err != nil {
		return err
	}
	return os.Link(filepath.Join(harnessBin, "opencode"), filepath.Join(dir, keptBin, "opencode"))
}

// keepClaude keeps the build Claude Code's launcher in the home points at.
func (a *Agent) keepClaude(ctx context.Context) error {
	version := claudeHomeVersion()
	dir, err := startKeeping("claude", version)
	if err != nil {
		return err
	}
	to, err := os.Readlink(claudeHomeBin)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(to) {
		to = filepath.Join(filepath.Dir(claudeHomeBin), to)
	}
	if err := a.script(ctx, claudeKeepScript, to, keptClaude(version)); err != nil {
		return fmt.Errorf("keeping Claude Code %s: %w", version, err)
	}
	return os.Symlink(to, filepath.Join(dir, keptLink))
}

// script runs a shell script of Studio's as the agent user, with args.
func (a *Agent) script(ctx context.Context, script string, args ...string) error {
	cmd := asAgent(a, "/bin/sh", append([]string{"-c", script, "studio-kept"}, args...)...)
	res, err := execRun(ctx, cmd, agentproto.RunRequest{Args: []string{"sh"}, TimeoutSec: int(toolsTimeout / time.Second)})
	if err == nil && res.ExitCode != 0 {
		err = fmt.Errorf("exit code %d: %s", res.ExitCode, tail(res.Stderr, 512))
	}
	return err
}

// settleHarness answers KindHarnessKept.
func (a *Agent) settleHarness(st net.Conn, br *bufio.Reader) error {
	var req agentproto.HarnessKept
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	if !slices.Contains(agentproto.UpdatableHarnesses, req.Harness) {
		return replyError(st, fmt.Errorf("%q can't be updated here", req.Harness))
	}
	if !harnessUpdating.TryLock() {
		return replyError(st, errors.New("a harness is being updated already"))
	}
	defer harnessUpdating.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), toolsTimeout)
	defer cancel()
	if req.Restore {
		noteRunning(req.Harness, installedHarness(req.Harness))
		if err := a.restoreHarness(ctx, req.Harness); err != nil {
			return replyError(st, fmt.Errorf("putting the old version back: %w", err))
		}
	} else {
		a.dropKept(ctx, req.Harness)
	}
	return agentproto.WriteJSONLine(st, a.installedTools(ctx))
}

// restoreHarness puts back the version of harness an update kept.
func (a *Agent) restoreHarness(ctx context.Context, harness string) error {
	dir := keptDir(harness)
	version := fileVersion(filepath.Join(dir, keptVersion))
	if version == "" {
		return errors.New(agentproto.NoKeptHarness)
	}
	if to, err := os.Readlink(filepath.Join(dir, keptLink)); err == nil {
		if err := a.script(ctx, claudeRestoreScript, to, keptClaude(version), claudeHomeBin); err != nil {
			return err
		}
		return os.RemoveAll(dir)
	}
	if harness == "opencode" {
		if err := os.Rename(filepath.Join(dir, keptBin, "opencode"), filepath.Join(harnessBin, "opencode")); err != nil {
			return err
		}
		if err := os.WriteFile(harnessVersionFiles["opencode"], []byte(version+"\n"), 0o644); err != nil {
			return err
		}
		return os.RemoveAll(dir)
	}
	live := filepath.Join(harnessModules, filepath.FromSlash(agentproto.HarnessPackages[harness]))
	if _, err := os.Stat(filepath.Join(dir, keptPackage)); err != nil {
		return err
	}
	if err := os.RemoveAll(live); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(dir, keptPackage), live); err != nil {
		return err
	}
	links, err := os.ReadDir(filepath.Join(dir, keptBin))
	if err != nil {
		return err
	}
	if err := linkBins(filepath.Join(dir, keptBin), links); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// versionIn finds the versions in what a harness's --version prints: "codex-cli 0.170.0",
// "2.1.340 (Claude Code)", "opencode v2.5.0".
var versionIn = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.]+)?`)

// brokenHarness runs the installed harness for its version, as the agent user, and says what is wrong
// with it, or "". err is that it took too long to tell, as on a busy computer.
func (a *Agent) brokenHarness(ctx context.Context, harness, version string) (broken string, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := asAgent(a, filepath.Join(harnessBin, harness), "--version")
	cmd.Env = append(cmd.Env, "NO_COLOR=1", "DISABLE_AUTOUPDATER=1", "OPENCODE_DISABLE_AUTOUPDATE=1")
	res, err := execRun(ctx, cmd, agentproto.RunRequest{Args: []string{harness}, TimeoutSec: 90}) // ctx ends it first
	switch {
	case ctx.Err() != nil:
		return "", fmt.Errorf("%s --version didn't answer within a minute", harness)
	case err != nil:
		return err.Error(), nil
	case res.ExitCode != 0:
		return fmt.Sprintf("%s --version: exit code %d: %s", harness, res.ExitCode, tail(res.Stderr+res.Stdout, 512)), nil
	case !slices.Contains(versionIn.FindAllString(res.Stdout, -1), version):
		return fmt.Sprintf("%s --version says %q, not %s", harness, tail(res.Stdout, 100), version), nil
	}
	return "", nil
}
