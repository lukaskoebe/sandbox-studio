package policy

import (
	"slices"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// systemHosts are the hosts each system sandbox kind may reach (store/system.go): what a login
// or a one-shot CLI call needs and nothing else. Nobody is asked about these hosts, and the
// VMs get no other network. verify (S8): the hosts the Claude Code login and the Codex ChatGPT
// login call, which the live check of the owner's accounts confirms. Claude Code 2.1.287
// exchanges the code at platform.claude.com/v1/oauth/token. The Claude VMs install Claude Code
// from downloads.claude.ai first, as the base image has none.
var systemHosts = map[string][]string{
	store.SandboxKindClaudeLogin:   {"platform.claude.com", "api.anthropic.com", "downloads.claude.ai"},
	store.SandboxKindCodexLogin:    {"auth.openai.com"},
	store.SandboxKindClaudeUtility: {"api.anthropic.com", "downloads.claude.ai"},
	store.SandboxKindCodexUtility:  {"chatgpt.com"},
}

// buildHosts are the hosts a template build's own steps reach (internal/templatebuild): the
// base image's apt sources, and what mise and the Nix installer download for the tools a spec
// may pin. A build VM reaches them on ports 80 and 443 without anyone being asked, at every
// security level; anything else it connects to, such as the hosts of a spec's setup script, is
// asked as for any sandbox. Explicit deny rules still win.
var buildHosts = []string{
	// apt: the Debian archives and the base image's Docker repository.
	"deb.debian.org", "security.debian.org", "download.docker.com",
	// mise: its version lists, Node.js, Go, Python's version index, and the precompiled Python
	// builds on GitHub.
	"mise-versions.jdx.dev", "nodejs.org", "go.dev", "dl.google.com", "downloads.python.org",
	"github.com", "api.github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com",
	// The trust roots mise checks GitHub's build attestations against.
	"tuf-repo-cdn.sigstore.dev", "tuf-repo.github.com",
	// The pinned Nix release.
	"releases.nixos.org",
}

// BuildHosts returns the hosts a sandbox may reach without asking because it runs a template
// build, or nil for any other sandbox. Pass it as Request.Preapproved.
func BuildHosts(sb store.Sandbox) []string {
	if sb.BuildJobID == "" {
		return nil
	}
	return buildHosts
}

// SystemHosts returns the hosts a sandbox of kind may reach without asking, or nil for an
// ordinary sandbox. Pass it as Request.Allowed.
func SystemHosts(kind string) []string { return systemHosts[kind] }

// Claude Code's hosts (docs/network.md, Claude Code). A computer whose teammate runs Claude Code
// installs it on its first start from claudeInstallHosts without anyone being asked, and its
// chat adapter from npm's registry while that install runs. A terminal-only teammate's computer
// (teammates.TerminalOnly) also reaches platform.claude.com, where Claude Code's /login trades
// its code for the sign-in, without asking. api.anthropic.com and claude.ai, where Claude Code
// works and could as well send the computer's files to any account, are decided as any host
// is: the setup's rule allows them for the teammate, visibly and removably. Once allowed, the
// connections to all three are tunnelled, never terminated: the sign-in Claude Code keeps in
// the computer passes the gateway unopened, so Studio never sees it. claude.ai's connectors are
// refused there: they would reach the user's account services past Studio's MCP broker.
// Explicit deny rules still win.
var (
	claudeInstallHosts = []string{"downloads.claude.ai"}
	claudeACPHosts     = []string{"registry.npmjs.org"}
	claudeSignInHosts  = []string{"platform.claude.com"}
	claudeTunnelHosts  = []string{"api.anthropic.com", "platform.claude.com", "claude.ai"}
	claudeRefusedHosts = []string{"mcp-proxy.anthropic.com"}
)

// ClaudeTeammateHosts are the hosts the setup's rule allows a terminal-only teammate's
// computers: Claude Code talks to Anthropic there directly, through a tunnel Studio can't look
// inside.
var ClaudeTeammateHosts = []string{"api.anthropic.com", "claude.ai"}

// ClaudeCodeHosts returns the hosts a computer that runs Claude Code reaches on ports 80 and 443
// without asking: its install's, npm's registry while installing says an install runs, and for
// a terminal-only teammate its sign-in's. Pass them in Request.Preapproved.
func ClaudeCodeHosts(terminal, installing bool) []string {
	hosts := slices.Clone(claudeInstallHosts)
	if installing {
		hosts = append(hosts, claudeACPHosts...)
	}
	if terminal {
		hosts = append(hosts, claudeSignInHosts...)
	}
	return hosts
}

// harnessHosts are where a computer downloads a coding agent from, by harness (guest.updateHarness).
var harnessHosts = map[string][]string{
	"claude":   claudeInstallHosts,
	"codex":    {"registry.npmjs.org"},
	"opencode": {"github.com", "release-assets.githubusercontent.com"},
}

// HarnessHosts are the hosts a computer reaches on ports 80 and 443 without asking while Studio
// updates harness in it by itself (internal/harnessupdates): nobody is there to allow them. Deny
// rules still win.
func HarnessHosts(harness string) []string { return slices.Clone(harnessHosts[harness]) }

// ClaudeTunnelled reports whether a terminal-only teammate's computer reaches host, once
// allowed, through a tunnel the gateway never opens.
func ClaudeTunnelled(host string) bool { return slices.Contains(claudeTunnelHosts, Normalize(host)) }

// ClaudeRefused reports whether a terminal-only teammate's computer is refused host.
func ClaudeRefused(host string) bool { return slices.Contains(claudeRefusedHosts, Normalize(host)) }
