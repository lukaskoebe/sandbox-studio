package agentproto

import "regexp"

// KindTools (host → guest) asks what the sandbox has installed: no request line, and the guest
// replies with a Tools line, or an Error. A guest older than v0.30.0 replies with an Error.
const KindTools = "tools"

// KindHarnessUpdate (host → guest): the host writes a HarnessUpdate line; the guest installs
// that version of the harness's CLI, Codex from npm and OpenCode from its GitHub release as root
// over the one in /usr/local, Claude Code in the home, and replies with the Tools it then has, or
// an Error. A guest older than v0.48.0 updates only Claude Code.
const KindHarnessUpdate = "harness-update"

// KindHarnessKept (host → guest): the host writes a HarnessKept line; the guest puts back the
// version an update with HarnessUpdate.Keep kept, or deletes it, and replies with the Tools it
// then has, or an Error. Only a guest whose Tools say Keeps knows it.
const KindHarnessKept = "harness-kept"

// NoKeptHarness is in the guest's Error when it has no version to put back.
const NoKeptHarness = "no version is kept"

// Limits of a tools reply.
const (
	MaxMiseTools    = 500
	MaxToolsLine    = 1 << 20
	MaxUpdateOutput = 4 << 10 // the end of npm's output an Error carries
)

// HarnessPackages are the npm packages of the harnesses the base image installs, by harness.
// OpenCode 2 is not on npm: the base image installs it from its release (images/base/Dockerfile),
// and opencode-ai is the package of OpenCode 1.x in computers on an older base image.
var HarnessPackages = map[string]string{
	"claude":   "@anthropic-ai/claude-code",
	"codex":    "@openai/codex",
	"opencode": "opencode-ai",
}

// ClaudeCodeVersion is the Claude Code a computer installs on its first start, when its teammate
// runs it and the image has none: the version Claude's chat adapter (ClaudeACPVersion) is made
// for. The guest installs Anthropic's native build in the home (KindHarnessUpdate), checked
// against ClaudeCodeChecksums.
const ClaudeCodeVersion = "2.1.325"

// ClaudeCodeChecksum is the SHA-256 of a native Claude Code release for one platform: of the
// zstd-compressed download, and of the binary in it.
type ClaudeCodeChecksum struct{ Zst, Binary string }

// ClaudeCodeChecksums pins ClaudeCodeVersion's downloads by platform, as Anthropic's
// manifest.json and manifest.zst.json for the release list them: the install checks the
// download, the binary and the copy the installer leaves in the home against them, so it rests
// on Studio's pin rather than on the connection to downloads.claude.ai. Change them with the
// version. Another version, such as an update the user picks, is checked against its release's
// manifest instead.
var ClaudeCodeChecksums = map[string]ClaudeCodeChecksum{
	"linux-x64":   {Zst: "00b1b977bcc3f32eb69129f0ac3277aafb1aecbfb87c17c0af53806832ed436a", Binary: "0dc4f4a9a165fc60746d7ae8489712e5fc352f1e7ad4eb22e7141bd0812eb0cf"},
	"linux-arm64": {Zst: "9e0304bfa6890a8badad29f40061f90a2a6fd704d9d47b44efc10ab74184a0ee", Binary: "7b6e484b1989a5a14a4b354709ccc8672518a3ec5b9ccd7981fc6254327fde67"},
}

// Claude's chat adapter. It isn't in the base image either: it brings Anthropic's Agent SDK, which
// is under Anthropic's terms like Claude Code. A computer whose teammate runs Claude Code installs it
// with npm on its first start, with Claude Code, into /usr/local as the image used to
// (KindHarnessUpdate). --omit=optional leaves out the SDK's own copy of the Claude Code binary,
// and --before makes its dependencies resolve the same way every time.
const (
	ClaudeACPPackage = "@agentclientprotocol/claude-agent-acp"
	ClaudeACPVersion = "0.107.3" // its Agent SDK is 0.3.325, made for ClaudeCodeVersion
	ClaudeACPBefore  = "2026-11-17T00:00:00Z"
)

// UpdatableHarnesses are the harnesses KindHarnessUpdate installs. Chats were tested with the
// base image's versions, which a rebase brings back for Codex and OpenCode (docs/harnesses.md).
var UpdatableHarnesses = []string{"claude", "codex", "opencode"}

// OpenCodeRepo is the GitHub repository whose releases OpenCode 2 comes from.
const OpenCodeRepo = "anomalyco/opencode"

// HarnessVersionPattern is a version KindHarnessUpdate installs: an exact npm version, not a
// range or a tag.
var HarnessVersionPattern = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}(-[0-9A-Za-z.]{1,40})?$`)

// Tools is what a sandbox has installed: the harnesses' CLIs and what mise manages.
type Tools struct {
	Harnesses []HarnessVersion `json:"harnesses"`
	// Running are the versions of the harnesses that processes run now: after an update, those
	// that started before it still run the old one. A guest from before v0.57 leaves it out.
	Running []HarnessVersion `json:"running,omitempty"`
	// ClaudeACP is the version of Claude's chat adapter (ClaudeACPPackage), or "" without one.
	ClaudeACP string     `json:"claudeAcp,omitempty"`
	Mise      []MiseTool `json:"mise"`
	// Keeps says that the guest takes HarnessUpdate.Keep and KindHarnessKept. A guest from before
	// v0.57 leaves it out, and would replace a harness without keeping it.
	Keeps bool `json:"keeps,omitempty"`
	// Broken says why the version an update with HarnessUpdate.Keep just installed doesn't run.
	// Only that update's reply has it.
	Broken string `json:"broken,omitempty"`
	// MiseError says why mise didn't list its tools; the harnesses are still listed.
	MiseError string `json:"miseError,omitempty"`
}

// HarnessVersion is the version of a harness's CLI in /usr/local; a harness that isn't
// installed is left out.
type HarnessVersion struct {
	Harness string `json:"harness"`
	Version string `json:"version"`
}

// MiseTool is one version of a tool mise has, as `mise ls` lists it.
type MiseTool struct {
	Name    string `json:"name"`    // "node", "npm:prettier"
	Version string `json:"version"` // "24.11.0"
	// Requested is what a config asks for, when it pins the tool: "24", "latest".
	Requested string `json:"requested,omitempty"`
	// Config is the config file that pins it: /opt/mise/config/config.toml for the
	// template's and `mise use -g`'s, conf.d/studio-kept-tools.toml for those a rebase kept.
	Config    string `json:"config,omitempty"`
	Installed bool   `json:"installed"`
	Active    bool   `json:"active"`
}

// HarnessUpdate is the body of a KindHarnessUpdate stream.
type HarnessUpdate struct {
	Harness string `json:"harness"`
	Version string `json:"version"`
	// Adapter, for Claude on an image without it, also installs Claude's chat adapter
	// (ClaudeACPPackage) when the computer has none. A login VM, which runs no chats, leaves it.
	Adapter bool `json:"adapter,omitempty"`
	// Keep has the guest keep the version it replaces until KindHarnessKept, and run the new one
	// for its version (Tools.Broken).
	Keep bool `json:"keep,omitempty"`
}

// HarnessKept is the body of a KindHarnessKept stream.
type HarnessKept struct {
	Harness string `json:"harness"`
	Restore bool   `json:"restore"` // put the kept version back; else it is deleted
}
