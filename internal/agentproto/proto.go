// Package agentproto defines the wire protocol between Studio and the guest agent.
//
// The guest agent dials the host over vsock and runs a yamux session on that
// connection; either side may open streams. Every stream starts with one JSON
// header line naming the stream kind. What follows depends on the kind:
//
//   - KindHello (guest → host): the guest writes a Hello line, then closes.
//   - KindPTY (host → guest): framed in both directions (see WriteFrame).
//   - KindTCP (host → guest): raw bytes to a guest loopback port.
//   - KindSessions, KindPorts, KindKill, KindDisk, KindFreeMemory, KindTools (host → guest): one
//     JSON reply line.
//   - KindStopPort (host → guest): stops what listens on Header.Port; one StoppedPort line or
//     an Error.
//   - KindHarnessUpdate (host → guest): the host writes a HarnessUpdate line; the guest replies
//     with one Tools line once the harness is installed (see tools.go).
//   - KindHarnessKept (host → guest): the host writes a HarnessKept line; the guest replies like
//     KindHarnessUpdate (see tools.go).
//   - KindClaudeSignOut (host → guest): no request line; the guest replies like KindKill (see
//     claude.go).
//   - KindConfig (host → guest): the host writes a Config line; the guest applies it and
//     replies like KindKill: {} or an Error.
//   - KindHomeFiles, KindHomeDir, KindStartSession, KindTitle (host → guest): the host writes
//     a HomeFiles, HomeDir, StartSession or SessionTitle line; the guest replies like KindKill.
//   - KindCall (guest → host): the guest writes a Call line; the host replies with one
//     CallReply line. Hooks and the MCP tools use it. The host knows the sandbox from the
//     channel, so a Call never names a sandbox, teammate or environment.
//   - KindACP (host → guest): the host writes a StartACP line; after the guest's {} the
//     stream carries an ACP agent's stdin and stdout (see acp.go).
//   - KindRun (host → guest, system VMs): the host writes a RunRequest line; the guest replies
//     with one RunResult line (see run.go).
//   - KindForwards (host → guest) and KindForward (guest → host), browser VMs only: the
//     loopback ports the browser reaches in the sandbox that drives it (see browser.go).
//   - KindMCPInstall, KindMCPLog (host → guest, MCP broker VMs): one request line, one reply
//     line. KindMCP (host → guest, MCP broker VMs): a StartMCP line, then a server process's
//     stdin and stdout as KindACP carries an agent's (see mcp.go).
//   - KindMCPCompanions, KindMCPCompanionRestart, KindMCPCompanionLog (host → guest, MCP broker
//     VMs): one request line, one reply line. KindMCPCompanionWatch: one request line, then a
//     line on each change. KindMCPCompanionTerm: one request line, then frames as KindPTY's
//     (see companion.go).
//   - KindJobStart, KindJobStop, KindJobLog (host → guest): one request line, one reply line.
//     KindJobWatch: one request line, then a line on each change (see jobs.go).
//   - KindTaskLog (host → guest): one request line, one reply line (see tasklog.go).
package agentproto

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// VsockPort is the guest-side vsock port routed to the host agent socket.
const VsockPort = 5000

// Stream kinds.
const (
	KindHello    = "hello"
	KindPTY      = "pty"
	KindTCP      = "tcp"
	KindSessions = "sessions"
	KindPorts    = "ports"
	KindKill     = "kill" // ends the tmux session named in Header.Session
	// KindStopPort stops the programs listening on Header.Port, as closing a preview does.
	KindStopPort = "stop-port"
	KindConfig   = "config"
	// KindHomeFiles writes harness config files into the terminal user's home.
	KindHomeFiles = "home-files"
	// KindHomeDir replaces a directory in the terminal user's home as a whole (a HomeDir
	// line): the copy of memory in ~/memory.
	KindHomeDir = "home-dir"
	// KindStartSession starts a detached tmux session running an agent harness.
	KindStartSession = "start-session"
	// KindCall is a request from the guest to Studio (hooks, memory tools).
	KindCall = "call"
	// KindTitle names the tmux session in Header.Session (a SessionTitle line).
	KindTitle = "title"
)

// Header opens every stream.
type Header struct {
	Kind    string `json:"kind"`
	Session string `json:"session,omitempty"` // KindPTY, KindKill, KindTitle: tmux session name
	Cols    uint16 `json:"cols,omitempty"`
	Rows    uint16 `json:"rows,omitempty"`
	Port    int    `json:"port,omitempty"` // KindTCP, KindForward, KindStopPort: loopback port
}

// Config is what a sandbox gets from its environment. The host sends it whenever the guest
// connects and whenever it changes.
type Config struct {
	CA  string            `json:"ca"`  // PEM certificate of the environment's CA, to trust
	Env map[string]string `json:"env"` // secret names and their placeholders, for new shells
	// Shell is the shell new terminals start, "bash" or "zsh"; empty means bash. A guest
	// without zsh starts bash.
	Shell string `json:"shell,omitempty"`
	// System are files the guest writes as root outside the home: the harnesses' managed MCP
	// config (docs/mcp.md). Only the paths in SystemPaths are written, and a file Studio wrote
	// before that is missing here is removed. An older guest ignores the field.
	System []SystemFile `json:"system,omitempty"`
}

// SystemFile is a file the guest writes as root, mode 0644, atomically.
type SystemFile struct {
	Path    string `json:"path"` // absolute, one of SystemPaths
	Content string `json:"content"`
	// Default leaves a file alone that Studio didn't write, as a template's own.
	Default bool `json:"default,omitempty"`
}

// SystemPaths are the only paths a SystemFile may name: the harnesses' system-wide config,
// which ranks above the agent user's own.
var SystemPaths = []string{
	"/etc/claude-code/managed-settings.json",
	"/etc/codex/config.toml",
	"/etc/codex/requirements.toml",
	"/etc/opencode/opencode.json",
}

// Hello is sent by the guest when its session starts.
type Hello struct {
	Version  string `json:"version"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname"`
}

// Session describes a tmux session in the guest.
type Session struct {
	Name     string `json:"name"`
	Attached int    `json:"attached"`
	Windows  int    `json:"windows"`
	Created  int64  `json:"created"` // unix seconds
	// Harness is set for agent sessions started with KindStartSession.
	Harness string `json:"harness,omitempty" doc:"The agent harness running in the session; empty for plain terminals"`
	// Chat is set for a chat opened in the terminal.
	Chat string `json:"chat,omitempty" doc:"The chat this session continues, when a chat was opened in the terminal"`
	// Activity is when the session's window last printed; guests before it send none.
	Activity int64 `json:"activity,omitempty" doc:"Unix seconds of the session window's latest output"`
	// The rest describe the active pane of the session's window; guests before v0.8.1 send none.
	Command string `json:"command,omitempty" doc:"The program in the foreground of the session's pane as tmux names it, such as bash, npm or opencode"`
	// Foreground is empty while the pane's shell waits at its prompt.
	Foreground []string `json:"foreground,omitempty" doc:"The command line of the program in the foreground, when it isn't a shell at its prompt"`
	Started    int64    `json:"started,omitempty" doc:"Unix seconds when the foreground program started"`
	Path       string   `json:"path,omitempty" doc:"The pane's working directory"`
	Title      string   `json:"title,omitempty" doc:"The name the user gave the session"`
	// PaneTitle is what the program in the pane, or its shell, set as the terminal's title:
	// Claude Code keeps its conversation's title there.
	PaneTitle string `json:"paneTitle,omitempty" doc:"The title the program in the session set for its terminal"`
	// Clock is the guest's time of the reply. Studio moves the times into its own clock
	// (InHostClock) and clears it.
	Clock int64 `json:"clock,omitempty" doc:"Unset in Studio's answers"`
	// GuestCreated and GuestStarted are Created and Started as the guest's clock gave them,
	// which InHostClock keeps: they never move for one session or program, while the shift
	// into Studio's clock, whole seconds read on two clocks, changes by one now and then.
	GuestCreated int64 `json:"-"`
	GuestStarted int64 `json:"-"`
}

// InHostClock moves the session's times from the guest's clock into the host's, which reads
// now: a guest's clock can be off, after the host slept for one. GuestCreated and
// GuestStarted keep the guest's.
func (s Session) InHostClock(now int64) Session {
	s.GuestCreated, s.GuestStarted = s.Created, s.Started
	if s.Clock == 0 { // a guest before Clock
		return s
	}
	d := now - s.Clock
	if s.Created > 0 {
		s.Created += d
	}
	if s.Activity > 0 {
		s.Activity += d
	}
	if s.Started > 0 {
		s.Started += d
	}
	s.Clock = 0
	return s
}

// SessionTitle is the body of a KindTitle stream. An empty Title removes the name.
type SessionTitle struct {
	Title string `json:"title"`
}

// MaxTitle is the longest session title, in characters.
const MaxTitle = 40

// CheckTitle reports why title can't name a session. tmux would read a trailing ";" as a
// command separator, and the guest's session list separates fields with "|".
func CheckTitle(title string) error {
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > MaxTitle {
		return fmt.Errorf("a terminal's name has at most %d characters", MaxTitle)
	}
	if strings.ContainsFunc(title, unicode.IsControl) || strings.Contains(title, "|") || strings.HasSuffix(title, ";") {
		return errors.New("a terminal's name can't contain control characters or |, or end in ;")
	}
	return nil
}

// HarnessOption is the tmux user option that marks a session as an agent session.
const HarnessOption = "@studio_harness"

// TitleOption is the tmux user option that holds the name the user gave a session.
const TitleOption = "@studio_title"

// ChatOption is the tmux user option that marks the session of a chat opened in the
// terminal (docs/design/chat-mode.md section 4).
const ChatOption = "@studio_chat"

// Limits of a HomeFiles request.
const (
	MaxHomeFiles     = 16
	MaxHomeFileBytes = 256 << 10
	MaxHomeFilesLine = 4 << 20 // the JSON line, escapes included
	// MaxKeysFileBytes caps a file Keys are merged into: harnesses keep history in such
	// files, so they can be larger than the files Studio writes whole.
	MaxKeysFileBytes = 8 << 20
)

// The markers around a managed block. A HomeFile with Block set replaces the text from
// BlockBegin to BlockEnd in the existing file and keeps everything else.
const (
	BlockBegin = "<!-- sandbox-studio:begin -->"
	BlockEnd   = "<!-- sandbox-studio:end -->"
)

// HomeFile is a file written into the terminal user's home, owned by that user. The write
// is atomic: a temporary file renamed over the target.
type HomeFile struct {
	Path    string `json:"path"` // relative to the home directory, slash-separated
	Content string `json:"content"`
	Mode    uint32 `json:"mode"` // permission bits, at most 0o755
	// Block marks Content as a managed block: it starts with BlockBegin and ends with
	// BlockEnd, and replaces only the existing block of the file (or is prepended). A block
	// with nothing between its markers removes the file's block, and writes no file where
	// there is none.
	Block bool `json:"block,omitempty"`
	// Comment, with Block, comes before each marker, for a file whose syntax has no HTML
	// comments: "# " for an INI or shell file. A guest older than the host would refuse
	// such a block, so the host sends it only to a guest of its own version (or empty, alone,
	// with EmptyElsewhere).
	Comment string `json:"comment,omitempty"`
	// Keys marks Content as a JSON object to merge into the file's JSON object: objects
	// are merged key by key, any other value replaces the file's, and keys Content doesn't
	// name are kept. It is for files the harness owns and Studio only sets a few keys in.
	// A guest older than the host would ignore it and replace the file, so the host sends
	// such files only to a guest of its own version (agentchan.Hub.WriteHomeFiles).
	Keys bool `json:"keys,omitempty"`
	// Defaults, with Keys, is a JSON object of keys set only where the file has none yet:
	// a starting value the harness's user may change, which Studio doesn't set back.
	Defaults string `json:"defaults,omitempty"`
	// EmptyElsewhere, with Block, has a guest of another version than the host get the block
	// empty (agentchan.Hub.WriteHomeFiles): that takes out what an earlier version wrote
	// there, and sets up nothing its agent may not know. It stays on the host.
	EmptyElsewhere bool `json:"-"`
}

// HomeDir is the body of a KindHomeDir stream: Dir, one name in the home, becomes a directory
// holding exactly Files, whose paths are relative to it. The guest writes them to a new
// directory beside it and swaps that in, so a reader never sees half of it, and files Files
// no longer has are gone.
type HomeDir struct {
	Dir   string     `json:"dir"`
	Files []HomeFile `json:"files"`
}

// ErrGuestOutdated is a request that a guest of another version may not know, such as
// KindHomeDir; the host falls back to what that guest knows.
var ErrGuestOutdated = errors.New("the sandbox's agent is from another Studio version")

// NoSpace reports whether err, which came from the guest as text, says that a disk there is full.
func NoSpace(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no space left on device")
}

// Limits of a HomeDir request.
const (
	MaxHomeDirFiles = 4000
	MaxHomeDirBytes = 4 << 20 // all files together
	MaxHomeDirLine  = 6 << 20 // the JSON line, escapes included
)

// HomeFiles is the body of a KindHomeFiles stream.
type HomeFiles struct {
	Files []HomeFile `json:"files"`
}

// StartSession is the body of a KindStartSession stream: a detached tmux session named
// Name, in the workspace, running Command through a login shell with Env added. With Harness
// it's an agent session; without, a plain terminal.
type StartSession struct {
	Name    string            `json:"name"`
	Harness string            `json:"harness"`
	Command []string          `json:"command"`
	Env     map[string]string `json:"env"`
	// Chat tags the session with ChatOption.
	Chat string `json:"chat,omitempty"`
}

// Call methods. MethodHook carries a harness.HookEvent; the memory and task methods carry
// their tool arguments.
const (
	MethodHook         = "hook"
	MethodMemorySearch = "memory_search"
	MethodMemoryGet    = "memory_get"
	MethodRemember     = "remember"
	MethodShare        = "share"
	MethodCorrect      = "correct"
	MethodForget       = "forget"
	MethodMemoryPage   = "memory_page"
	// MethodGitPushStatus and MethodGitPullRequestStatus are the git tools (docs/git-review.md).
	MethodGitPushStatus        = "git_push_status"
	MethodGitPullRequestStatus = "git_pull_request_status"
	// MethodGitPullRequestCreate proposes the pull request of a pushed branch, which the user
	// approves before Studio opens it.
	MethodGitPullRequestCreate = "git_pull_request_create"
	// MethodGitRepositories and MethodGitPullRequestList list the forges' repositories and a
	// repository's pull requests; MethodGitPullRequestRead, MethodGitPullRequestReview and
	// MethodGitReviewStatus read a pull request on a forge and draft a review of it, which the
	// user approves before Studio posts it (docs/git-review.md#pull-request-reviews).
	MethodGitRepositories      = "git_repositories"
	MethodGitPullRequestList   = "git_pull_request_list"
	MethodGitPullRequestRead   = "git_pull_request_read"
	MethodGitPullRequestReview = "git_pull_request_review"
	MethodGitReviewStatus      = "git_pull_request_review_status"
	// MethodGitPullRequestChecks reads the CI checks of a pull request's head commit
	// (docs/git-review.md#ci-checks).
	MethodGitPullRequestChecks = "git_pull_request_checks"
	// MethodGitPullRequestComment comments on a pull request's conversation, which the user
	// approves before Studio posts it (docs/git-review.md#conversation-comments).
	MethodGitPullRequestComment = "git_pull_request_comment"
	// MethodGitPullRequestResolve asks to resolve review threads of a pull request, which the
	// user approves first.
	MethodGitPullRequestResolve = "git_pull_request_resolve"
	// MethodGitPullRequestMerge asks to merge a pull request, which the user approves first
	// (docs/git-review.md#merging).
	MethodGitPullRequestMerge = "git_pull_request_merge"
	// MethodGitCredential is git's credential helper in the sandbox asking about a host. It
	// is no MCP tool, and Studio answers it with a hint, never a credential.
	MethodGitCredential = "git_credential"
	// MethodGitSign is git's signing program in the sandbox (`studio-agent -Y sign`) asking
	// Studio to sign a commit or tag with the user's SSH key (docs/git-review.md#commit-signing).
	// It is no MCP tool.
	MethodGitSign = "git_sign"
	// MethodCredential is a tool's credential helper in the sandbox (`studio-agent
	// credential`) asking for a short-lived credential made from a secret with a kind
	// (docs/network.md#credentials). It is no MCP tool.
	MethodCredential = "credential"

	MethodTasksList        = "tasks_list"
	MethodTaskCreate       = "task_create"
	MethodTaskUpdateStatus = "task_update_status"
	MethodTaskAddNote      = "task_add_note"
	// MethodTaskSchedule proposes a schedule for one of the agent's tasks, which the user
	// approves first (docs/design/scheduled-tasks.md#schedules-agents-propose).
	MethodTaskSchedule = "task_schedule"
	// MethodRemind adds, replaces, cancels or lists the reminders of the agent's chat
	// (docs/design/scheduled-tasks.md#reminders).
	MethodRemind = "remind"
	// MethodNextStep sets the next step of the agent's chat: a turn Studio starts once the running
	// one ends, or proposes to the user (docs/teammates.md#on-its-own).
	MethodNextStep = "next_step"

	// MethodChatsList and MethodChatRead show an agent its teammate's other chats: what they
	// work on, and what they said (docs/agent-cli.md#other-chats).
	MethodChatsList = "chats_list"
	MethodChatRead  = "chat_read"
	// MethodAskTeammate asks another teammate a question, or lists whom it may ask
	// (internal/peers).
	MethodAskTeammate = "ask_teammate"

	// MethodSandboxInfo is the sandbox describing itself: its ports and its network policy.
	MethodSandboxInfo = "sandbox_info"
	// MethodApprovalStatus is what became of one of the sandbox's approvals, by its ID.
	MethodApprovalStatus = "approval_status"
	// MethodReportIssue offers the user a report, for Studio's developers, of something in
	// Studio or the sandbox that confused or misled the agent (docs/reports.md).
	MethodReportIssue = "report_issue"
	// MethodSoulPropose proposes a new soul for the sandbox's teammate, which the user reviews
	// before Studio saves it (docs/teammates.md#soul-changes).
	MethodSoulPropose = "soul_propose"
	// MethodRequestMCP asks the user to give the sandbox an MCP server Studio owns, which they
	// set up in Studio's UI (docs/mcp.md#asking-for-a-server).
	MethodRequestMCP = "request_mcp"

	// MethodForgeSync fetches ~/forge again now (docs/agent-cli.md#forge). It is no MCP tool:
	// only `studio forge sync` makes it.
	MethodForgeSync = "forge_sync"

	// MethodStudioLint checks changes to the teammate's Studio repository with the checks a
	// push to it gets, and answers with the same lines (docs/design/studio-repository.md). It
	// is no MCP tool: `studio lint` and the clone's pre-push hook make it.
	MethodStudioLint = "studio_lint"

	// MethodMCPServers, MethodMCPTools and MethodMCPCall are `studio mcp`: the MCP servers
	// Studio gives the computer, a server's tools, and one call of a tool through Studio's
	// limits and gate (docs/agent-cli.md#mcp-servers). They are no MCP tools.
	MethodMCPServers = "mcp_servers"
	MethodMCPTools   = "mcp_tools"
	MethodMCPCall    = "mcp_call"
	// MethodMCPPut copies a file of the computer to a local server's VM, for its tools.
	MethodMCPPut = "mcp_put"

	// MethodMCPWatch starts a watch, which Studio runs on the host: it calls a read tool every
	// so often until its answer changes or a jq condition holds (docs/agent-cli.md#watches).
	// MethodMCPWatchStatus says how one stands, and waits for it to end; MethodMCPWatches lists
	// the computer's; MethodMCPWatchStop stops one.
	MethodMCPWatch       = "mcp_watch"
	MethodMCPWatchStatus = "mcp_watch_status"
	MethodMCPWatches     = "mcp_watches"
	MethodMCPWatchStop   = "mcp_watch_stop"

	// MethodMCPSearch, MethodMCPInspect and MethodMCPPropose help the user set up an MCP
	// server (docs/mcp.md#letting-an-agent-set-it-up): the Add dialog's search, what its form
	// would show of a result, and a setup proposed on a card. They are no MCP tools.
	MethodMCPSearch  = "mcp_search"
	MethodMCPInspect = "mcp_inspect"
	MethodMCPPropose = "mcp_propose"
)

// GitHost is the host of Studio's git remote in the sandbox:
// https://git.studio.internal/<forge>/<repository>.git (docs/git-review.md).
const GitHost = "git.studio.internal"

// The Studio repository (docs/design/studio-repository.md): a teammate's own repository at
// https://git.studio.internal/studio/teammate.git, cloned at ~/studio.
const (
	StudioForge  = "studio"
	StudioRepo   = "teammate"
	StudioRemote = "https://" + GitHost + "/" + StudioForge + "/" + StudioRepo + ".git"
	StudioDir    = "studio"
	MaxLintBytes = 640 << 10 // file contents in one lint call, so it stays within MaxCallLine
	MaxLintFiles = 2000
)

// LintRequest is MethodStudioLint's: what changed against Base, a commit of the repository.
type LintRequest struct {
	// Base is the commit the changes are against; Studio has it when it is a commit of the
	// repository's branches, such as origin/main.
	Base string `json:"base"`
	// Branch is the branch the changes go to, which decides whether gated files may change.
	Branch string     `json:"branch"`
	Files  []LintFile `json:"files"`
}

// LintFile is one changed file. Content is the new contents of a text file that fit in the
// call; a file without them is checked by its path and size only (Unread).
type LintFile struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted,omitempty"`
	Content string `json:"content,omitempty"`
	Size    int64  `json:"size"`
	Unread  bool   `json:"unread,omitempty"`
}

// LintReply is Studio's answer: the lines a push would print, and their counts.
type LintReply struct {
	Lines    []string `json:"lines"`
	Errors   int      `json:"errors"`
	Warnings int      `json:"warnings"`
	Files    int      `json:"files"`
}

// GitChatHeader names the chat whose agent's git talks to GitHost. The guest agent has each
// chat's git send it (GitChatConfig), so that Studio tells which chat a push came from.
const GitChatHeader = "X-Studio-Chat"

// ChatEnv names the chat of a chat's agent in its environment, for the Studio repository's
// Chat: trailer (the clone's prepare-commit-msg hook) and its wip/<chat> branch.
const ChatEnv = "STUDIO_CHAT"

// GitChatConfig is the GIT_CONFIG_PARAMETERS the guest agent gives chat's agent: git sends
// GitChatHeader to GitHost alone. The variable, unlike GIT_CONFIG_KEY_<n>, has no KEY in its
// name, which Codex strips from its tools' environment.
func GitChatConfig(chat string) string {
	return "'http.https://" + GitHost + "/.extraheader=" + GitChatHeader + ": " + chat + "'"
}

// ParseGitRemote reads a remote's URL through GitHost, https://git.studio.internal/<forge>/<path>.git,
// into its forge and repository path.
func ParseGitRemote(raw string) (forge, repo string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() != GitHost {
		return "", "", false
	}
	forge, repo, ok = strings.Cut(strings.Trim(u.Path, "/"), "/")
	repo = strings.TrimSuffix(repo, ".git")
	if !ok || forge == "" || !strings.Contains(repo, "/") {
		return "", "", false
	}
	return forge, repo, true
}

// GitRemotes reads what `git remote -v` prints and keeps the remotes through GitHost, origin
// first. git prints the URLs it connects to, with the user's url.<base>.insteadOf, so a
// repository cloned by its address on its forge counts.
func GitRemotes(out string) []GitRemote {
	var remotes []GitRemote
	for line := range strings.Lines(out) {
		name, raw, _ := strings.Cut(strings.TrimSpace(line), "\t")
		raw, _, fetch := strings.Cut(raw, " (fetch)")
		forge, repo, ok := ParseGitRemote(raw)
		if !fetch || !ok {
			continue
		}
		r := GitRemote{Name: name, Forge: forge, Repository: repo}
		if name == "origin" {
			remotes = append([]GitRemote{r}, remotes...)
		} else {
			remotes = append(remotes, r)
		}
	}
	return remotes
}

// TaskMethodPrefix starts every task method, as BrowserMethodPrefix does for browser ones.
const TaskMethodPrefix = "task"

// MaxCallLine bounds a Call or CallReply line, escapes included.
const MaxCallLine = 1 << 20

// CallSocket is where the guest agent accepts calls from processes in the guest (the
// `studio-agent hook` and `studio-agent mcp` commands) and forwards them to Studio.
const CallSocket = "/run/studio-agent/call.sock"

// Call is the body of a KindCall stream.
type Call struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
	// Chat is the chat whose agent made the call, as the guest agent told it from the
	// caller's process (guest.callerChat); "" when no chat's agent did, or the guest agent
	// predates it. Only the guest agent sets it: a caller's own is replaced.
	Chat string `json:"chat,omitempty"`
	// MCP is the MCP server process that made the call in a broker VM, as "server/computer";
	// set as Chat is, from the caller's process.
	MCP string `json:"mcp,omitempty"`
}

// CallReply answers a Call: a result or an error.
type CallReply struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Port is a TCP port listening in the guest.
type Port struct {
	Port int `json:"port"`
	// Name is what the agent calls what runs there (PortNames), text to show and nothing more.
	Name string `json:"name,omitempty"`
}

// StoppedPort is what KindStopPort stopped: the names of the programs that listened.
type StoppedPort struct {
	Programs []string `json:"programs"`
}

// Error is the reply when a request fails.
type Error struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// CodeHarness marks a KindStartSession error about the harness itself: it is not installed
// or exits right away. The message is meant for the user.
const CodeHarness = "harness"

// WriteJSONLine writes v as one line of JSON.
func WriteJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// ReadJSONLine reads one line of JSON into v.
func ReadJSONLine(r *bufio.Reader, v any) error {
	line, err := r.ReadBytes('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, v)
}

// ErrLineTooLong is returned by ReadJSONLineLimit for a line over its limit.
var ErrLineTooLong = errors.New("JSON line too long")

// ReadJSONLineLimit reads one line of JSON of at most max bytes into v. A longer line is
// read to its end and dropped, so the next call starts at the next line.
func ReadJSONLineLimit(r *bufio.Reader, v any, max int) error {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(line)+len(chunk) > max {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			return ErrLineTooLong
		}
		line = append(line, chunk...)
		if err == nil {
			break
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
	return json.Unmarshal(line, v)
}

// PTY frame types.
const (
	FrameData   byte = 0
	FrameResize byte = 1
	FrameExit   byte = 2 // guest → host: the shell exited; payload is the exit code as text
)

// MaxFrame bounds a single frame payload.
const MaxFrame = 1 << 20

// Resize is the payload of a FrameResize frame.
type Resize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// WriteFrame writes [type u8][length u32 BE][payload].
func WriteFrame(w io.Writer, typ byte, payload []byte) error {
	if len(payload) > MaxFrame {
		return fmt.Errorf("frame too large: %d bytes", len(payload))
	}
	hdr := make([]byte, 5, 5+len(payload))
	hdr[0] = typ
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	_, err := w.Write(append(hdr, payload...))
	return err
}

// ReadFrame reads one frame written by WriteFrame.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > MaxFrame {
		return 0, nil, errors.New("frame too large")
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return hdr[0], payload, nil
}
