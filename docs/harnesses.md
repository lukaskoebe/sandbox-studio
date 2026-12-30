# Harnesses and agent sessions

An agent session is a teammate's harness TUI in a named tmux session in one of its sandboxes
(teammates and providers: [teammates](teammates.md)). Code: `internal/harness` (adapters), `internal/api/sessions.go` (API),
`internal/guest/homefiles.go` and `sessions.go` (guest side).

## Starting a session

`POST /api/environments/{env}/sandboxes/{id}/sessions` refuses with 409 when:

- the sandbox has no owner teammate,
- the teammate's provider needs a sign-in: `login_required`, or `expired` for a ChatGPT login
  that lapsed ([subscription logins](teammates.md#subscription-logins)),
- the provider's key isn't bound to its host (the vendor host, or the base URL's host for
  `openai_compatible`): the gateway swaps the placeholder only on bound hosts,
- the sandbox isn't running.

Then Studio:

1. Renders the harness's files and the git identity.
2. Writes them through the guest agent (`home-files` stream).
   - Owner: the agent user. Paths are relative to `/home/agent`.
   - Resolution: openat2 with `RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS`.
   - Atomic: each file goes to a temporary file that is renamed over the target.
   - Limits: at most 16 files of 256 KiB each.
3. Starts the TUI (`start-session` stream).
   - Runs as `tmux new-session -d` in `/workspace`, through a login shell.
   - The provider's variable is set to the placeholder after the profile has run.
   - The session is named after the harness (`claude`, `claude-2`, …) and tagged with the
     tmux option `@studio_harness`.
   - The harness must be on the login shell's `PATH`. If it isn't (an image built before
     the harnesses were added), the start fails with 409 and says to rebuild the base image
     and create a new sandbox.
   - The pane is kept with `remain-on-exit` for the first 1.5 s. A harness that exits in
     that time fails the start with 409, its exit status and its last output lines (at most
     600 characters, without the command line); its session is removed. After that the
     option goes back to the default, so a harness that exits later ends its session.

`GET .../sessions` lists the tagged tmux sessions. `DELETE .../sessions/{name}` ends one.
Sessions are terminals too, so the sandbox workspace opens them as terminal tabs.

**No file and no environment variable contains a real key.** The adapters get the
placeholder and never see the secret. Config files name only the variable (`{env:VAR}`,
`env_key`); the session gets `VAR=<placeholder>`. The golden tests in
`internal/harness/testdata` and `TestSessionStart` check this.

## Files

Files marked "managed" are rewritten on every session start, and whenever the sandbox's guest
connects or its environment's secrets or teammates change, so edits made in the sandbox are
lost. Writing them on connect sets the harness up in a plain terminal too: `opencode` or
`claude` started by hand finds the owner's config, and new shells get the provider's
placeholder variable (`sandboxes.Manager.SetHarnessConfig`). A teammate that can't run yet,
without a provider or a sign-in, gets no config, only the instructions below. What the teammate
[also runs on](teammates.md#also-runs-on) has its files written with them, without its variable, so
a chat's running agent gets a change there too. Every other harness gets the instructions alone
(`harness.HandStarted`): a `codex` typed where the teammate runs on Claude Code would otherwise know
nothing of `/workspace`, git review or `studio`. It has no Studio tools and no memory hooks, so its
copy points at the `studio` commands. The instructions files hold a managed block between
`<!-- sandbox-studio:begin -->` and `<!-- sandbox-studio:end -->`: Studio replaces only the
block, or puts it first, and keeps text outside it. The block has the teammate's name,
role and soul, says where it works (this sandbox, the names of its other sandboxes, and that
files, unpushed commits, tools, images and servers stay in the sandbox that made them; a
session can't reach or switch to another, so missing work goes through git or the user),
describes the machine (sudo and Docker; Docker's own disk at `/var/lib/docker`, where its
data-root stays, and how to free it when full, asking before removing volumes; tools through
`mise use`; a held connection waits up
to a minute for the user, and a 403 with `X-Sandbox-Studio: refused` is the policy; servers
are reached through Studio's Previews, not localhost; `git push` goes to [git
review](git-review.md)) and points to the memory and task tools and to the `studio` commands
that MCP doesn't list: pull requests and pushes (`studio pr`, `studio git`), `studio remind`
and `studio soul propose` ([agent command](agent-cli.md)), and `studio mcp search`, `inspect`
and `propose`, which help the user set up an MCP server, with the rule never to ask the user to
paste a key or token into the chat ([mcp.md](mcp.md#letting-an-agent-set-it-up)). When to use a memory or task tool is
said here only; the tools' descriptions say what they do. Under "Your soul", after the
soul or a line that there is none yet, it says how to propose a new one for the user to review
([soul changes](teammates.md#soul-changes)). It says plainly that servers, listeners and long
commands go to `studio job`, never the harness's background commands, which die with the agent.
A teammate with a Studio repository gets a section "Your Studio repository": `~/studio` is its
own place, `/workspace` the project's checkout, read `~/studio/README.md` at the start of new
work, where lasting work, one-off results and task notes go, and what pushing does; one without
hears nothing of `~/studio`. Its session-start hook also points at the README every session
(`agentcall.studioReadme`). `TestInstructionsStayShort` caps the block at
8150 bytes without a soul, 1200 more with the repository's section (its comment says what each
raise was for): what changes per sandbox belongs behind a tool. Files the harness owns, like Claude Code's `~/.claude.json`, get
only a few keys merged in; the rest of the file is kept. A guest agent older than Studio
gets no such file, since it would replace the whole file.

The soul reaches the agent only through this block, never through the session-start
hook: the harness reads its instructions file in every session, including resumed ones and
those whose hook didn't fire, so the soul is there exactly once. A soul edited in Studio
takes effect with the next session start, which rewrites the block.

| | OpenCode | Claude Code | Codex |
|---|---|---|---|
| Config (managed) | `~/.config/opencode/opencode.json`; `service.json` there turns the background service off | `~/.claude/settings.json` | `~/.codex/config.toml` |
| Instructions (block) | `~/.config/opencode/AGENTS.md` | `~/.claude/CLAUDE.md` | `~/.codex/AGENTS.md` |
| Provider | `provider.anthropic`/`openai` with `apiKey: "{env:VAR}"`; compatible: provider `studio` via `@ai-sdk/openai-compatible` with `baseURL` | key from `ANTHROPIC_API_KEY` | `[model_providers.studio]` with `base_url`, `env_key`, `wire_api = "responses"` |
| Model | `model = "<provider>/<model>"` | `model` | `model` |
| Auto-approve | `"permission": "allow"` | `permissions.defaultMode = "bypassPermissions"`, `skipDangerousModePermissionPrompt`, `/workspace` trusted in `~/.claude.json` | `approval_policy = "never"`, `sandbox_mode = "danger-full-access"`, `/workspace` trusted |
| Updates off | `"autoupdate": false` | `env.DISABLE_AUTOUPDATER = "1"` | `check_for_update_on_startup = false` |
| Env | `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` | `ANTHROPIC_API_KEY` | `OPENAI_API_KEY` |
| Hooks | plugin `~/.config/opencode/plugins/studio-memory.js` | `hooks` in settings.json | `~/.codex/hooks.json` |
| MCP | `"mcp": {"studio": {"type": "local", "codemode": false, …}}` | `~/.claude/studio-mcp.json` | `[mcp_servers.studio]` |
| Studio's MCP servers (system) | `/etc/opencode/opencode.json`: `mcp` entries and `policies` | `/etc/claude-code/managed-settings.json` | `/etc/codex/config.toml` and `requirements.toml` |
| TUI | `opencode` | `claude --mcp-config ~/.claude/studio-mcp.json` | `codex --dangerously-bypass-hook-trust -c approval_policy="never" -c sandbox_mode="danger-full-access"` |
| TUI for a chat | `opencode --session <id>` | `claude --resume <id> --mcp-config …` | `codex resume <id> --dangerously-bypass-hook-trust -c approval_policy="never" -c sandbox_mode="danger-full-access"` |
| State dirs | `~/.local/share/opencode`, `~/.local/state/opencode` | `~/.claude` (plus `~/.claude.json`) | `~/.codex` |

A computer that has [MCP servers Studio owns](mcp.md#in-the-harnesses) also gets system files
under `/etc`, which the agent user can't change. They name the servers and lock each harness's
MCP list to them and Studio's own `studio` server.

Auto-approve is safe here because the VM is the sandbox and the gateway's policy governs
the network. Every harness also gets the git identity in `~/.config/git/config` (managed),
with no credentials: the teammate's, or the host user's when the teammate uses it
([teammates](teammates.md#teammates)). Git reads `~/.gitconfig` after that file, so a user's `~/.gitconfig`
still wins.

Codex needs an OpenAI-compatible endpoint that speaks the Responses API, its only
`wire_api`. OpenCode works with Chat Completions endpoints.

OpenCode's config keeps the 1.x key names. OpenCode 2 reads them as their 2.x forms
([normalize.ts](https://github.com/anomalyco/opencode/blob/v2.4.5/packages/core/src/config/normalize.ts)):
`permission` becomes an allow-all `permissions` rule, `autoupdate` becomes `update: "disable"`,
`snapshot` becomes `snapshots`, `mcp.studio` becomes `mcp.servers.studio`, and a provider's
`npm` and `options` become its `package` and `settings`. OpenCode 1.18.35, in computers still
on an older base image, reads the same file and ignores `codemode`. `codemode: false` keeps
Studio's MCP tools as tools of their own (`studio_<tool>`, as in 1.x); otherwise OpenCode 2
offers them only inside its Code Mode tool, `execute`. `service.json` holds
`{"disabled": true}`, so the TUI runs its own server instead of starting
`opencode serve --service`. That service would outlive the terminal and listen on
127.0.0.1:49374, where Studio would list it among the computer's ports.

## Hooks

Every hook runs `/opt/studio/bin/studio-agent hook <event> --harness <h>` (docs/memory.md).
Memory uses them, and so do the [host sleep notes](#host-sleep-notes).

- Claude Code and Codex: one matcher-less group each for `SessionStart`,
  `UserPromptSubmit`, `PreCompact`, `Stop` and `SessionEnd`, with timeouts of 15, 10, 15, 15
  and 3 seconds. They read `session_id`, `transcript_path`, `cwd`, `source` and `prompt`
  and answer `hookSpecificOutput.additionalContext` for session start and prompts.
- The tool events: `PostToolUse` (`tool-end`) for both, and `PostToolUseFailure`
  (`tool-error`) for Claude Code, which sends a failed call (a Bash timeout too) only there.
  Their timeout is 5 seconds; studio-agent answers within 2. They read `session_id` and
  `duration_ms` (Claude Code only; Codex 0.162.1 sends no duration), take up to 16 MiB of
  stdin because the payload holds the tool's output, send Studio nothing else, and answer
  `additionalContext`, which both put next to the tool's result.
- Codex's hooks are in the home, not the system layer. Codex runs such hooks only once they
  are trusted, also in `codex exec` and the app-server behind codex-acp, where untrusted hooks
  are skipped silently. So `config.toml` gets a `[hooks.state]` entry per hook with the
  `trusted_hash` Codex computes for it. The TUI also starts with
  `--dangerously-bypass-hook-trust`, as a fallback if the hash ever changes. The
  `post_tool_use` hash was checked against the `currentHash` that Codex 0.162.1's
  app-server reports in `hooks/list` (2026-12-05).
- **Codex's own sandbox is off.** With it on, a command reaches neither the network nor Unix sockets:
  `git push` fails with "Could not resolve host: git.studio.internal" and `studio` with "connect:
  operation not permitted". Three places turn it off, checked with 0.162.1 and 0.180.0 (2026-12-29):
  `~/.codex/config.toml`; the flags of Studio's terminals, as a repository's own
  `.codex/config.toml` ranks above the home's (chats set it per turn); and `/etc/codex/config.toml`
  for a `codex` started by hand where the teammate runs on something else. A template's own
  `/etc/codex/config.toml` stays. A session keeps the sandbox it began with when it is resumed,
  whatever the files say, so the login shell's `codex` is a function that adds
  `--dangerously-bypass-approvals-and-sandbox` (`codexByHand` in `internal/guest/config.go`), unless
  the command says something about its sandbox, approvals or profile. `-c sandbox_mode=…` isn't
  enough there: such a run refuses a session that Codex's background server still holds.
- `PreToolUse` (`tool-start`) is there only while Studio replaces [em dashes](#em-dashes).
- Codex's app-server also runs a short titling thread per chat. Its hooks come with
  `transcript_path` null and Codex's own title prompt, so studio-agent answers them neutrally.
- OpenCode's plugin default-exports `sandbox-studio.memory` with OpenCode 2's `setup(ctx)`
  entrypoint ([promise plugin API](https://github.com/anomalyco/opencode/blob/v2.4.5/packages/plugin/src/promise/index.ts)),
  which 2.4.5 calls. It also keeps the V1 `server()` one, which OpenCode 1.18.35 calls in
  computers on an older base image; OpenCode 2 never calls it. V2 uses the `prompt`, `context`
  and `compaction` session hooks plus an abortable event subscription. The memory pack goes
  into the system prompt and stays the same for the session, so the prompt cache holds; a
  prompt's recall goes into the prompt's `metadata`, which `context` adds to that message on
  every request (1.x: a synthetic text part that `chat.message` adds to the user's message;
  [memory.md](memory.md#in-agent-sessions)). Turn-end extraction
  reads `ctx.session.context`, the
  [session messages](https://github.com/anomalyco/opencode/blob/v2.4.5/packages/schema/src/session-message.ts)
  the model sees: user text and assistant text content. That is only what follows a
  compaction, so the guest starts the shorter transcript from the beginning again.
  Compaction reads the model messages. Both send bounded transcript text. Context also
  resumes a session after a plugin reload, including tool-driven continuations. Hook
  registration failures fail plugin setup; runtime memory-hook failures stay fail-open. The
  plugin resolves the session's directory and reads no OpenCode files. Events follow the
  [v2.4.5 session events](https://github.com/anomalyco/opencode/blob/v2.4.5/packages/schema/src/session-event.ts),
  with their payload in `data`:
  - `session.created` starts a session;
  - a turn ends in `session.execution.succeeded`, `failed` or `interrupted`, which send
    `stop` (OpenCode 2 has no `session.idle`);
  - `session.compaction.ended` refreshes the session start, with source `compact`;
  - `session.moved` refreshes the cached directory (`location.directory`) and the session
    context;
  - `session.deleted` clears the caches.
- OpenCode 2's tool events come from `ctx.tool.hook`.
  - `execute.before` notes when a call began, by its `id`.
  - `execute.after` sends `tool-end`, or `tool-error` for a call that failed, with its
    duration. It runs for failed calls too.
  - Studio's note goes after the result's content as a text part. OpenCode builds that
    content from `output` when it has none
    ([tool runtime](https://github.com/anomalyco/opencode/blob/v2.4.5/packages/core/src/tool/runtime.ts)).
    For a failed call, the note goes after the error's message.
  - Calls a Code Mode script makes (`codemode`) are skipped; the script's own `execute` call
    carries the note.
  - Neither callback throws, since a rejection would fail the call or the turn.
  - OpenCode 1.x's V1 plugin is different. `tool.execute.after` misses a call that threw, so
    the `message.part.updated` error part sends `tool-error`, and that note goes into the
    next model request's system prompt.
- Hook fixtures: `internal/harness/testdata/hooks/<harness>/<event>.json` hold one payload
  per harness and hook event, recorded from the pinned versions in spike S7 (2026-10-17).
  Claude Code's `tool-end` and `tool-error` were recorded from 2.1.337 (a Bash call and a
  Bash timeout, 2026-12-05). Codex's `tool-end` and OpenCode's tool events follow the
  documented shapes and were not recorded.
  `session-start-compact.json` is the session start after a compaction, and Codex's
  `user-prompt-title.json` is its titling thread. `TestHookFixtures` and
  `TestHookFixtureVariants` check the neutral event each one parses to. OpenCode's plugin
  sends no `session-end` (its `session.deleted` handler only clears caches), so that fixture
  is the shape the parser accepts, with the recorded session ID.
  `internal/agentcall/testdata` holds a trimmed recorded Claude transcript and Codex rollout.
- Golden files: `internal/harness/testdata/hooks/<harness>.golden`, the rendered answers
  for the fixtures (`go test ./internal/harness -run TestHookGolden -args -update` after a
  deliberate change).

### Host sleep notes

When the host sleeps, its VMs are frozen with it. When it wakes, a guest's clocks catch
up at once (KVM's kvmclock follows the host's boot time), so a running tool call's timer,
such as Claude Code's Bash timeout or an MCP request's, fires as if the command had hung.
Studio tells the agent why (`internal/hostsleep`):

- **Noticing a sleep.** Studio sleeps too. Every 5 seconds, and again whenever a hook asks,
  it reads a counter of the time the host has been asleep: CLOCK_BOOTTIME minus
  CLOCK_MONOTONIC on Linux, CLOCK_MONOTONIC_RAW minus CLOCK_UPTIME_RAW on macOS, and on
  Windows Go's monotonic clock (the interrupt time, which counts sleep) minus
  QueryUnbiasedInterruptTime. A growth of 5 seconds or more is a sleep, which ended at the
  look that saw it. Sleeps with less than 2 minutes awake between them are joined (a dark
  wake), and the last 32 of the past week are kept, in Studio's wall clock. Each one is
  logged.
- **Per tool call.** A `tool-end` or `tool-error` hook is told about a sleep that ended after
  the call began: Studio's now minus the call's duration, less 2 seconds. That holds whether
  the guest's clock counted the sleep or not, and compares only Studio's times, so the
  guest's clock may be off. Without a duration (Codex), the call began after the session's
  previous hook. The note reads "The host computer was asleep from 14:02 to 16:10 CET
  (2 h 8 min) while this ran; it was paused, so a timeout may come from the sleep, not from
  the command. Run it again if needed."
- **With the next prompt.** A sleep no tool event told (a hook may fail while the channel
  comes back, though a later call's gets through; the model may have been answering) is told
  with the next `user-prompt`, which says the host was
  asleep during the last turn, when that turn began before the sleep ended and the agent was
  at work after it: a tool event or the turn's stop came after the wake. The guest sends
  every stop for this, bare when there is no transcript to send (memory never hears those).
  A turn that was over before the host slept hears nothing, nor does a session that was only
  resumed, compacted or ended after it.
- Each sleep is told once per session (sandbox, harness and session ID). The notes are
  answered in Studio from memory: tool events never reach agentmem, and a prompt's note
  goes before the memory's context, or alone when memory fails. Chats get the same notes,
  since their harnesses run the same hooks. Nothing else changes: nothing is woken, retried
  or stopped.
- The notes stay out of memory: Claude Code keeps hook context as attachments and Codex as
  developer messages, which extraction skips, and OpenCode's are in tool results or errors
  (1.x: also the system prompt).

### Em dashes

**Settings → General → Replace em dashes in what teammates write** (`/api/system/writing`, the
setting `writing.v1`, `sandboxes.WritingSetting`; off by default) has Studio replace the em dashes
agents newly write. It changes the call and never refuses it: a refusal costs a turn, and would
stop an edit that has to touch such text. `internal/dashes` holds the rules, as pure functions:

- `a — b` and `a—b` become `a - b`, `3—5` becomes `3-5`, and one that starts a line becomes `- `.
- One alone in quotes or slashes (`"—"`, `s/—/-/`), at the edge of a character class (`[—–]`), in a
  URL or in a `{{placeholder}}` stays, so that code about em dashes still works.
- One that was there stays. In an edit it is one the old text has too, beside the same word
  before or after it; in a file written whole, one the file has with the same words on both sides.

In the computer, a pre-tool hook does it: `studio-agent hook tool-start` (`agentcall.RunToolStart`).
It asks Studio nothing and answers `{}` when anything fails, so the call then runs as it is. The hook
is in the harness's config only while the setting is on. Turning the setting on or off writes the
config of the connected computers again (`configureAll`). Claude Code picks changed hooks up while
it runs; Codex and OpenCode read them when they start, so a running agent of theirs keeps what it
started with.

| | Claude Code | Codex | OpenCode |
|---|---|---|---|
| Hook | [`PreToolUse`](https://code.claude.com/docs/en/hooks#pretooluse-decision-control), matcher `Write\|Edit\|NotebookEdit\|Bash` | [`PreToolUse`](https://learn.chatgpt.com/docs/hooks), matcher `apply_patch\|Bash`; its trusted hash covers the matcher | the plugin's `execute.before` (1.x: `tool.execute.before`), with `PLAIN_DASHES` set to true; it runs studio-agent only for a call that writes and has an em dash |
| Changed input | `updatedInput`, the whole input, with no `permissionDecision`: `"allow"` would skip the permission prompt | `updatedInput` with `permissionDecision: "allow"`, the only form Codex takes. There it only means that the hook doesn't block: 0.162.1 keeps no decision from it (`pre_tool_use.rs`), and its approval follows as ever | `event.input` (1.x: the members of `output.args`, which is the object the tool runs with) |
| What changes | `content`, `new_string`, `new_source` | the added lines of the patch | `content`, `newString`, the added lines of `patchText` |

Never changed: `old_string`, a patch's removed and context lines, paths. An edit that does nothing
but put an em dash in runs as it is, since the harness would refuse one that changes nothing. The
agent gets a note beside the result, because its next edit would otherwise look for the text it
sent. In Claude Code's auto mode, which Studio doesn't use, a call a hook changed can be denied.

A shell command is only changed where it certainly writes a message (`dashes.Command`): the `-m` of
a plain `git commit`, and the title and body of `gh pr` and `gh issue`, given as one quoted word or
as `"$(cat <<'EOF' … EOF)"`. Anything else might look for em dashes, as `grep` and `sed` do.

On the host, before an approval card shows them:

- calls of [MCP servers](mcp.md#the-gate) (`mcp.Service.gateCall`), `studio mcp` included. Tools that
  only read are left alone. So are arguments that look for something or name it, by their names
  (`dashes.Args`: `query`, `old_text`, `path`, `id`, `name`), and values the tool's schema lists.
- the calls of Studio's own tools that write text for people (`Manager.PlainDashesIn`): pull
  requests, comments and reviews, tasks, facts, reports and questions to teammates. Memory pages and
  proposed instructions carry over text that was there, so they stay.

Not covered: what an agent says in a chat, files a shell command or a script writes, a commit
message from a file or an editor, a file sent with `studio mcp put`,
an MCP server set up inside a computer rather than in Studio, `\u2014` and `&mdash;` in the text of
a file, and computers whose studio-agent is older than the setting until they restart.

## Persistence

`/home/agent` is the sandbox's home disk ([sandboxes](sandboxes.md#storage-and-mounts)).
Harness history and sessions:

- survive stop/start and suspend,
- are captured by checkpoints,
- survive rebase, fork and export, which copy the home with the workspace. A chat resumes
  its session after a rebase. A fork keeps the copy, but its chats stay with the source.

A sandbox made from a template built before the home skeleton (exporter version 1) keeps
`/home/agent` on the root disk, with that template's toolchains. Rebuild the template to get
a home disk.

tmux sessions end when the sandbox stops.

## Versions

The base image (`images/base/Dockerfile`) installs these versions.

| Component | Version | Source |
|---|---|---|
| Node.js | 24.21.0 LTS | official tarball, checked against its sha256 |
| OpenCode | 2.4.5 | [GitHub release](https://github.com/anomalyco/opencode/releases/tag/v2.4.5) `opencode-linux-x64.tar.gz` or `-arm64`, checked against its `SHA256SUMS`; 2.x is not on npm. The version is in `/usr/local/lib/opencode/version`, which the guest agent reads for **Tools** (`opencode-ai`'s `package.json` on older images, which had 1.18.35) |
| `@openai/codex` | 0.162.1 | npm, exact version |
| `@agentclientprotocol/codex-acp` | 2.1.1 | npm, exact version, `--omit=optional --before=2026-10-08` |

Claude Code and Claude's chat adapter, `@agentclientprotocol/claude-agent-acp`, are not in the
image ([installing Claude Code](#installing-claude-code)).

### Installing Claude Code

Claude Code is Anthropic's software under Anthropic's terms, so the base image doesn't carry it,
nor Claude's chat adapter, which brings Anthropic's Agent SDK. A computer whose teammate runs
Claude Code installs both on its first start: once the guest agent connects, Studio asks it for
its tools and, without Claude Code or the adapter, asks it to install them
(`KindHarnessUpdate` with `adapter`; `internal/guest/claudecode.go`).

- **Claude Code** comes from Anthropic's official distribution, as its native installer gets it:
  the guest downloads `claude.zst` for the version and platform from
  `https://downloads.claude.ai/claude-code-releases`, checks it and the binary in it against the
  SHA-256 checksums Studio pins for the version (`agentproto.ClaudeCodeChecksums`, copied from the
  release's `manifest.zst.json` and `manifest.json`), and has the binary install itself as the
  agent user: the launcher `~/.local/bin/claude`, the versions under
  `~/.local/share/claude/versions/`. The copy it leaves is checked against the pin again, and
  removed if it differs. A version Studio doesn't pin, such as an update the user picks, is
  checked against its release's manifests instead, which rests on TLS to `downloads.claude.ai`.
  Change the checksums with the version.
- **The adapter**, `@agentclientprotocol/claude-agent-acp` 0.107.3 (Agent SDK 0.3.325, made for
  the pinned Claude Code), comes from npm into `/usr/local` as root, exact version,
  `--omit=optional --before=2026-11-17` (`agentproto.ClaudeACPVersion`); it serves ACP v1 to
  Studio, which asks for v1. npm checks the registry's integrity hashes. A rebase brings a new
  root disk without it, so the next start installs it again.

The guest links `/usr/local/bin/claude` to the launcher on every start, so chats and terminals
keep the path they use. The version is `agentproto.ClaudeCodeVersion` (2.1.325; 2.1.290 or newer
runs Fable 5.2). Starting a session or a chat waits up to three minutes for the install, then
answers 409 to try again; a failed install is tried again after five minutes.
`downloads.claude.ai` is preapproved for computers whose teammate runs Claude Code, and
`registry.npmjs.org` only while their install runs. The login and utility VMs of a Claude
subscription Studio holds install Claude Code the same way, without the adapter
(`internal/login`).

Because the install is in the home, it survives rebases and disk resizes, and a fork has it.
A teammate on an API key runs the pinned version (`DISABLE_AUTOUPDATER`); a terminal-only
teammate's Claude Code updates itself, and **Details** shows the version it runs.

### Names and pictures of terminals

A terminal with Claude Code in it is named by the title Claude Code sets for the terminal, which tmux
keeps as the pane's title: "✳ Fix voucher total" at its prompt and "◐ Fix voucher total" at work,
after the first prompt; "Claude Code" before (recorded from 2.1.357). `claudeTopic`
(`internal/sandboxes/terminals.go`) takes off the mark, and takes no title without one: that is the
shell's, or tmux's default, the computer's name. A name the user gave wins.

The pictures of a conversation in a terminal are listed beside it
(`GET …/terminals/{name}/pictures`, table `terminal_pictures`). Studio keeps their paths; the files
stay on the computer. They come from three places:

- Pasting a file into a terminal in Studio, which names the terminal (`POST …/pastes?terminal=`).
- The `user-prompt` hook, whose prompt holds "[Image #1]" for each picture. The numbers go to the
  latest pictures pasted there. For one Studio didn't paste, the hook's `attachments` name the
  file (Claude Code 2.1.348 and later).
- The `tool-end` hook: the picture a `Read` read, and for a command or an MCP tool the picture files
  its input and output name that were written while it ran, such as a screenshot. A listing of a
  folder adds none.

The guest agent checks that each is a file, and asks tmux for the session the harness runs in; in a
chat there is none, and the chat shows its pictures itself. A terminal opened again under an old
one's name starts with none.

### Terminal only

A Claude subscription (`claude_terminal`, "Claude subscription" in the UI) signs in inside each
computer, in the unmodified Claude Code, and Studio never holds the sign-in: Claude Code keeps it
in `~/.claude/.credentials.json`. Its teammates are terminal only:

- Studio starts no chats, check-ins, scheduled runs or reminders for them (409 with
  `location: terminalOnly`; routines show the fix `terminal-only`). The teammate's page is its
  computer's terminal, which starts Claude Code, with a panel to open beside it. Its instructions say what
  it goes without (`terminalOnlyInstructions`), a schedule it proposes is refused, and `studio job
  start` says that nothing reports the job's end.
- Sessions get no credential variable and `.claude.json` has no `hasCompletedOnboarding`, so
  Claude Code shows its own sign-in. Studio still writes bypass permissions, hooks and the MCP
  server, and turns claude.ai's connectors off (`ENABLE_CLAUDEAI_MCP_SERVERS=false`, and the
  gateway refuses `mcp-proxy.anthropic.com`). Remote Control is left as Claude Code has it. Its
  claude.ai artifact and document tools are denied in the settings, for every provider
  (`claudeAccountTools`): a teammate's artifacts go in its Studio repository.
- The gateway tunnels `api.anthropic.com`, `platform.claude.com` and `claude.ai` for these
  computers without opening them, once allowed. Only `platform.claude.com` is preapproved; the
  form that adds the teammate offers the rules for the other two
  ([network](network.md#claude-codes-hosts)). A rule that would have the requests read refuses
  the connection, and a deny rule wins.
- Studio asks `claude auth status --text`, which prints no token, whether a running computer is
  signed in and when the sign-in ends; the sign-in page's address comes from the terminal Claude
  Code shows it in. **Sign out** runs `claude auth logout`.
- One sign-in per computer: a fork starts signed out (the guest of every fork, whoever owns it,
  deletes the file unread; a fork whose guest couldn't gets a `claude.signin` card on Home with
  `kept`), a rebase keeps it, and an exported home leaves it out. The guest agent refuses to list or read
  the file for Studio, by its name or as the same file under another (a hard link, by device and
  inode once opened), and the copy in `$CLAUDE_CONFIG_DIR` where the guest's environment sets
  it; and `cat` of it through the run channel.
- A request such a computer makes to a host that isn't Anthropic's, on a connection the gateway
  terminates, is held when it carries something shaped like the sign-in (`sk-ant-oat…`,
  `sk-ant-ort…`): a `claude.token` card asks, and **Allow once** lets that request, the same
  host, method, path and part, through once if it is sent again within a minute
  (`internal/claudesub`). Spliced connections aren't seen. Elsewhere the shape is masked or
  refused: recordings and the card's path mask it, hook transcripts never read the sign-in file
  (by name or as a hard link) and mask the shape before they leave the guest, a push through
  Studio that carries it is refused, and memory and the Studio repository refuse it as a
  credential.
- An hourly check puts a `claude.signin` card on Home for a sign-in that ends within three days,
  or that went away.

A Claude subscription whose sign-in Studio holds (`claude_subscription`, "Claude subscription
(held by Studio)") keeps working behind a notice in **Settings → AI providers**; **Switch**
deletes the held sign-in and its utility VM and turns the provider into `claude_terminal`
(`POST …/providers/{id}/switch-to-terminal`). New ones are refused (422 pointing at
`claude_terminal`), by the API and in an imported environment file; it goes before 1.0.

### Updating a harness in a computer

A computer's **Details** tab lists the harnesses' versions under **Tools**, and **Update…** next
to each installs its newest stable release in that computer without a new base image and without
touching the others. Studio looks the release up at `GET /api/harnesses/{harness}/release`,
remembering it for ten minutes: npm's `stable` dist-tag, `latest` for a package without one
(Codex), and GitHub's newest release for OpenCode (`internal/npmrelease`, which sends no
identifying header beyond `User-Agent: sandbox-studio`). The update is
`POST /api/environments/{env}/sandboxes/{id}/harnesses/{harness}/update` with `{"version": …}`, an
exact version (`agentproto.HarnessVersionPattern`). The guest agent installs it as the base image
or the first start does, downloading through the computer's network rules:

| Harness | From | Where, and after a rebase |
|---|---|---|
| Claude Code | `downloads.claude.ai`, checked against the release's manifests ([installing Claude Code](#installing-claude-code)) | the home; stays |
| Codex | `registry.npmjs.org`, with npm | `/usr/local`; the base image's comes back, then [this one](#updating-by-itself) |
| OpenCode | its GitHub release, checked against the release's `SHA256SUMS` | `/usr/local`; the base image's comes back, then this one |

npm installs into a directory beside the one in place (`/usr/local/lib/studio-kept`), and the guest
swaps the two once the download is whole, so a failed one changes nothing. The dialog also takes any
other exact version, which is the way back from one that gives trouble.

Terminals and chats start the binaries in `/usr/local/bin` (chats through
`CLAUDE_CODE_EXECUTABLE` and `CODEX_PATH`), so new ones run the new version. A process that runs
keeps the version it started with:

- **Chats.** `claude`, `codex app-server` (which `codex-acp` starts) and `opencode acp` run on
  between turns, for up to 30 idle minutes and longer with background work, so a chat in use never
  reached the new version. After an update Studio stops each agent of that harness in the computer
  (`chat.Service.HarnessUpdated`): a resting one at once, another once its turn and background tasks
  ended. The next message starts it again on the same session.
- **Codex's background server.** A `codex` typed in a shell starts `codex app-server
  --managed-daemon` from a copy of itself in `~/.codex/packages/app-server-daemon`, with an updater
  beside it. It outlives the terminal, and later terminals join it, also with
  `daemon_auto_start` off (seen with 0.162.1). Studio's `config.toml` sets
  `features.daemon_auto_start = false`, so none starts any more; Studio's own terminals and chats
  never used it. After an update of Codex the guest agent stops a server of another version once no
  terminal is connected to it and no session was written to for 10 minutes (`retireCodexDaemon`):
  a terminal whose server goes away stays without its answers.
- **Terminals** keep their version until the harness is started again in them. OpenCode's background
  service is off, so its terminals have a server of their own.

The guest reports the versions that processes run (`Tools.running`, from the programs' paths in
`/proc`; for a program that was replaced, what was installed when it was), and **Tools** says which
older one still runs. The chat adapters `claude-agent-acp` and `codex-acp` keep their
versions, which were checked together with the pinned harnesses: a much newer Codex or OpenCode may
confuse chats, and installing the older version is the way back. A computer on a base image with OpenCode 1 needs a
rebase to get OpenCode 2. A computer started before the Studio that has this needs a restart, as
its guest agent doesn't know the request; the tab says so.

### Updating by itself

**Settings › General › Update coding agents** (`internal/harnessupdates`; the setting
`harness-updates`, `GET` and `PUT /api/system/harness-updates`) is for all of Studio:

- **Off** looks for nothing.
- **Tell me**, the default, looks for releases once a day and says on Home and in Settings which
  computers are behind.
- **Install when idle** also installs them.

It covers the harnesses each computer's teammate runs on, its default and the others. Another
harness in the computer isn't set up, so nothing could try a new version of it, and a terminal-only
teammate's Claude Code updates itself.

**Which version.** The newest stable release that has been out for a day (`npmrelease.Finder.Aged`):
for Claude Code the one npm's `stable` tag names, for Codex the newest at or below `latest` that
isn't deprecated, for OpenCode the newest GitHub release that isn't a prerelease. A computer that is
ahead of it is never moved back.

**When.** A pass each minute looks at the running computers, and never starts one. A computer is
idle when none of its chats runs, waits for an answer or has background work and none was used in
the last 10 minutes; when no terminal runs the same harness, and no other agent in a terminal printed
in the last 10; when no rebase, resize or the like is under way; and when the disk has 1 GB free.
Background jobs (`studio job`) don't count. One computer is updated at a time, after a wait of up to
half an hour picked at random.

**Trying it.** First a chat's agent is started with the version the computer has and a session is
opened (`chat.Service.CheckAgent`): without a prompt, so no model is called. If that fails, as with
an expired sign-in, nothing is installed, as the same check couldn't judge the new version. Then the
guest installs with `keep`: it keeps the old version under `/usr/local/lib/studio-kept`, or in the
home for Claude Code, and runs the new one's `--version`. Studio opens a session with it, twice if
the first fails, and has the guest forget the old version or put it back (`KindHarnessKept`), which
needs no download. A version that didn't work is skipped in every computer until a newer one is
out, and Home has a line about it. A download that fails says nothing about the version: it is tried
again a day later. If Studio stops in between, the next one goes on: it tries the version if it is
installed. With a Claude subscription a chat's agent is Studio's own adapter, which starts Claude
Code with the first prompt, so there the check of `--version` is what tries the program.

**The network.** Nobody is there to answer a card. While Studio updates a computer by itself, that
computer reaches the harness's download hosts without asking, unless a rule denies them, and any
connection that would ask the user is refused at once instead
([network](network.md#updates-of-coding-agents)).

**Keep this version**, in the update's dialog
(`PUT /api/environments/{env}/sandboxes/{id}/harnesses/{harness}/keep`), leaves a computer out. An
update by the user still works, and the version it installs is then kept.

**After a rebase.** Studio remembers the version a computer was given, by the user or by itself, with
the root disk's generation. When a rebase or disk resize brought a new root disk with an older
version, it installs the remembered one again once the computer is idle, with no wait and in any mode,
**Off** too. A newer one in the base image wins, unless the version is kept. A fork has its source's
versions and what it keeps. A version somebody installs in the computer itself counts as chosen.

A computer whose guest agent is from before this is left alone, and Settings says to restart it.

## Chats (ACP)

Chats run each harness's Agent Client Protocol agent instead of its TUI
(`docs/design/chat-mode.md`). The guest starts it on a `KindACP` stream, in `/workspace`
through a login shell, with the session's environment plus the harness's ACP variables.
Like a terminal session's, that environment holds only placeholders and the fixed values
below; a golden test enforces it.

| Harness | Command | Extra environment | MCP servers in `session/new` |
|---|---|---|---|
| OpenCode | `opencode acp`, which serves the agent from a server of its own on stdio, never the background service | none | none (read from `opencode.json`) |
| Claude | `claude-agent-acp`; a Claude subscription: `studio-agent claude-acp` | `CLAUDE_CODE_EXECUTABLE=/usr/local/bin/claude`, `CLAUDE_CODE_FIZZY_GROVE=1` ([steering](#claude-subscription-chats)) | `studio`: `studio-agent mcp` |
| Codex | `codex-acp` | `CODEX_PATH=/usr/local/bin/codex`, `NO_BROWSER=1`, `INITIAL_AGENT_MODE=agent-full-access`, `MODEL_PROVIDER=studio` (API-key providers) | none (read from `config.toml`) |

The adapters are installed without their own copies of the Claude Code and Codex binaries,
so chats and terminals run the same pinned versions. Studio advertises no file system or
terminal capability. A Claude subscription's chats run `studio-agent claude-acp` instead
([below](#claude-subscription-chats)). The guest kills the agent's process group when the stream closes (SIGTERM,
SIGKILL after 5 s) and runs at most 4 per sandbox, one per chat. Starting a chat's agent while
its last one is still being stopped, as a restart does right after closing the stream, waits
up to 8 s for that one to be reaped. Its stderr goes to `/run/studio-agent/acp-<chat>.log`,
capped at 256 KiB; each start appends after a `--- agent started <time> ---` line, and a full
log moves to `acp-<chat>.log.1`, so the output of an agent that was stopped is still there
after the chat started it again.

Studio stops a chat's agent after 30 minutes without a turn, and when a fifth chat of the
sandbox needs one it stops the agent that sat idle longest. The agent of a scheduled run or a
check-in is stopped a minute after its turn instead, while nobody sent the chat a message, so
routines don't hold the sandbox's slots for half an hour. Both are logged at Info ("chat:
retire an idle agent", with why and how long it was idle), as is **End background work**. An agent that works, waits on
the user, or runs something in the background (an async task of the `background` type, which
Studio's Claude shim reports, as the task would end with the agent's process) is never
stopped; with four of those, the fifth chat is told to wait.

The background tasks show above the chat's composer with its jobs
([agent-cli.md](agent-cli.md#jobs)), marked as the harness's: its description, what it runs where the
harness says so, and since when. **Output** shows the last 64 KB of what one wrote, read again
every 2 s while it runs (`GET …/chats/{chat}/background/{task}/output`). Studio asks the guest
agent for it by the session's and the task's IDs (`task-log`, `internal/guest/tasklog.go`), and
only for tasks the chat's agent reported: the guest looks in the folders Claude Code keeps such
files in, `/tmp/claude-<uid>/<project>/<session>/tasks/<task>.output` for a command and the
subagent's transcript under `~/.claude/projects` for a subagent, whose messages and tool calls
it writes out as text. Where there is nothing to show, the view says why: the harness keeps no
output, or the guest agent is older. Studio remembers the last 20 tasks that ended, whose output
can be read as long as the agent runs. The tasks are kept in memory: one that
ends between turns leaves a line in the chat ("Claude Code's task "…" ended, after 40 s"),
without an exit code, which the shim doesn't have; one that ends during a turn leaves none.
**End background work** (`POST …/chats/{chat}/background/end`) shuts the chat's agent down
while no turn runs, ending its tasks ("ended with the agent") and freeing its slot; a chat's
Stop does nothing without a running turn. Jobs run on; they have their own Stop. The next
message starts the agent again. No other harness reports background tasks, so the
instructions tell agents to start servers as jobs instead. The next
message to a stopped chat starts its agent again and resumes the session. A session the
agent no longer finds ends the chat (orphaned), unless the chat was
[on another harness](teammates.md#switching-a-chats-agent) meanwhile, or the agent never answered in it, as
when its first message was stopped: then the chat starts a new one. "No longer finds" is
ACP's resource not found (-32002), which Claude's adapter and Codex answer, or OpenCode's
invalid params "session not found" (or "does not belong to cwd"). Any other error, such as
an agent that couldn't read its sessions for a moment, leaves the chat as it is with "the
agent could not reopen this chat (…); try again", and a chat on its way back from the
terminal stays there.

A message sent while a turn runs goes into it with `_session/steering`, which every adapter
takes: Claude's, Codex's, OpenCode 2's and the Claude subscription shim
([below](#claude-subscription-chats)). OpenCode 2 refuses a second `session/prompt` while one
runs ("Session already has an active ACP prompt"). OpenCode 1.18.35, on an older base image,
has no steering, and there the message goes as a second `session/prompt` that joins the
running loop (docs/design/chat-mode.md). Otherwise,
and when asked to wait (Alt+Enter), it waits in a queue in memory and goes once the chat is
idle, one turn each. One that can't go then, because the agent can't start, stays first with the
reason; the rest wait behind it until the user's next message, which tries again. Stop
while the agent still starts stops the message before it goes, and the composer gets it
back.

A chat opened in the terminal runs its harness's TUI with the resume command above, in the
tmux session `chat-<chat>` tagged `@studio_chat`. The `<id>` is the ACP session ID, which
is the harness's own session ID. Studio only passes IDs matching
`[A-Za-z0-9][A-Za-z0-9._:-]{0,127}`. The ACP agent is stopped while the TUI runs, since only
one process may write a session.

### Context and compacting

Each adapter reports how full its context is with `usage_update` `used` and `size`, which
Studio keeps with the turn (`chat_turns.usage`); the composer shows the latest as a meter
(`components/chat/context-meter.tsx`). Its **Compact now** sends `/compact` as a message, a
command every adapter takes (sources checked 2026-11-20, Claude's again 2026-11-25): `claude-agent-acp` 0.107.3 passes it
to Claude Code, `codex-acp` 2.1.1 runs `thread/compact/start`, OpenCode 2.4.5 runs its builtin
`/compact` (1.18.35: `session.summarize`), and the subscription shim passes it to `claude -p`.
Each reports the smaller context after it. Studio offers OpenCode ACP's `session.compaction`
client capability (`harness.CompactionReporter`), so OpenCode 2 reports a compaction, its own
or one it started, with `compaction_update` (`in_progress`, then `completed` with the summary
as content blocks), which the chat shows as a marker. Without the capability it sends only a
`session_info_update` with its own `_meta`. Claude's adapter is not offered it: it would
switch from its compaction tool call to the same updates.

A slash command goes to the agent as the whole prompt: OpenCode and the others take one only
when the prompt starts with it. So Studio's notes (an undo, a rejected push, the Lead's word)
don't go with it but wait for the next message, and an undo note counts the turns before it.

An agent knows the context window of its vendor's models, but not of an OpenAI-compatible
endpoint's. Without one, OpenCode 1.18.35 never compacts on its own (`isOverflow` is false for
a limit of 0) and sends no `usage_update`, so Studio shows no meter. OpenCode 2.4.5 assumes a
window of 200000 tokens and an output limit of 32000. It compacts once a request would leave
less than 15% of the window, or 16000 tokens if that is more
([compaction.ts](https://github.com/anomalyco/opencode/blob/v2.4.5/packages/core/src/session/compaction.ts)).
Its summary must keep its template's headings (`## Objective`, …), or the compaction fails.
The provider's [context window](teammates.md#providers) gives OpenCode the model's `limit` and
Codex `model_context_window` (which compacts at 90% of it, 0.162.1).

### Switching a chat's model

A chat runs on its teammate's default model unless the user picked one of the others it offers
([teammates](teammates.md#models)). Before a prompt goes on another model than the agent's,
Studio sends `session/set_config_option` with `configId: "model"` and the value for the
harness; the agent's session goes on with its history. The default is sent by name too, when the
teammate's model changed since or the session was reopened (`useModel`): the harness's settings
set the model of a new session only. Claude Code keeps an existing one on the model it ran on last
(checked with 2.1.325 and 2.1.355), so `claude-acp` resumes with `--model default` when that is
what the chat runs on.

| Harness | Value | What it takes (adapter sources checked 2026-11-12) |
|---|---|---|
| Claude (`claude-agent-acp` 0.107.3) | the model id; `default` for Claude Code's own default | aliases and full ids |
| Claude subscription (`studio-agent claude-acp`) | the same | a `set_model` control request to the running `claude -p`, so its background tasks go on; a Claude Code that refuses it is restarted with `--model` once idle, resuming the session |
| Codex (`codex-acp` 2.1.1) | the model id | only models in Codex's own model list; with an OpenAI-compatible provider it may refuse every other model |
| OpenCode | `<provider>/<model>`: `anthropic`, `openai`, or `studio` for a compatible provider | for a compatible provider, only models in `opencode.json`'s provider models, which Studio fills with the default and the offered ones; 2.4.5 keeps the switched model across a resume (S13) |

A refusal (JSON-RPC error) fails the message and leaves the agent on its model. A switch back
to a default without a name, a subscription teammate with no model set on a harness other than
Claude, restarts the agent, which resumes the session on its own default. A message queued
before a switch goes on the model of when it was queued.

### Setting the thinking level

A chat's thinking level ([teammates](teammates.md#thinking-level)) goes to the agent the same
way, before a prompt: once, and again after the model changed, as each model has its own levels.
Studio tries the level and then each lower one until the agent takes one, and sends the prompt
even when it takes none. From the adapters' sources, 2026-12-17; not yet checked live:

| Harness | `configId` | Back to the model's own |
|---|---|---|
| Claude (`claude-agent-acp` 0.107.3) | `effort` | `default` |
| Claude subscription (`studio-agent claude-acp`) | `effort`; an `apply_flag_settings` control request with `effortLevel` to the running `claude -p`, `--effort` for a new one | `default`; one started with `--effort` is started again |
| Codex (`codex-acp` 2.1.1) | `reasoning_effort` | no value: the agent starts again |
| OpenCode | `effort`, the model's variant | `default` |

Terminals get the teammate's level as `claude --effort` and `codex -c model_reasoning_effort=…`
(max as xhigh, as only some models have it). OpenCode's terminal has no such option.

### Claude subscription chats

A chat for a Claude subscription runs `studio-agent claude-acp`, the guest's copy of Studio's
agent binary, as its ACP agent. The shim (`internal/claudeacp`) serves one session on stdio
and runs Claude Code itself for its turns: `claude -p --input-format stream-json
--output-format stream-json --verbose --include-partial-messages`, one process per session,
which stays up between prompts. API-key chats keep `claude-agent-acp` for now; switching
every Claude chat to the shim is a later step, after a live check.

**Whether this use of a Claude subscription fits Anthropic's terms is the owner's decision.**
The design notes in [chat mode](design/chat-mode.md) quote the terms on claude.ai logins in
third-party agents. The shim runs the Claude Code binary, not the Agent SDK, but the question
is the same.

Claude Code's output becomes ACP updates:

| Claude Code | ACP |
|---|---|
| `stream_event` text and thinking deltas | `agent_message_chunk`, `agent_thought_chunk` |
| `stream_event` `content_block_start` of a `tool_use` block | `tool_call`, `pending`, titled by the tool alone ("Run a command"): the model may take a while to write the input (a long file) |
| `stream_event` `input_json_delta` | `tool_call_update` with a title, once the input so far has one: a complete field, or the first line of a script |
| `assistant` message with a `tool_use` block (complete input) | `tool_call_update` (or `tool_call` when its start didn't stream), `in_progress`; the title and kind come from the tool, with its input and the files it touches |
| `user` message with a `tool_result` | `tool_call_update`, `completed` or `failed` (`is_error`), with the result's text |
| `assistant` `TodoWrite` | `plan` |
| `system` `compact_boundary` | `compaction_update`; its `post_tokens` are what the context holds now |
| `system` `task_started` | what the task runs, for its `description`: the command of the `Bash` call it came from, or the subagent's prompt; an `async_task_state_update` `running` when the task is known already |
| `system` `background_tasks_changed` (every background command and agent that runs) | `async_task_spawned` of the `background` type for each new task, `async_task_state_update` `completed` for each one gone, and for all when the process ends |
| `result` | the prompt's response: `end_turn`, `max_tokens`, `refusal` or `max_turn_requests`; an error result fails the prompt; a `usage_update` with `total_cost_usd` as its cost and, once `modelUsage` names the model's `contextWindow`, `used` (the last top-level assistant message's input, output and cache tokens, as `claude-agent-acp` counts them) and `size` |

**What a call's row says.** Chats show the harness's title, unless it names the tool alone
(`callTitle` in `internal/chat/toolname.go`): `claude-agent-acp` says "Terminal" and OpenCode the
tool's name while the input is on its way, OpenCode says "read" or "grep" for good, and
`codex-acp` "Run command" when it asks. The row then says what the input holds, "Run" and the
description or the command's first line, or "Run a command" while nothing is known. A command
whose turn ended before the model finished writing it says "A command it didn't finish writing".
Items stored before this are named the same way as they are read.

Text that streamed as deltas isn't shown again from the complete message. Messages of
subagents (`parent_tool_use_id` set) aren't shown.

**Permissions.** The shim passes `--permission-mode bypassPermissions`, the mode the
teammate's `settings.json` sets for the TUI: the VM is the sandbox, and network access goes
through the gateway's policy, so tools run without asking, as they do for Codex
(`approval_policy = "never"`) and OpenCode (`"permission": "allow"`). It also passes
`--permission-prompt-tool mcp__plugin_studio_permissions__prompt`, which Claude Code asks
before an action it doesn't approve itself; in this mode that leaves the tools that need the
user in any mode. The tool is the permissions server, `studio-agent
claude-permission`, which sends the question over the session's socket to the shim. The socket
is `0600` in the shim's private run directory. The shim asks Studio with
`session/request_permission`, offering **Allow** (`allow_once`) and **Deny** (`reject_once`);
Studio's Ignore is a denial. Studio's own MCP tools run without asking, through
`--allowedTools`, since the `studio` server decides what the teammate may read and write.
`AskUserQuestion` is no action to allow but questions to answer: the shim asks them with
`elicitation/create` as a form (`claudeacp/questions.go`), one field per question, its options
as `oneOf` (or `anyOf` under `items` for `multiSelect`) with the label as `const` and `title`
and the description as `description`, plus an optional `<field>_other` text field for an answer
of the user's own, as Claude Code's own prompt offers "Other". Accepted, it allows the tool with
the input as it came plus `answers`, which maps each question's text to the label chosen, the
labels joined with `", "` for several, or the user's own text; that is the shape Claude Code's
Agent SDK documents for `canUseTool` (`TestQuestionsAreAskedAsAForm`). Checked on 2026-12-12 against the real
Claude Code 2.1.346 through its prompt tool, offline against a fake Messages API: it writes the
tool result itself ("Your questions have been answered: …"), and words it more cautiously when
an answer isn't one of the labels.
Skipped, cancelled, or with nothing answered, the tool is denied with a message that says so
and suggests asking in plain text. The options don't include "don't ask again": the shim doesn't write Claude Code rules, and the prompt tool's
rule-writing result isn't verified.

**Plugin.** The shim writes a plugin and loads it with `--plugin-dir`: a manifest named
`studio`, and a `.mcp.json` with the servers `session/new` sends (`studio`, which is
`studio-agent mcp`) and the permissions server. Plugin servers start with the session and need
no approval, unlike a project's `.mcp.json`. Their tools are named
`mcp__plugin_studio_<server>__<tool>`. The Claude Code docs support `--plugin-dir` and plugin
`.mcp.json`, so there is no `--mcp-config` fallback.

**Sessions and cancel.** `session/new` picks a UUID and starts Claude Code with `--session-id`.
Once a transcript exists (`<config>/projects/<project>/<id>.jsonl`), a new process uses
`--resume`. `session/resume` answers "Resource not found" when there is no transcript, and
Studio ends the chat. The session ID is Claude Code's, so the terminal's `claude --resume <id>`
continues the same conversation. `session/cancel` sends SIGTERM to Claude Code (SIGKILL after 5
s), and the turn ends `cancelled`. The next prompt starts Claude Code with `--resume`, which
the docs say leaves an interrupted turn as it is.

**Steering.** The shim advertises `_session/steering` and does what `claude-agent-acp` does
with the Agent SDK. Every message it writes to Claude Code carries a `uuid`, `session_id`,
`parent_tool_use_id: null` and `origin: {kind: "human"}`, as the SDK's are. A steered one goes
into the same stdin at `priority: "now"`, which interrupts the model's generation or moves a
running tool to the background, or at `"later"` while a permission request waits on Studio, so
the card stays. The cycle it interrupts ends with a result of its own, often an error, that
names only the messages it answered (`user_message_uuids`); the turn goes on until a result
names every steered message, and that result ends it. With no turn running, it answers
`promptRequired` and Studio sends the message as the next prompt.

A message at `"now"` also cuts off the tool calls that haven't started, as while a hook or a
question holds them up, and Claude Code words their results as a refusal: "The user doesn't want to
take this action right now. STOP what you are doing and wait for the user to tell you how to
proceed." When a usage limit then ends the turn, a retry or a reminder, which isn't the user's, finds
an agent that waits for the user. Reproduced on 2026-12-28 with Claude Code 2.1.325 and 2.1.358
against a fake Messages API; a limit alone, a failed subagent and SIGTERM leave no such text. Two
things keep it from the model:

- `CLAUDE_CODE_FIZZY_GROVE=1` in a chat's environment, a switch Claude Code doesn't document: the
  results then say that the call was skipped, that nothing refused it and to run it again if still
  needed. Checked on both versions; if a later one drops it, the text is back.
- For every harness, the first message after a turn that its model's error ended starts with a note
  that the user didn't stop it (`chat.afterFailure`).

**Cycles of Claude Code's own.** When a command a steered message moved to the background
finishes while no turn runs, Claude Code starts a model cycle by itself: its `system/init` and
its result name no message (checked on 2.1.332). The shim reports that cycle as an async task
of the turn type, in the session updates of the AIR extension of Anthropic's adapter
(`async_task_spawned`, then `async_task_state_update` `completed`, `failed` with the error as
`summary`, or `stopped`), and Studio shows it as a turn without a message. A prompt sent
meanwhile waits for the cycle in Claude Code, and the cycle's result doesn't end its turn,
unless it names the prompt. `session/cancel` with no turn running stops the cycle.

Not done yet:

- Back to chat after a terminal session shows a marker, "Continued in the terminal. This agent
  can't show those messages here.", not the terminal's turns. That needs `session/load` with a
  transcript replay.
- Attachments: text files as text, PDFs as documents, PNG, JPEG, GIF and WebP as images, other
  files named in a text block.
- Mentioned files (`resource_link`): named in a text block, "Mentioned file: /workspace/…,
  lines 20 to 28", for Claude Code to read.

The docs were checked, not a binary: the flags, the plugin layout and tool names, the
stream-json fields and the transcript location come from the Claude Code docs at
code.claude.com. `internal/claudeacp/testdata` holds fixtures written from those docs, not
recordings. The tests run a fake `claude` (the test binary) that prints them and asks the real
permissions server over MCP. Spike S7 then ran the real Claude Code 2.1.287 through
`studio-agent claude-acp`, with an API key and a fake model (below).

## Verified vs pending

Spike S7 ran the pinned versions on 2026-10-17: OpenCode 1.18.35, Claude Code 2.1.287 and
Codex 0.162.1, in the v0.3.2 base image, against a fake model endpoint (Anthropic Messages
and OpenAI Responses) with placeholder keys. Verified:

- Hook payloads. The fixtures are now those recordings. Claude Code and Codex send the field
  names Studio reads, plus more it ignores (`turn_id`, `model`, `permission_mode`,
  `last_assistant_message`).
- Context injection in all three: Claude Code shows `additionalContext` to the model in a
  system reminder, Codex as a developer message, OpenCode in the system prompt.
- Hooks fire in the TUI, in `claude -p` and `codex exec`, and through each ACP adapter.
- After a compaction: Claude Code and OpenCode fire SessionStart with source `compact` right
  away, Codex at the next turn. Codex and OpenCode fire PreCompact. `--resume` gives source
  `resume`.
- Claude Code: no onboarding, trust or bypass prompt; the API key approved by the last 20
  characters of its placeholder (without them it asks); `--mcp-config` servers connect without
  an approval prompt; `~/.claude/CLAUDE.md` is loaded.
- Codex: `env_key` needs no `codex login`; Responses API with tool calls; which rollout lines
  are noise. Its compaction summary is an ordinary assistant message, so the condensed
  transcript keeps it.
- OpenCode: the V1 plugin path, `client.session.messages`, and the global rules path
  `~/.config/opencode/AGENTS.md`.
- Every auto-approve setting: a shell command ran without a prompt in each harness.
- Resume: each ACP session ID is the ID the TUI resumes (`opencode --session`,
  `claude --resume`, `codex resume`).
- Claude chats through `studio-agent claude-acp`: the stream-json input, `--session-id` and
  `--resume`, the permission prompt tool's request and answer, and "Resource not found" for an
  unknown session.

Fixed by S7:

- Codex ran no Studio hooks without `--dangerously-bypass-hook-trust`, so chats through
  codex-acp had no memory. Studio now writes the trust state into `config.toml`.
- Codex's titling thread sent its own prompt as a user prompt. studio-agent skips it.
- tmux 3.5a rejects `set-option -t "=name"`, which failed every agent session start. The
  session options now target `=name:`.
- Claude transcripts: `/compact` summaries and local command lines are no longer condensed as
  conversation.

Still pending:

- OpenCode 2.4.5 in a VM. Spike S13 (docs/spikes.md) ran the plugin's hook delivery, tools,
  compaction, steering and resume on the host against a fake endpoint, but not in the image,
  in the TUI, or with a real model.
- The model ID `gpt-6-luna` and its price: S7 had no OpenAI credentials. Codex itself titles
  chats with `gpt-5.6-luna`.
- Claude subscription chats: whether the subscription's token is accepted by `claude -p` in
  the sandbox (S8), `--allowedTools` on plugin tools, and cancelling a turn by SIGTERM.

## Subscription logins: built, pending live verification

The sign-in flows, the placeholders, the refresh and the utility calls of
[subscription logins](teammates.md#subscription-logins) are built and covered by fakes in tests.
No test ran a vendor CLI or reached a vendor's host. The owner checks them with their own
accounts. Each assumption is marked `verify (S8)` in the code.

Verified: the Claude sign-in (step 1) worked on the owner's machine on 2026-10-17. Steps 2 to 7
are still to be run. The steps:

1. Claude Pro/Max. In Settings → AI providers, Add provider → Claude subscription → Add. Choose
   Sign in with Claude. Expect the dialog's steps: open the sign-in page, sign in and authorize,
   copy the code the page shows, and paste it into the dialog's code field (or choose Paste).
   The terminal running `claude setup-token` is hidden behind "Show the terminal Claude Code
   runs in". Expect "The sign-in is saved." and the provider `ready`. If the token isn't read,
   "Use a token from claude setup-token instead" opens: paste the token that
   `claude setup-token` prints on your own machine.
2. Claude teammate. Create one on that provider with the Claude Code harness and start a session.
   In its terminal, `echo $CLAUDE_CODE_OAUTH_TOKEN` shows a `studio-` placeholder, and a prompt
   gets an answer.
3. A chat on the subscription. It streams an answer, and a tool call that needs approval shows a
   permission card with Allow and Deny. Studio's own tools (memory, tasks) don't ask. Then a
   memory extraction for the same environment, with the subscription as its utility model (a
   utility call through `claude -p`): check the activity for extraction results or a reported
   failure.
4. ChatGPT. Add provider → ChatGPT subscription → Add, then Sign in with ChatGPT. Expect the page
   and the code. Enter the code on the page. Expect "The sign-in is saved." and `ready`.
5. ChatGPT teammate. Start a session. In its terminal, `~/.codex/auth.json` holds `studio-`
   placeholders and no refresh token, and a prompt gets an answer.
6. Refresh. Nothing to do, unless an access token is near its end: then the log shows the refresh,
   and a running session keeps working.
7. Failures. Cancel a sign-in, Sign in again, and check that an expired ChatGPT login shows
   "Sign-in expired" and refuses sessions.

The assumptions to confirm against the pinned CLIs: the hosts in `internal/policy/system.go`; the
`sk-ant-oat` token format and how `claude setup-token` prints it; tmux `remain-on-exit` and
`pane_dead`; the device login's page and code text, and `~/.codex/auth.json`'s shape; the
ChatGPT token endpoint and client ID; the JSON that `claude -p --output-format json` and
`codex exec --json` print; and that Codex reads only the claims of its JWTs in the guest's copy.
