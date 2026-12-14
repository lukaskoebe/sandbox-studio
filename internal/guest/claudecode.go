//go:build linux

package guest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Claude Code isn't in the base image: its licence doesn't let Studio pass it on. A computer
// whose teammate runs it installs it on its first start from Anthropic's own distribution, the
// native installer, into the agent user's home (docs/harnesses.md, installing Claude Code). The
// home disk keeps it through stops, rebases and forks; /usr/local/bin/claude points at it, so
// every path that names it, and the login shell's PATH on older images, still find it.
var (
	// claudeBootstrap is the installer that https://claude.ai/install.sh redirects to. Fetching
	// it from here needs one host fewer through the network rules.
	claudeBootstrap = "https://downloads.claude.ai/claude-code-releases/bootstrap.sh"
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

// installClaude runs Anthropic's native installer as the agent user for version, then links
// the launcher into /usr/local/bin. Its downloads go through the environment's network rules;
// Studio lets them reach downloads.claude.ai (policy.ClaudeCodeHosts). No secret is passed.
func (a *Agent) installClaude(ctx context.Context, version string) error {
	const script = `set -eu
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
curl -fsSL --retry 2 -o "$d/bootstrap.sh" "$1"
bash "$d/bootstrap.sh" "$2"`
	cmd := a.command("/bin/bash", "-c", script, "studio-claude-install", claudeBootstrap, version)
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
	return linkClaude()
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
