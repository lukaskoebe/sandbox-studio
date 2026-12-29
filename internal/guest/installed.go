//go:build linux

package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// harnessModules is where npm installs packages globally, the harnesses' among them; tests
// point it elsewhere.
var harnessModules = "/usr/local/lib/node_modules"

// harnessVersionFiles hold the versions of the harnesses the base image installs from their
// release tarball rather than npm (images/base/Dockerfile), by harness; tests point them
// elsewhere. A computer on an older base image has OpenCode from npm instead.
var harnessVersionFiles = map[string]string{"opencode": "/usr/local/lib/opencode/version"}

// npmBinary installs a harness's update; tests point it elsewhere.
var npmBinary = "/usr/local/bin/npm"

const (
	toolsTimeout  = 20 * time.Second
	updateTimeout = 10 * time.Minute
)

// harnessUpdating holds while a harness updates: npm installs one at a time.
var harnessUpdating sync.Mutex

// replyTools answers KindTools: the harnesses' versions and what mise has.
func (a *Agent) replyTools(st net.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), toolsTimeout)
	defer cancel()
	return agentproto.WriteJSONLine(st, a.installedTools(ctx))
}

func (a *Agent) installedTools(ctx context.Context) agentproto.Tools {
	t := agentproto.Tools{Keeps: true, Harnesses: withHomeClaude(harnessVersions(harnessModules, harnessVersionFiles)), Mise: []agentproto.MiseTool{},
		ClaudeACP: packageVersion(harnessModules, agentproto.ClaudeACPPackage)}
	t.Running = runningHarnesses(t.Harnesses)
	out, err := a.miseList(ctx)
	if err == nil {
		t.Mise, err = parseMiseList(out)
	}
	if err != nil {
		t.MiseError = err.Error()
	}
	return t
}

// harnessVersions reads the versions of the harnesses' packages in modules, or of a harness
// without one, its version file in files.
func harnessVersions(modules string, files map[string]string) []agentproto.HarnessVersion {
	out := []agentproto.HarnessVersion{}
	harnesses := slices.Collect(maps.Keys(agentproto.HarnessPackages))
	for h := range files {
		if !slices.Contains(harnesses, h) {
			harnesses = append(harnesses, h)
		}
	}
	slices.Sort(harnesses)
	for _, h := range harnesses {
		v := ""
		if pkg, ok := agentproto.HarnessPackages[h]; ok {
			v = packageVersion(modules, pkg)
		}
		if v == "" && files[h] != "" {
			v = fileVersion(files[h])
		}
		if v != "" {
			out = append(out, agentproto.HarnessVersion{Harness: h, Version: v})
		}
	}
	return out
}

// fileVersion is the version a version file holds, or "" for one that doesn't hold one.
func fileVersion(path string) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 64 {
		return ""
	}
	v := strings.TrimSpace(string(b))
	if !agentproto.HarnessVersionPattern.MatchString(v) {
		return ""
	}
	return v
}

func packageVersion(modules, pkg string) string {
	b, err := os.ReadFile(filepath.Join(modules, filepath.FromSlash(pkg), "package.json"))
	if err != nil {
		return ""
	}
	var p struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &p) != nil || len(p.Version) > 64 {
		return ""
	}
	return p.Version
}

// miseList runs `mise ls --json` as the agent user, in its home, with the global config and
// toolchains in MiseDir as its login shells have them. It doesn't download anything.
func (a *Agent) miseList(ctx context.Context) ([]byte, error) {
	if _, err := os.Stat(miseBinary); err != nil {
		return nil, errors.New("mise isn't installed")
	}
	cmd := a.command(miseBinary, "ls", "--json")
	cmd.Env = append(cmd.Env,
		"MISE_DATA_DIR="+MiseDir, "MISE_CONFIG_DIR="+MiseDir+"/config",
		"MISE_INSTALLS_DIR="+MiseDir+"/installs", "MISE_SHIMS_DIR="+MiseDir+"/shims",
		"MISE_OFFLINE=1", "MISE_YES=0", "NO_COLOR=1")
	res, err := execRun(ctx, cmd, agentproto.RunRequest{Args: []string{"mise"}, TimeoutSec: int(toolsTimeout / time.Second)})
	switch {
	case err != nil:
		return nil, err
	case res.Truncated:
		return nil, errors.New("mise listed too much")
	case res.ExitCode != 0:
		return nil, fmt.Errorf("mise ls: exit code %d: %s", res.ExitCode, tail(res.Stderr, 512))
	}
	return []byte(res.Stdout), nil
}

// parseMiseList reads `mise ls --json`: each tool's versions, those a config pins with the
// config's path and what it asks for.
func parseMiseList(b []byte) ([]agentproto.MiseTool, error) {
	var raw map[string][]struct {
		Version   string `json:"version"`
		Requested string `json:"requested_version"`
		Source    *struct {
			Path string `json:"path"`
		} `json:"source"`
		Installed *bool `json:"installed"` // older mise lists only what is installed
		Active    bool  `json:"active"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("reading mise ls: %w", err)
	}
	out := []agentproto.MiseTool{}
	for name, versions := range raw {
		for _, v := range versions {
			t := agentproto.MiseTool{
				Name: clip(name, 200), Version: clip(v.Version, 100), Requested: clip(v.Requested, 100),
				Installed: v.Installed == nil || *v.Installed, Active: v.Active,
			}
			if v.Source != nil {
				t.Config = clip(v.Source.Path, 500)
			}
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(x, y agentproto.MiseTool) int {
		if c := strings.Compare(x.Name, y.Name); c != 0 {
			return c
		}
		return strings.Compare(x.Version, y.Version)
	})
	if len(out) > agentproto.MaxMiseTools {
		out = out[:agentproto.MaxMiseTools]
	}
	return out, nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}

// updateHarness answers KindHarnessUpdate: it installs the version over the base image's, in
// /usr/local as root (Claude Code in the home), and the reply lists the tools as they are then.
// Processes that run keep the version they started with: Studio starts the chats' agents again
// (chat.Service.HarnessUpdated), and Codex's background server is stopped once it is free.
func (a *Agent) updateHarness(st net.Conn, br *bufio.Reader) error {
	var req agentproto.HarnessUpdate
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	if err := checkHarnessUpdate(req); err != nil {
		return replyError(st, err)
	}
	if !harnessUpdating.TryLock() {
		return replyError(st, errors.New("a harness is being updated already"))
	}
	defer harnessUpdating.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()
	before := installedHarness(req.Harness)
	noteRunning(req.Harness, before)
	if err := a.installHarness(ctx, req); err != nil {
		if req.Keep {
			err = errors.Join(err, a.undoFailed(req.Harness, before))
		}
		return replyError(st, err)
	}
	if req.Harness == "codex" {
		go retireCodexDaemon()
	}
	broken := ""
	if req.Keep {
		// With a time of its own: a slow download left little of the update's.
		var err error
		if broken, err = a.brokenHarness(context.Background(), req.Harness, req.Version); err != nil {
			return replyError(st, errors.Join(err, a.undoFailed(req.Harness, before)))
		}
	}
	tctx, tcancel := context.WithTimeout(context.Background(), toolsTimeout)
	defer tcancel()
	t := a.installedTools(tctx)
	t.Broken = broken
	return agentproto.WriteJSONLine(st, t)
}

// installHarness installs what req asks for.
func (a *Agent) installHarness(ctx context.Context, req agentproto.HarnessUpdate) error {
	switch {
	case req.Harness == "claude" && claudeNative():
		// An image without Claude Code: its native build goes in the home, and its chat
		// adapter, if missing, in /usr/local.
		if req.Keep {
			if err := a.keepClaude(ctx); err != nil {
				return err
			}
		}
		return a.installClaude(ctx, req.Version, req.Adapter)
	case req.Harness == "opencode":
		if req.Keep {
			if err := keepOpenCode(); err != nil {
				return err
			}
		}
		return installOpenCode(ctx, req.Version)
	}
	return installPackage(ctx, req.Harness, req.Version, req.Keep)
}

// installedHarness is the version of harness this computer has, or "".
func installedHarness(harness string) string {
	return versionOf(withHomeClaude(harnessVersions(harnessModules, harnessVersionFiles)), harness)
}

// checkHarnessUpdate checks that an update names an updatable harness and an exact version.
func checkHarnessUpdate(req agentproto.HarnessUpdate) error {
	if !slices.Contains(agentproto.UpdatableHarnesses, req.Harness) {
		return fmt.Errorf("%q can't be updated here", req.Harness)
	}
	if !agentproto.HarnessVersionPattern.MatchString(req.Version) {
		return fmt.Errorf("%q is not an exact version", req.Version)
	}
	return nil
}

// openCodeScript installs OpenCode $1 for platform $2 from its GitHub release as the base image
// does, checked against the release's SHA256SUMS. The new binary replaces the old in one step,
// and only once it runs and says its version: an OpenCode that runs goes on.
const openCodeScript = `set -eu
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
cd "$d"
f="opencode-linux-$2.tar.gz"
base="https://github.com/` + agentproto.OpenCodeRepo + `/releases/download/v$1"
curl -fsSL --retry 2 -o "$f" "$base/$f"
curl -fsSL --retry 2 -o SHA256SUMS "$base/SHA256SUMS"
awk -v f="$f" '$2 == f || $2 == "*" f' SHA256SUMS > sum
[ -s sum ] || { echo "the release has no checksum for $f" >&2; exit 1; }
sha256sum -c --quiet sum
tar -xzf "$f" --no-same-owner opencode
chmod 755 opencode
got=$(HOME="$d" ./opencode --version)
[ "${got#opencode }" = "v$1" ] || [ "$got" = "$1" ] || { echo "the build says it is $got" >&2; exit 1; }
install -m 755 opencode /usr/local/bin/.opencode-new
mv -f /usr/local/bin/.opencode-new /usr/local/bin/opencode
mkdir -p /usr/local/lib/opencode
echo "$1" > /usr/local/lib/opencode/version`

// installOpenCode installs an OpenCode 2 release over the base image's. Its downloads go through
// the environment's network rules.
func installOpenCode(ctx context.Context, version string) error {
	if packageVersion(harnessModules, agentproto.HarnessPackages["opencode"]) != "" {
		return errors.New("this computer has OpenCode 1 from an older base image: rebase it to get OpenCode 2")
	}
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[goruntime.GOARCH]
	if arch == "" {
		return fmt.Errorf("OpenCode has no build for %s", goruntime.GOARCH)
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", openCodeScript, "studio-opencode-install", version, arch)
	cmd.Env = append([]string{
		"HOME=/root", "LANG=C.UTF-8", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}, readEnvironmentFile("/etc/environment")...)
	cmd.Dir = "/"
	cmd.WaitDelay = 5 * time.Second
	var out tailBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("installing OpenCode %s took longer than %s", version, updateTimeout)
		}
		return fmt.Errorf("installing OpenCode %s: %v: %s", version, err, tail(out.String(), agentproto.MaxUpdateOutput))
	}
	if got := fileVersion(harnessVersionFiles["opencode"]); got != version {
		return fmt.Errorf("the install left OpenCode at %q, not %s", got, version)
	}
	return nil
}

// npmInstall installs spec globally, as the base image does, with a cache of its own that it
// removes after. Its downloads go through the environment's network rules, which trust the
// environment's CA through /etc/environment's NODE_EXTRA_CA_CERTS. No secret is passed.
func npmInstall(ctx context.Context, spec string, flags ...string) error {
	cache, err := os.MkdirTemp("", "studio-npm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(cache)
	args := append([]string{"install", "-g", "--no-fund", "--no-audit", "--no-update-notifier"}, flags...)
	cmd := exec.CommandContext(ctx, npmBinary, append(args, spec)...)
	cmd.Env = append([]string{
		"HOME=/root", "LANG=C.UTF-8", "NO_COLOR=1",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"npm_config_cache=" + cache,
	}, readEnvironmentFile("/etc/environment")...)
	cmd.Dir = "/"
	cmd.WaitDelay = 5 * time.Second
	var out tailBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("npm install %s took longer than %s", spec, updateTimeout)
		}
		return fmt.Errorf("npm install %s: %v: %s", spec, err, tail(out.String(), agentproto.MaxUpdateOutput))
	}
	return nil
}

// tailBuffer keeps the last bytes written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - 4*agentproto.MaxUpdateOutput; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
