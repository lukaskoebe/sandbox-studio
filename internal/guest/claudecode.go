//go:build linux

package guest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Claude Code isn't in the base image: it is Anthropic's software under Anthropic's terms. A
// computer whose teammate runs it installs it on its first start from Anthropic's own
// distribution, the native build, into the agent user's home (docs/harnesses.md, installing
// Claude Code). The home disk keeps it through stops, rebases and forks; /usr/local/bin/claude
// points at it, so every path that names it, and the login shell's PATH on older images, still
// find it.
var (
	// claudeReleases is where Anthropic's native installer downloads Claude Code from.
	claudeReleases = "https://downloads.claude.ai/claude-code-releases"
	// claudeHomeBin is the launcher the native installer writes, a link to its version under
	// ~/.local/share/claude/versions that Claude Code's own updates move.
	claudeHomeBin = Home + "/.local/bin/claude"
	// claudeLink is where the image used to install it, and where Studio points chats.
	claudeLink = "/usr/local/bin/claude"
)

// claudeNative reports whether Claude Code installs natively here: the image has no npm copy
// of it, as images from before v0.45 do.
func claudeNative() bool {
	_, err := os.Stat(filepath.Join(harnessModules, filepath.FromSlash(agentproto.HarnessPackages["claude"]), "package.json"))
	return err != nil
}

// claudePlatform is the name Claude Code's releases give this computer's platform.
func claudePlatform() (string, error) {
	switch goruntime.GOARCH {
	case "amd64":
		return "linux-x64", nil
	case "arm64":
		return "linux-arm64", nil
	}
	return "", fmt.Errorf("Claude Code has no build for %s", goruntime.GOARCH)
}

// installClaude installs Claude Code version in the home as Anthropic's native installer does:
// it downloads the release's build, checks it against agentproto.ClaudeCodeChecksums (or, for
// a version Studio doesn't pin, the release's manifest), and has the build install itself as
// the agent user. The copy it leaves in the home is checked again, and /usr/local/bin linked to
// it. Then, when adapter asks for it, Claude's chat adapter is installed if the computer has
// none. The downloads go
// through the environment's network rules: Studio lets them reach downloads.claude.ai, and
// npm's registry while this runs (policy.ClaudeCodeHosts). No secret is passed.
func (a *Agent) installClaude(ctx context.Context, version string, adapter bool) error {
	if claudeHomeVersion() != version {
		if err := a.installClaudeCode(ctx, version); err != nil {
			return err
		}
	}
	if err := linkClaude(); err != nil {
		return err
	}
	if !adapter || packageVersion(harnessModules, agentproto.ClaudeACPPackage) != "" {
		return nil
	}
	spec := agentproto.ClaudeACPPackage + "@" + agentproto.ClaudeACPVersion
	return npmInstall(ctx, spec, "--omit=optional", "--before="+agentproto.ClaudeACPBefore)
}

func (a *Agent) installClaudeCode(ctx context.Context, version string) error {
	platform, err := claudePlatform()
	if err != nil {
		return err
	}
	sums, ok := agentproto.ClaudeCodeChecksums[platform]
	if version != agentproto.ClaudeCodeVersion || !ok {
		if sums, err = a.claudeManifest(ctx, version, platform); err != nil {
			return fmt.Errorf("installing Claude Code %s: %w", version, err)
		}
	}
	const script = `set -eu
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
curl -fsSL --retry 2 -o "$d/claude.zst" "$1"
echo "$2  $d/claude.zst" | sha256sum -c --quiet -
zstd -d -q -o "$d/claude" "$d/claude.zst"
echo "$3  $d/claude" | sha256sum -c --quiet -
chmod +x "$d/claude"
cd "$d"
"$d/claude" install "$4"`
	url := claudeReleases + "/" + version + "/" + platform + "/claude.zst"
	cmd := a.command("/bin/bash", "-c", script, "studio-claude-install", url, sums.Zst, sums.Binary, version)
	cmd.Env = append(cmd.Env, "NO_COLOR=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_TELEMETRY=1")
	res, err := execRun(ctx, cmd, agentproto.RunRequest{Args: []string{"claude installer"}, TimeoutSec: int(updateTimeout / time.Second)})
	if err != nil {
		return fmt.Errorf("installing Claude Code %s: %w", version, err)
	}
	out := res.Stdout + res.Stderr
	if res.ExitCode != 0 {
		return fmt.Errorf("installing Claude Code %s: exit code %d: %s", version, res.ExitCode, tail(out, agentproto.MaxUpdateOutput))
	}
	if got := claudeHomeVersion(); got != version {
		return fmt.Errorf("the installer left Claude Code at %q, not %s: %s", got, version, tail(out, agentproto.MaxUpdateOutput))
	}
	target, err := filepath.EvalSymlinks(claudeHomeBin)
	if err == nil {
		err = checkSHA256(target, sums.Binary)
	}
	if err != nil {
		// What the installer left isn't the build that was checked: it doesn't stay.
		_ = os.Remove(claudeHomeBin)
		if target != "" {
			_ = os.Remove(target)
		}
		return fmt.Errorf("installing Claude Code %s: the installed copy: %w", version, err)
	}
	return nil
}

// claudeManifest reads the checksums of version's build for platform from its release's
// manifests, for a version Studio doesn't pin.
func (a *Agent) claudeManifest(ctx context.Context, version, platform string) (agentproto.ClaudeCodeChecksum, error) {
	var sums agentproto.ClaudeCodeChecksum
	for _, m := range []struct {
		file string
		into *string
	}{{"manifest.zst.json", &sums.Zst}, {"manifest.json", &sums.Binary}} {
		cmd := a.command("curl", "-fsSL", "--retry", "2", "--max-filesize", "1048576", claudeReleases+"/"+version+"/"+m.file)
		res, err := execRun(ctx, cmd, agentproto.RunRequest{Args: []string{"curl"}, TimeoutSec: 60})
		if err == nil && res.ExitCode != 0 {
			err = fmt.Errorf("%s: exit code %d: %s", m.file, res.ExitCode, tail(res.Stderr, 200))
		}
		if err != nil {
			return sums, err
		}
		sum, err := manifestChecksum([]byte(res.Stdout), platform)
		if err != nil {
			return sums, fmt.Errorf("%s: %w", m.file, err)
		}
		*m.into = sum
	}
	return sums, nil
}

// sha256Hex is a SHA-256 checksum as the manifests write one.
var sha256Hex = regexp.MustCompile(`^[a-f0-9]{64}$`)

// manifestChecksum reads platform's checksum from a release manifest.
func manifestChecksum(data []byte, platform string) (string, error) {
	var m struct {
		Platforms map[string]struct {
			Checksum string `json:"checksum"`
		} `json:"platforms"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return "", err
	}
	sum := m.Platforms[platform].Checksum
	if !sha256Hex.MatchString(sum) {
		return "", fmt.Errorf("no checksum for %s", platform)
	}
	return sum, nil
}

// checkSHA256 checks the file at path against want, a hex SHA-256.
func checkSHA256(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("its checksum is %s, not %s", got, want)
	}
	return nil
}

// linkClaude points /usr/local/bin/claude at the home's launcher when the home has one and the
// image has no claude of its own. A rebase brings a new root disk, so the guest links again
// on every start.
func linkClaude() error {
	if _, err := os.Stat(claudeHomeBin); err != nil {
		return nil
	}
	if _, err := os.Lstat(claudeLink); err == nil {
		return nil
	}
	return os.Symlink(claudeHomeBin, claudeLink)
}

// claudeHomeVersion is the version the home's launcher points at, or "" without one: the
// native installer names each version's binary after it.
func claudeHomeVersion() string {
	target, err := os.Readlink(claudeHomeBin)
	if err != nil {
		return ""
	}
	v := filepath.Base(target)
	if !agentproto.HarnessVersionPattern.MatchString(v) {
		return ""
	}
	return v
}

// withHomeClaude adds the home's Claude Code to harnesses when the image has none.
func withHomeClaude(harnesses []agentproto.HarnessVersion) []agentproto.HarnessVersion {
	for _, h := range harnesses {
		if h.Harness == "claude" {
			return harnesses
		}
	}
	if v := claudeHomeVersion(); v != "" {
		harnesses = append(harnesses, agentproto.HarnessVersion{Harness: "claude", Version: v})
	}
	return harnesses
}

// forgetClaudeSignIn answers KindClaudeSignOut: it deletes the home's copy of Claude Code's
// sign-in, without opening it, so a fork starts signed out.
func forgetClaudeSignIn(st net.Conn) error {
	if err := os.Remove(filepath.Join(Home, agentproto.ClaudeCredentials)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return replyError(st, err)
	}
	return agentproto.WriteJSONLine(st, struct{}{})
}

// signInHome is the home whose Claude Code sign-in the guest keeps to itself; tests point it
// elsewhere.
var signInHome = Home

// privatePath reports whether the absolute path abs is Claude Code's sign-in, which the guest
// never hands to Studio (agentproto.ClaudeCredentials): the home's, or the one in
// $CLAUDE_CONFIG_DIR where that is set. A file is also checked once open (privateFile), for
// other names of the same file.
func privatePath(abs string) bool {
	for _, cred := range credentialFiles() {
		if filepath.Clean(abs) == cred {
			return true
		}
	}
	return false
}

// credentialFiles are where Claude Code may keep its sign-in in this computer.
func credentialFiles() []string {
	files := []string{filepath.Join(signInHome, filepath.FromSlash(agentproto.ClaudeCredentials))}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(dir) {
		files = append(files, filepath.Join(filepath.Clean(dir), filepath.Base(agentproto.ClaudeCredentials)))
	}
	return files
}

// privateFile reports whether the open file st describes is Claude Code's sign-in by another
// name: a hard link to it, which privatePath's names don't catch.
func privateFile(st unix.Stat_t) bool {
	for _, cred := range credentialFiles() {
		var c unix.Stat_t
		if unix.Stat(cred, &c) == nil && c.Dev == st.Dev && c.Ino == st.Ino {
			return true
		}
	}
	return false
}
