# MCP servers that Studio owns (design)

Status: proposal, 2026-12-05. Nothing is built. It's queued after v0.34.0, from a feature request of
2026-12-05. The decisions of 2026-12-05 are in: D1 as recommended, D5
changed to "listed, calls at Review", D10 changed to "upgrade OpenCode first", D11 "not yet". Spike S-M4
is done (go-sdk), and S14 (docs/spikes.md) ran S-M1 and S-M2 on the host. Stage 1's server side is built
(docs/mcp.md); its UI is not. The research is in `mcp-research.md` next to this file. Line numbers are from `main` at
e7f27079. **Unverified** marks what nobody has run, or read in a primary source, yet; stage 0 turns most
of those into spikes.

## Goal

Agents use the user's MCP servers (Jira, GitHub, Sentry, ...) without ever seeing a secret, and nobody
edits MCP config inside a computer.

- **Set up once, in Studio.** A server comes from a template, the MCP Registry or pasted JSON. Its form
  builds itself from `server.json`, and secrets go to the vault.
- **Assigned per computer,** with a checkbox each. **All my computers** includes new ones and is the
  default.
- **Served by Studio.** Each assigned server is one harness entry: an address on `mcp.studio.internal`
  with no headers, written where the agent's normal tools don't edit it.
- **Generic.** One proxy for remote servers, one runner in a broker microVM for stdio servers, no
  per-server shims.
- **One gate.** Each tool is Allow, Review or Off, and new or changed tools start at Review.
- **No logins in the chat.** OAuth starts in Studio's UI, and `request_mcp("jira")` raises a card.

## Non-goals

- **A tamper-proof lock inside the VM.** Agents have root (`docs/architecture.md:39`), so `/etc` files
  only shut the harness's own add-server paths. The boundary is the gateway, which serves a computer
  only its assigned servers, and the vault, which holds every token.
- **Stopping an agent from running its own MCP server in its computer.** That's a program in the VM,
  under the VM's network rules, and it exposes nothing new.
- **Also out:** moving Studio's own `studio` server (`studio-agent mcp`) to HTTP; resources, prompts,
  sampling and elicitation at first (D7); hosting servers for anyone but the user; embedding ToolHive
  or Docker's MCP Gateway (last section).

## What exists and is reused

| Piece | Where | Used for |
|---|---|---|
| Virtual hosts: the environment's CA, HTTPS only, the authenticated sandbox passed in | `gateway.VirtualHost`, `internal/gateway/virtual.go:18-23, 37-39` | `mcp.studio.internal` |
| The integration seam: routes, approval kinds, tools, jobs | `integrations.Integration`, `internal/integrations/integrations.go:138-144` | one `mcp` integration |
| Exact approvals, outcomes, `studio wait` | `Store.RequestExactApproval` `internal/store/network.go:355`; `ApprovalKind.Outcome` `integrations.go:96-99`; `docs/agent-cli.md:100-125` | the review queue |
| Studio-only secrets | `Secret.StudioOnly`, `internal/store/secrets.go:28-30` | header secrets, OAuth tokens |
| Placeholder swap (Basic too), masking, 401 reports | `internal/gateway/intercept.go:336, 521, 621, 310` | placeholder mode in brokers |
| Public-only dialer | `gateway.DialPublic`, `internal/gateway/gateway.go:647` | upstreams, OAuth discovery |
| stdio over vsock, process group killed on close | `Hub.OpenACP` `internal/agentchan/acp.go:20`; `internal/guest/acp.go:34-55` | the model for `KindMCP` |
| Loopback dial into a VM | `Hub.DialTCP`, `internal/agentchan/hub.go:777` | HTTP packages, paste-back |
| A second kind of VM; install-time hosts | `Manager.provision` `internal/sandboxes/browser.go:136`; `Request.Preapproved` `internal/policy/policy.go:95-98` | the broker VM |
| Config pushed on connect and on change | `Manager.Configure` `internal/sandboxes/config.go:37`; `SetCredentialConfig` `:31` | harness entries |
| Ephemeral sessions, live view, localhost forwards | `docs/browser.md:122-160, 766-811`; `DialForward` `internal/browser/forward.go:75` | OAuth in a broker |
| Host-side token refresh | `login.Service.refreshDue`, `internal/login/refresh.go:132` | OAuth refresh |

## Architecture

```
 computer VM (agent is root)          Studio host                               outside
 +---------------------------+        +------------------------------------+
 | claude / codex / opencode |  TLS   | gateway -> mcp.studio.internal     |
 | entries from /etc:        |------->|  mcp integration:                  |  HTTPS
 |  https://mcp.studio.      |  via   |  MCP server -> gate -> MCP client -+---------> remote server
 |  internal/jira (no auth)  |  SOCKS |  pinned tools, approvals, vault    |
 +---------------------------+        +-----------------+------------------+
                                                        | vsock stdio stream
                                      +-----------------v------------------+
                                      | broker VM "mcp-jira": stdio server |---> API hosts, by the
                                      | pinned package, value/placeholder  |     broker's rules
                                      +------------------------------------+
```

### Studio is the MCP client

Studio could forward the agent's HTTP and add a header. Instead it terminates MCP on both sides (D1):
it is the server towards the agent, the client towards the upstream, and the gate sits between them.

- **Protocol eras.** Harnesses and upstreams each speak 2025-xx (`initialize`, `Mcp-Session-Id`) or
  2026-07-28 (stateless, `server/discover`). Termination translates between them.
- **No token passthrough.** The agent's `Authorization` is never forwarded. The upstream token comes
  from the vault.
- **One shape.** stdio and remote servers look the same to the gate, the pinning and the cards.
- **Pinned lists.** Studio answers lists from the pinned list. A broker doesn't start for a list, and a
  changed list never reaches the agent unreviewed.

The cost is that Studio implements whatever it forwards, so tools come first. Spike S-M4 decides
between `modelcontextprotocol/go-sdk` and a hand-written subset. Studio has no MCP library today;
`internal/agentcall/mcp.go` is a hand-written precedent.

### Addresses

A server is at `https://mcp.studio.internal/<slug>`. The slug matches `^[a-z0-9][a-z0-9-]{0,31}$` and
is also the harness's server name.

- **Not `http://mcp.studio/jira`.** Studio's services are names under `studio.internal`
  (`internal/dnsproxy/dnsproxy.go:604`) and answer HTTPS only. Claude's `managedMcpServers` takes
  `https://` only too.
- **One host, a path per server.** That's one `VirtualHost`, whose `Name` is matched exactly
  (`virtual.go:28-31`). Per-server endpoints keep tool names natural (`mcp__jira__create_issue`) and
  let harnesses turn servers off one by one. An aggregate endpoint with `list_changed` would avoid
  restarts but makes Studio rename tools; that can come later.
- **Errors.** A server that isn't assigned answers with an MCP error that points at `request_mcp`.
  There's never a 401 with `WWW-Authenticate`: every harness would start its own OAuth flow, and
  Codex's can't be turned off. The agent gets "Jira needs a sign-in in Studio" instead.
- **Dropped headers:** the agent's `Authorization`, `Cookie` and `Mcp-Session-Id` (Studio keeps its
  own sessions), and the hop-by-hop headers.

### Getting entries into the harnesses

**New: system files.** Home files are written as the agent user beneath the home
(`docs/harnesses.md:21-26`), so they can't reach `/etc`.

- `agentproto.Config` (`internal/agentproto/proto.go:81-87`) gains `System []SystemFile{Path, Content}`.
- The guest's `applyConfig` (`internal/guest/config.go`) writes them as root, mode 0644, atomically,
  and only to a fixed list of exact paths. It removes a file once the file drops off the list.
- The `mcp` service supplies them to `Configure`, as credentials do. Every computer gets all three
  harnesses' files, and an older guest shows **Restart to apply**.

| Harness (pinned) | Entries | Lock |
|---|---|---|
| Claude Code 2.1.325 | `/etc/claude-code/managed-settings.json`: `managedMcpServers: {jira: {type: "http", url}}`, `env.MCP_TOOL_TIMEOUT` | same file: `allowedMcpServers` = `serverCommand` for `studio-agent mcp` and `studio-agent claude-permission`, no `serverUrl` (S14: with it, an `--mcp-config` entry can take a managed server's name); `allowManagedMcpServersOnly: true` |
| Codex 0.162.1 | `/etc/codex/config.toml`: `[mcp_servers.jira] url`, `tool_timeout_sec`, `default_tools_approval_mode` | `/etc/codex/requirements.toml`: `identity.url` per server; for `studio`, `identity.command` in the matcher form (`executable`, `args = [{match = "exact", value = "mcp"}]`), since the plain form checks only the executable (S14). The user layer still wins per field for headers and timeouts |
| OpenCode 2.4.5 (stage 0b) | `/etc/opencode/opencode.json`: `mcp.jira = {type: "remote", url, enabled: true, oauth: false}` (2.x reads it as `mcp.servers.jira`) | the same file's `policies`: `{action: "mcp.use", resource: "*", effect: "deny"}`, then an `allow` per Studio server; project and user config can't widen them (S13) |

Before stage 0b the base image pinned `opencode-ai` 1.18.35. The S-M3 source read found that
1.18.35 already reads `/etc/opencode/opencode.json` as its highest layer below macOS MDM and takes
`oauth: false`, but its layers are deep-merged, so project config can still add servers. The lock is
the `mcp.use` policy in 2.2.3+, so OpenCode moves to 2.x first (D10, stage 0b). `mcp.use` is a
`policies` action, not a key under `mcp`: `mcp: {use: …}` would be read as a server named `use`.
Policies resolve by document, the earliest wins, and within a document the last matching
statement wins. 2.4.5 hardcodes `/etc/opencode` (`systemDirectory()` in
`packages/core/src/config/discovery.ts`), with no environment override. Spike S13 (docs/spikes.md)
tested the lock under a bwrap overlay of `/etc`: a project `opencode.json` that added a server and
allowed `mcp.use` for everything lost the server.

**Claude Code: why not `managed-mcp.json`.** Today Studio's server reaches Claude three ways:

- the TUI runs `claude --mcp-config ~/.claude/studio-mcp.json` (`internal/harness/claude.go:96-101`);
- the ACP adapter gets it in `session/new` (`claude.go:131-135`);
- the subscription shim loads a per-session plugin with `studio` and its permissions server through
  `--plugin-dir` (`internal/claudeacp/plugin.go:21-45`, `claudeacp.go:735`).

Per the Claude Code docs (not run here), the exclusive `managed-mcp.json` makes `--mcp-config` exit at
startup. It also stops plugin servers, so subscription chats would lose Studio's tools and permission
prompts. The allowlist keeps all three paths, because their commands are on it.

S14 confirmed it: the allowlist filters `--mcp-config` and plugin servers, and `serverCommand` matches
despite the plugin's env. ACP `session/new` servers reach Claude as `--mcp-config` and weren't run.

**TLS and approval modes.** Node trusts the CA through `NODE_EXTRA_CA_CERTS`; Codex takes
`CODEX_CA_CERTIFICATE` or `SSL_CERT_FILE` (S14); Bun beyond `NODE_EXTRA_CA_CERTS` is unverified. Claude already runs in `bypassPermissions` (`claude.go:37`). Codex's
`default_tools_approval_mode` is set so it doesn't prompt next to Studio's card (the exact semantics
are unverified). The managed instructions block lists the assigned servers and `request_mcp`.

**Restart to apply.**

- An unassigned server stops at once: its endpoint refuses. A new one needs a reload: Codex has to
  restart; Claude's TUI reloads on its own within seconds, but `claude -p` (subscription chats and
  the ACP adapter) doesn't (S14); OpenCode is unverified.
- Studio records a hash of each session's MCP set when the session starts. When it differs, the
  computer and its threads show **Restart to apply**.
- The button restarts idle chat agents. A TUI restarts only on a click on that session.

### Remote servers

- **The path of a call.** Studio answers `initialize`, `server/discover` and `tools/list` from the
  pinned list. A `tools/call` passes the gate, then goes upstream over Streamable HTTP, or over
  HTTP+SSE when Studio detects the old transport.
- **Dialing and auth.** Dials follow a sandbox's rules: public addresses through `DialPublic`, private
  ones only through the Local network and This machine lists (`docs/network.md:494-581`; unverified
  for Studio's own dials). The auth header comes from a studio-only secret, or from an OAuth token
  (stage 4).
- **Answers.** Results come back with secret values masked, capped at 256 KiB. An upstream 401 raises
  `mcp.login` (or the secret's update card) and returns an MCP error.
- **Sessions.** There's one upstream client per server and computer, so server-side state never
  crosses computers.

### stdio servers: the broker VM

**One broker VM per installed stdio server** (D2), shared by the computers it's assigned to.

- **What it is.** A sandbox row of the new kind `mcp-broker`, named `mcp-<slug>`, with no teammate,
  hidden from the sandbox API like the system VMs.
- **Why per server.** A compromised server sees only its own secret, rules and token files, and
  deleting the server deletes its VM. One VM per environment would put every token next to every
  package.
- **Image.** The base image (Debian, Node 24, python3, Docker, mise; `images/base/Dockerfile`), with uv
  added through mise, pinned, at install. No new image to publish.
- **Resources.** 1 CPU and 1 GiB; 2 GiB for OCI.
- **Lifecycle.** The install job creates it, then stops it. The first `tools/call` that needs it
  starts it; a list never does. It stops after 10 idle minutes, like the browser VM. **Reinstall**
  rebuilds its home disk.
- **Processes.** One per computer that uses the server. Each stops after 10 idle minutes, under a cap
  the build sets (start at 8).
- **Carrying stdio: `KindMCP`, a new stream kind modeled on `KindACP`.**
  - Studio sends `StartMCP{Server, Command, Env, Dir}`, then speaks newline JSON-RPC over vsock.
  - The guest kills the process group when the stream closes, and caps stderr into a log on the
    server's page. There's no chat ID, and the cap is its own.
  - Env values may be secrets. ACP admits only `[A-Za-z0-9._/-]` (`guest/acp.go:31`) and passes env on
    argv (`acpArgs`, `:57`). `KindMCP` uses `exec`'s environment instead.
- **No stdio→HTTP bridge in the VM.** It would add a hop, a listening port and a process to supervise.
  Packages that serve HTTP themselves (`http://localhost:{--port}/mcp`) are reached with `DialTCP`,
  through the remote client.

| `registryType` | Install (network on, during the install job only) | Pin | Run (no registry access) |
|---|---|---|---|
| npm | `npm install --prefix ~/mcp/<version> <id>@<version>` | lockfile integrity | `node` on its bin, never `npx -y` |
| pypi | `uv venv` + `uv pip install <id>==<version>` | wheel hashes | the venv's entry point |
| oci (3b) | `docker pull <image>@<digest>` | `sha256:` digest | `docker run -i --rm --pull=never <image>@<digest>` |
| nuget, mcpb, cargo | not supported at first (D9) | | |

During the install job the registry's hosts are `Request.Preapproved`, as in template builds.
`server.json` versions are exact by schema. OCI tags can move, so Studio resolves
the digest when the form reads the source, and the install pulls that digest (stage 3b, as built).

### Companion programs in the broker

Some local servers are only a client of a daemon of their own, which holds a login, a database or
an index (built 2026-12-07; [mcp.md](../mcp.md#companion-programs)). A package server may run up
to 4 companion programs beside its processes, in the same broker. The broker's principles hold:

- **Pinned, fetched at install time.** A companion is another program of the server's own
  package, which the package's pin covers, or an https download pinned by SHA-256: one the user
  gives, one a checksum file lists, or else the first install's, as PyPI's files are. The download
  is part of the install: its hosts, and those it redirects to, are allowed then and only then.
  The result lives in the server's root-owned directory, and `.studio-install.json` records it, so
  the guest runs only recorded programs.
- **Secrets in env.** A companion's env follows the server's rules: secrets from the vault, in the
  environment and never on a command line, and no names the guest owns. A value pasted for a
  companion goes into a studio-only secret Studio keeps for the server, as a secret field's does:
  an environment secret would reach every computer as a placeholder, sent on toward its hosts.
- **The agent never reaches inside.** A companion's terminal is for the user, on the server's
  page, behind the login window's step-up tier: it shows the program's screen and passes keys to
  it, for a QR code or a pairing code, and is never a shell. Computers reach the server's tools
  only, as before.
- **Lifecycle.** "With the server" companions start and stop with the broker. "Keep running" keeps
  the broker up and starts it again after Studio restarts, for a daemon that must stay connected.
  Out of scope: companions of container images and of remote servers, and per-computer companions.

### Broker network

- **Rules first.** After install, rules scoped to the broker (`Rule.SandboxID`,
  `internal/store/network.go:84-104`) decide. A host no rule covers raises the existing `network` card,
  naming "Jira MCP", and the first call may wait on it for up to 60 s.
- **No level, curated list or reviewer** (D6). Brokers ask for every host no rule covers.
- **Rules offered at setup.** Hosts a template lists, or a publisher put in `server.json` `_meta`
  (ToolHive's convention), show up as rules to tick.

### Secrets

1. **Remote: Studio holds the secret.** It's a studio-only secret and never enters a VM.
2. **stdio, the value in the broker** (the default, in the user's order). It's an env var set at
   process start over vsock. No computer can reach a broker, which only its own channel does, and the
   broker reaches only its rules' hosts.
3. **stdio, a placeholder** (a switch per server, on for tested templates).
   - The env holds the placeholder, scoped to the broker and bound to the API host. The gateway swaps
     it in headers (Basic too), path and query, masks responses and reports 401s, as it does today.
   - It fails where a client signs with the value or checks its format. Placeholders are `studio-`
     plus 32 base32 characters (`internal/secrets/vault.go:562-567`; `docs/design/credentials.md`).
   - It also lets Studio refresh an OAuth token without restarting the server.
4. **stdio, a write-gated placeholder** (stage 6).
   - GET and HEAD get the value freely. Other methods get it only while an allowed `tools/call` runs on
     that process. A write outside any call is refused and logged.
   - **Exact mode** (experimental) holds each write made during a reviewed call, shows it on the card,
     and releases the value only for the request whose hash the user approved. Upstream clients may
     time out (httpx defaults to 5 s), and it fits only servers that make one predictable write.
   - Remote servers have this for free: the approved `tools/call` is the write.

### The approval proxy on `tools/call`

- **Policy per tool.** **Allow** forwards the call, **Review** raises a card, and **Off** leaves the tool
  out of the list and refuses its calls.
- **Defaults at setup.** Setup shows every tool's full description. `readOnlyHint: true` preselects
  Allow ("the server says read-only"); the rest start at Review. Annotations are hints by the spec, so
  they only set defaults and card text.
- **New and changed tools start at Review** (D5, the user's choice). A tool that's new, or changed
  since it was last seen, is listed at once with the policy Review, so every call raises a card. An
  `mcp.tools` card shows the diff, and can turn the tool Off. Descriptions do reach the model at list
  time ("line jumping"); the full description on the call card and the diff card are what a person
  sees of that.
- **A review is an `mcp.call` approval** through `RequestExactApproval`, with subject
  `<slug>/<tool>/<16 hex of sha256(canonical args)>` and payload `{mcp, tool, toolHash, arguments,
  computer, chat}`. Different calls are different cards; a retried identical call only raises
  `attempts`.
- **Hold, then queue** (D4).
  - The request is held for up to 30 s, below the tool timeouts Studio injects. Decided in time, the
    agent gets the real result.
  - Otherwise it gets a normal result: "Queued for review (approval `<id>`); `studio wait <id>` prints
    the result."
  - On Allow, Studio runs exactly that call, and `Outcome` hands the result to `approval_status` and
    `studio wait`. On Deny, the agent gets an `isError` result with the note.
- **Card actions:** Allow once, Always allow this tool (`remember`, as in `browser.action`), and Deny
  with a note.
- **Logs.** Allowed calls go to a capped log on the server's page. Reviews show in Activity.
- **2026-07-28 headers.** `Mcp-Method` and `Mcp-Name` are checked against the body (`-32020
  HeaderMismatch`) and set upstream by Studio.

### Pinning

**What Studio pins, per server:** the `server.json` it installed from; the artifact (lockfile
integrity, wheel hashes or OCI digest); and each tool's definition (name, title, description, schemas,
annotations), with a hash.

**How changes surface.** The upstream list is re-read on connect, on `list_changed` and when `ttlMs`
runs out. A difference raises an `mcp.tools` card with a diff, drawn by `@pierre/diffs`, and sets the
changed tools back to Review, even ones that were Allow. A removed tool goes at once.

**The limit.** Pinning catches changed descriptions, not changed behavior. A tool poisoned in the first
list is shown in full at setup instead.

### OAuth, in the user's order

**Path 1: Studio-side, for remote servers that follow the MCP auth spec.**

- **Discovery.** It starts from a 401 that Studio gets at **Test connection** or **Sign in**, never
  from an agent. Studio reads RFC 9728, then RFC 8414 or OIDC, always via `DialPublic` and https. It
  checks `iss` (RFC 9207), uses PKCE S256, and sends `resource` as the canonical server URI. Scopes
  come from `WWW-Authenticate` or `scopes_supported`.
- **Client registration**, in order: pre-registered (Studio's own apps, D11, or the user's client ID);
  CIMD (D11); DCR with `application_type: native`; asking the user.
- **Redirect.** To `http://127.0.0.1:<port>/oauth/mcp/callback` on Studio. From another machine,
  paste-back finishes the sign-in.
- **Keeping the token.** A job like `refreshDue` refreshes it. A failure raises `mcp.login`. A 403
  `insufficient_scope` asks for the old scopes plus the new.
- **Handing it over.** A Studio-side token can also feed a stdio server's env, best as a placeholder.
- **Confused deputy.** Only a click in Studio starts a flow. `state` is single-use and bound to the
  server and the attempt, and the redirect URI must match exactly.

**Path 2: stdio servers with their own browser login.**

- **The URL.** In the broker, `BROWSER` and an `xdg-open` stand-in run `studio-agent open-url`, which
  sends the URL over the call socket. Studio takes it only during a login attempt the user started in
  the last 10 minutes. It must be https, on a public host, without userinfo, and it never reaches a
  shell (CVE-2025-6514).
- **Where it opens** (D12): an ephemeral session in an environment-level login browser VM that no agent
  drives. Its localhost forwards point at the broker, so `http://localhost:<port>/callback` reaches the
  server's listener. That needs a `DialForward` variant, since today only a teammate's agent sandbox
  qualifies (`forward.go:68-70, 90-94`).
- **Egress.** Requests go through `network.request`. The authorize host and its redirects get rules
  that expire with the attempt (`Rule.ExpiresAt`).
- **Clearly Studio's own.** It's a modal that only a click in Studio opens, "Sign in to Jira · Studio",
  showing the page's real host in Studio's frame. Agent pages only appear inside a computer's screen.
  Closing it ends the session and its tmpfs profile.
- **Why not Chromium in the broker.** The browser VM already has live view, input filtering, ephemeral
  profiles and per-request egress.

**Path 3: paste-back, for passkeys, device trust and bot checks.**

- The dialog offers **Open in my browser**. The user's browser ends on
  `http://localhost:<port>/callback?...`, which usually fails to load, and the user pastes that
  address into Studio.
- Studio checks the host, port, path and `state`, then replays the address into the broker with
  `DialTCP`. For path 1, it redeems the code itself.
- This is the subscription login's pasted-code pattern (`docs/teammates.md:76-128`). The dialog warns
  that a program on that port of the user's machine would get the code.

**Token storage, per server and user.** Studio has one user, so "per user" means per environment.

- **Path 1:** a studio-only secret `MCP_<SLUG>_LOGIN` holding the tokens, expiry, issuer, client ID and
  scopes, like the ChatGPT login (`docs/teammates.md:105`).
- **Paths 2 and 3:** the server's own files on the broker's persistent home disk, one per server.
  **Sign out** deletes them.
- **Per-teammate accounts** come later (D8).

## Data model

Migration 078, or whatever number is next. Every table cascades from `environments`.

| Table | Columns | Notes |
|---|---|---|
| `mcp_servers` | `id`, `environment_id`, `slug`, `title`, `source` (template/registry/custom), `server_json`, `target` (`remote:<i>`/`package:<i>`), `field_values` (non-secret JSON), `auth` (none/header/oauth-studio/oauth-broker), `secret_mode` (value/placeholder/gated), `assign_all`, `status` (installing/ready/failed/needs-login/off), `status_note`, `artifact`, `broker_id`, timestamps | `UNIQUE(environment_id, slug)`. `server_json` is the file installed from, `_meta` included; `latest` is never resolved again. |
| `mcp_secret_refs` | `mcp_id`, `field`, `secret_id` | `ON DELETE RESTRICT`, so the secrets page names the server that uses a secret |
| `mcp_assignments` | `mcp_id`, `sandbox_id` | used only when `assign_all` is 0; forks and copies inherit the rows |
| `mcp_tools` | `mcp_id`, `name`, `def`, `def_hash`, `policy` (allow/review/off), `state` (seen/changed/removed), `seen_at`, `changed_at` | a `changed` tool is listed at Review until its card is read |
| `mcp_calls` | `id`, `mcp_id`, `sandbox_id`, `chat_id`, `tool`, `args_hash`, `decided_by`, `status`, `ms`, `at` | kept 7 days, at most 5,000 rows per server |

- **`assign_all`** covers every agent and plain computer, present and future. Browser, build, system
  and broker VMs never count.
- **The broker kind** is `store.SandboxKindMCPBroker = "mcp-broker"`. It's kept out of `IsSystemKind`,
  because system kinds get a fixed host list and no cards.
- **The package** is new: `internal/mcp`, whose `mcp.Service` implements `integrations.Integration`
  with the route `mcp.studio.internal`; the approval kinds `mcp.call`, `mcp.tools`, `mcp.connect` and
  `mcp.login`; the tool `request_mcp`; and jobs for token refresh, idle stops, the registry cache and
  pruning `mcp_calls`.

```go
type Policy string // "allow" | "review" | "off"

type ToolDef struct {
    Name, Title, Description  string
    InputSchema, OutputSchema json.RawMessage
    Annotations               *Annotations // hints only
}

// Upstream reaches one server for one computer: over HTTP, or over a KindMCP stdio stream.
type Upstream interface {
    ListTools(ctx context.Context) ([]ToolDef, error)
    CallTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error)
    Close() error
}
```

## API and events

Under `/api/environments/{env}`:

- `GET|POST /mcp`: list, or create from a template ID, a registry name and version, or custom JSON,
  with field values.
- `GET|PATCH|DELETE /mcp/{id}`; `PUT /mcp/{id}/assignments {all, sandboxIds}`.
- `GET /mcp/{id}/tools`; `PATCH /mcp/{id}/tools/{name} {policy}`.
- `POST /mcp/{id}/test` connects and lists the tools. `POST /mcp/{id}/install` installs again.
- Sign-in: `POST /mcp/{id}/login` returns `{attempt, url, mode}`;
  `POST /mcp/{id}/login/{attempt}/paste {url}` takes a pasted address; `DELETE /mcp/{id}/login` signs
  out. The callback is `GET /oauth/mcp/callback`, on Studio's own listener.
- `GET /mcp/{id}/calls`, and `GET /mcp/{id}/log` for install output and stderr.
- Stage 1 added `POST /mcp/parse`, which reads custom JSON for the form without storing it, and
  `GET /sandboxes/{id}/mcp`, which says whether a computer needs **Restart to apply**
  ([mcp.md](../mcp.md#api-and-events)).

Elsewhere:

- `GET /api/mcp/registry?search=&cursor=`: Studio's cached registry client, which needs at least 3
  characters and refreshes with `updated_since`. The browser never calls the registry itself.
- `GET /api/mcp/templates`.
- Decisions use the existing decide endpoint, with `remember` on `mcp.call` and `mcpId` on
  `mcp.connect`.

**Events.** A new `events.TopicMCP` (`internal/events/events.go:8-34`), with the server as `ID`.
Approvals stay on `TopicApprovals`.

## UI

- **Settings → MCP servers.** One row per server: its state (Ready, Installing, Needs sign-in,
  Failed), where it runs (Remote, or Broker with the version), how many computers have it, and the
  last day's calls. It uses the Pixel/Quiet tokens.
- **Add MCP server.** Three tabs: **Templates**, curated and tested (GitHub, Atlassian, Linear, Sentry,
  ...); **Registry**, a search; and **Custom JSON**, for a `server.json` or a Claude-style `mcpServers`
  entry, which Studio converts.
- **The form, built from `server.json`.**
  - Choose a remote or a package; remote is preselected.
  - Fields come from `environmentVariables`, `headers` and `variables`. `isSecret` picks or creates a
    secret, `choices` makes a select, `format` sets the input type, a fixed `value` is hidden, and
    `isRequired` validates.
  - A package shows its exact command, its pinned version and the hosts to allow. A remote without
    secret headers offers **Sign in** instead.
- **Tools step.** Full descriptions and annotation badges, with an Allow / Review / Off switch per tool.
- **Assign step.** **All my computers** is on by default. Otherwise, checkboxes by teammate, plain
  computers included. The same control is on the server's page and in each computer's settings. A
  change puts the **Restart to apply** chip on the computers it affects.
- **Connect card** (`mcp.connect`): "Iris asks for Jira on blub: *reason*". It offers **Give access**
  for an existing server or **Set up Jira** (the dialog, prefilled), **Sign in** when needed, and
  **Not now**.
- **Call card** (`mcp.call`): the tool, server, computer and chat; the arguments as a tree with long
  strings folded; the tool's description. Then **Allow once**, **Always allow this tool**, and
  **Deny** with a note.
- **Tool-change card** (`mcp.tools`): added, changed and removed tools, with diffs. They're already
  listed at Review; the card offers **OK**, **Turn off** per tool, and **Allow** for a tool marked
  read-only.
- **Sign-in dialog:** see path 2, with paste-back as the fallback.

## Build stages

Each stage ships on its own, without a flag. Sizes are rough: agent days, and lines including tests.

**Stage 0: spikes (2–3 days).** Results go to `docs/spikes.md`. S-M4 is done (below); S-M1 to S-M3
were cut short by a full host disk and run again with stage 0b.

- **S-M1, Claude Code.** The allowlist and `managedMcpServers` against `--mcp-config`, `--plugin-dir`
  and ACP; hot reload.
- **S-M2, Codex.** The `/etc` layers, requirements and approval mode; CA trust for Rust and Bun.
- S-M1 and S-M2 ran on the host as **S14** (docs/spikes.md): bwrap over `/etc`, a fake model and a
  stateless go-sdk endpoint. The table above follows its results; port 443, a VM and ACP
  `session/new` are still open.
- **S-M3, OpenCode 1.18.35.** Remote entries, `OPENCODE_CONFIG_CONTENT`, `oauth: false`.
- **S-M4, the MCP library: done, use go-sdk v1.9.0.** It speaks 2024-11-05 through 2026-07-28, as a
  server and as a client, and its client falls back from `server/discover` to `initialize` for old
  upstreams. stdio over any `io.ReadWriteCloser` works (`IOTransport`). A proxy keeps unknown schema
  keys, `_meta` and `structuredContent`. Two settings matter: the agent-facing handler must be
  `Stateless: true`, the only mode that serves both eras on one URL (it never sends `Mcp-Session-Id`, so
  S-M1 to S-M3 check the harnesses accept that), and `DisableLocalhostProtection: true`, since the
  gateway serves virtual hosts on the sandbox's connection. It adds about 2.5 MB to the binary.

**Source reads for S-M1 to S-M3** (2026-12-05, without a VM; they still run for real with stage 0b):

- **Claude Code 2.1.337's binary** agrees with the docs: with `managed-mcp.json` present, every
  `--mcp-config` server is refused, and `--strict-mcp-config` too. So no `managed-mcp.json`. Still
  open: whether the allowlist filters `--mcp-config` and `--plugin-dir` stdio servers, whether a
  `serverUrl` pattern matches, hot reload, a server that sends no session ID, and ACP `session/new`.
- **Codex 0.162.1** speaks 2025-06-18 `initialize`; 2026-07-28 sits behind `features.mcp_2026_07_28`,
  off by default. That's fine against the stateless endpoint. `requirements.toml` `identity.url` pins
  the exact URL (headers stay free), and `identity.command` compares only the executable, not its
  arguments. CA trust: `CODEX_CA_CERTIFICATE`, then `SSL_CERT_FILE`, then the system roots.
  `default_tools_approval_mode` takes `auto`, `prompt`, `writes` or `approve`; under Studio's
  `approval_policy = "never"` every mode is auto-approved already, so write `approve`.
- **OpenCode 1.18.35** reads `/etc/opencode/opencode.json` as its top layer, above
  `OPENCODE_CONFIG_CONTENT`, and remote entries take `oauth: false`. Set `timeout` explicitly: its
  default is 5000 ms.
- **go-sdk:** `AddTool` panics when an upstream schema isn't `type: "object"`. So Studio serves the
  pinned list and the gate from `AddReceivingMiddleware`, which passes definitions through verbatim in
  both eras. `internal/agentcall/mcp.go` stays hand-written.

**Stage 0b: OpenCode 2.x** (D10; about 1 week). The image moves from `opencode-ai` 1.18.35 to the
current 2.x (at least 2.2.3). The plugin, ACP and compaction (`internal/harness/opencode.go`, the
OpenCode plugin, chat compaction) are ported and live-tested, and it ships as its own release before
stage 1. Ported to 2.4.5 on 2026-12-05 and tested on the host against a fake endpoint (S13); the
image build and a run in a VM are still open.

**Stage 1: remote servers with a static header secret** (about 2.5 weeks; ~5k lines of Go, ~1.5k of TS).

- **Ships:** `internal/mcp` with the header from a studio-only secret; pinning and policies; the
  `mcp.call` and `mcp.tools` cards with hold-then-queue; system files and the three renderers, with
  Restart to apply; the registry page with Custom JSON, the form and assignments.
- **Reuses:** VirtualHost, approvals, the vault, `Configure`, `studio wait`, `@pierre/diffs`.
- **New:** `Config.System` and its guest allowlist; the MCP server and client; the tables, API and UI.
- **Go tests:** a fake upstream (httptest) in both eras and on old SSE; `Authorization` and cookies are
  never forwarded; no 401 reaches the agent; policies, with changed tools back at Review; hold, queue,
  `Outcome` and merged retries; golden files for the `/etc` output; `applyConfig` refuses paths off the
  list.
- **e2e:** a fake upstream in `internal/e2e`. Add it from Custom JSON, assign it, have the scripted
  agent call a tool, allow the card and see the result. Then the diff card.
- **Live (dry run only):** a fake upstream on the host, under This machine. A real Claude Code chat
  calls `echo` and gets the approved result, and a Codex session lists the tools.

**Stage 2: `request_mcp`, templates, registry search** (about 1 week; ~1.5k lines of Go, ~1k of TS).

- **Ships:** `request_mcp(name, reason)` (an `integrations.Tool`) and `studio mcp request`; the
  `mcp.connect` card; templates for remote API-key servers (which servers take a plain key is checked
  per template); the registry tab.
- **Reuses:** the call channel, approvals, `studio wait`. The tool list is compiled into the guest
  (`internal/agentcall/mcp.go:78`), so a VM gets the tool when it restarts.
- **Why here:** it's small, it needs only stage 1, and it spares a trip to Settings.
- **Tests:** Go for name matching and decide; e2e and live for ask, card, Give access, Restart to apply.
- **Built** 2026-12-05 (docs/mcp.md#asking-for-a-server). Templates checked against each provider's
  docs: GitHub, Linear, Sentry, Notion, Stripe, Context7, Hugging Face, Cloudflare, Supabase, Neon, Exa,
  Firecrawl, Tavily. Left out for stage 4: Atlassian Rovo (an API token works only as Basic
  `email:token` and when an admin allows it; otherwise OAuth) and Vercel (OAuth only). Browserbase takes
  its key in the URL's query, which Studio refuses. No live test yet.

**Stage 3: stdio servers in brokers** (about 2 weeks; ~4k lines of Go).

- **Ships:** the `mcp-broker` kind; pinned npm and PyPI installs; `KindMCP` with a process per
  computer; learned broker rules; the value and placeholder modes. OCI follows in 3b (below).
- **Reuses:** `provision`, `Preapproved`, the network cards, placeholder swapping.
- **Tests:** Go for runner command lines, pins, `StartMCP` checks, and levels not applying to brokers;
  e2e with a scripted stdio server in the fake guest; live: install a small npm server, approve its
  host, call a tool, check the pin.
- **As built, server side** ([mcp.md](../mcp.md#local-servers)). Where it differs from the above:
  - The install goes to `/opt/mcp/<slug>` on the root disk, not `~/mcp/<version>`. It survives a stop,
    as `/opt/mise` does, and becomes root's after the install, so a process can't change its own
    program. Processes run in `~/mcp/<slug>/<computer>`, and `StartMCP` has no `Dir`.
  - **Reinstall** installs again in the same VM rather than rebuilding its home. A broker's learned
    rules go with its sandbox row, so a new VM would ask every card again. Deleting the server removes
    the VM.
  - Placeholder mode is per secret field, with the hosts it's bound to, not a switch per server. One
    server can send one key in a header and sign with another.
  - A secret never goes on a command line: a `server.json` argument with `isSecret` is refused, and a
    Claude-style entry's literal env values all become secret fields.
  - A PyPI reinstall must find no file the first install didn't pin; a file taken down since is fine.
  - npm runs install scripts (no `--ignore-scripts`), as many packages need them. They run in the
    broker, which reaches only the registry without a card.
  - A broker's card makes a rule for the broker alone, whatever scope the decision names.
  - Lists never start a broker, and a test does. A setup answers 201 at once, as `installing`.
  - uv comes through mise (0.13.13 since a release needed Python 3.14), whose checksum mise checks;
    a Python the image lacks comes from uv (docs/mcp.md#local-servers).
- **UI** (with stage 2's Add server): any of its three tabs takes a package, registry entries with npm
  or PyPI packages included. The form shows the command and a mode per secret field; the page has an
  Install section with **Reinstall** and the log.

**Stage 3b: container images** (built 2026-12-19; [mcp.md](../mcp.md#container-images)). What was
open, and how it was decided:

  - **Studio writes the `docker run`.** An entry's runtime arguments are read option by option into a
    small typed struct (`agentproto.MCPImage`), which the guest checks again. An option that widens
    the container's reach, or that Studio doesn't know, makes the package unusable and says why. It
    isn't dropped in silence, as the server would then fail in a way nobody can explain. The VM
    would hold a privileged container too, but the binds, sockets and ports such options name don't
    exist there, so the server wouldn't work.
  - **The digest of the architecture's manifest is the pin,** not the index's. The install pulls it
    by digest, so the registry can't answer with something else, and the guest records Docker's ID.
  - **Persistence is volumes only.** `-v name:/path` and the image's `VOLUME`s are kept and shared by
    the server's processes; a host folder is refused, as no path of the user's exists in the VM.
    Nothing else is kept, and the form says so before the setup.
  - **The same tag only,** at first. Since 2026-12-26 a check also compares version tags, but only
    those written alike, as publishers follow no common rule ([Updates](../mcp.md#updates)).
  - **An update keeps the old image until the new one is there,** unless the disk has no room for
    both. npm and PyPI servers update too since 2026-12-26: a version that
    fails is undone by installing the old one again.
  - **npm and PyPI stay the default** when an entry has both: their broker is half the size and their
    sign-ins reach the card.
  - **Seen in the registry** (2026-12-18, about 25 000 entries): 140 OCI packages, all with a tag in
    `identifier`; 119 over stdio, 21 over HTTP, which stay unsupported. Most come from GitHub's
    registry, then Docker Hub and Quay, whose blob hosts Studio knows; another's are found by asking.
  - **Not run for real yet:** a pull and a container in a real broker VM, the CA inside images of
    other publishers, and Docker's image IDs with its containerd store. The live test of the next
    release's dry run pulls the reference server's image and calls it.

**Stage 4: Studio-side OAuth** (about 1.5 weeks; ~2.5k lines of Go).

- **Ships:** discovery, registration without the outward-facing steps, the loopback callback, refresh,
  step-up, `mcp.login`, and paste-back for path 1.
- **Reuses:** studio-only secrets, `DialPublic`, the `refreshDue` pattern. **New:** the OAuth client.
- **Tests:** Go against a fake authorization server (a wrong `iss`, a private `resource_metadata`, a
  reused `state`, an inexact redirect); e2e for the dialog; live against a public server only with the
  user's OK.
- **Built** 2026-12-05 ([mcp.md](../mcp.md#signing-in)), with an Atlassian template; no live test
  yet. Where it differs from the plan above:
  - `auth` is `oauth`, not `oauth-studio`; stage 5 can name its own value.
  - The state and its tokens: a table `mcp_oauth` per server, the tokens in one studio-only secret
    `MCP_<SLUG>_LOGIN`, a user's client secret in `MCP_<SLUG>_CLIENT_SECRET`.
  - Studio's session cookie is SameSite=Strict, so the provider's redirect back doesn't carry it.
    The callback is outside `/api`, and a SameSite=Lax cookie that Sign in sets binds the state to
    the browser; a paste is bound to the attempt and the Studio session instead. The redirect URI
    is `http://<the browser's host>/oauth/mcp/callback`, not always `127.0.0.1`.
  - `resource` is the protected resource metadata's `resource` when it covers the server's URL
    (same origin, the server's path under it), as the SDKs do; otherwise the server's URL is
    refused. An `issuer` may differ by a trailing slash. Metadata without PKCE S256 is refused.
  - Client registration: the user's client ID, else DCR (kept per issuer and redirect URI), else
    the error asks the user for a client ID. CIMD and Studio's own apps stay out (D11), so Vercel's
    server, which takes only those or reviewed clients, has no template.
  - A card is raised when a sign-in Studio had stops working, or a tool needs more scope; a server
    never signed in, or signed out, has none. Its only answer is **Not now**; a sign-in closes it.
  - Paste-back works for a user's own redirect URI, or whenever the callback didn't load.

**Stage 5: OAuth inside a broker** (about 1.5 weeks).

- **Ships:** `studio-agent open-url`, the login browser VM forwarding into the broker, the dialog, and
  paste-back replay.
- **Reuses:** ephemeral sessions, live view, `DialTCP`. **New:** the login VM kind and the broker
  variant of `DialForward`.
- **Tests:** e2e with a fake server that prints an authorize URL and listens for the callback; live
  with a fake identity provider on the host.
- **Built** ([mcp.md](../mcp.md#signing-in-to-a-local-server)): open-url, paste-back replay,
  device codes, Sign out and Forget on 2026-12-05; the login window of path 2 on 2026-12-06
  ([mcp.md](../mcp.md#the-login-window)). Where it differs from the plan above:
  - open-url raises a card without a sign-in the user started: a program opens its page when an
    agent first uses it, and nobody is at Studio to click first. A rate limit stands in (5 new pages
    per server in 10 minutes; the same page from the same process is the same attempt). The page
    still only opens on the user's click.
  - open-url takes http as well as https, as programs open; it refuses a loopback host,
    `*.studio.internal` and a user name. Path 2's https-only rule belongs to the login window.
  - The attempt binds to the process the guest names (`Call.MCP`), and the port and path to the
    authorize URL's `redirect_uri`. A broker makes no other call.
  - Studio checks host, port and path before a replay but not `state`: the program checks its own.
    The replay is bound to the attempt, not to the Studio session, as the program is the client.
  - The token files' places come from `server.json` `_meta`
    (`io.github.lukaskoebe.sandbox-studio/sign-in`); without them, Sign out becomes **Forget the
    sign-in**, which resets the server's broker home from the image's skeleton.
  - Device codes, not in the plan: parsed from the process's stderr, best effort, shown on the card.
  - `DialLoginForward` is the scoped forward of path 2 (port, broker, attempt, deadline). The
    login window's forward reaches it through `DialWindowForward`, which also checks the VM.
  - **A VM per login window, not a session in an environment-level login VM.** A sandbox row of
    kind `mcp-login` with no teammate, created when the window opens and removed with its disks
    when it ends. The browser service is keyed to teammates throughout (state, action log,
    approvals, browser logins, owners, recordings); an owner of a new kind would have touched all
    of it, and a login window needs none of it. So the login calls take a VM, not a teammate
    (`StartLoginVM`, `OpenLogin`, `RelayLogin`, `EndLogin` in `internal/browser`), and reuse
    the image, an ephemeral session (slot 1, `Fresh`, tmpfs profile), `forwards`, the live view
    relay and `FilterInput`. A VM per window also means one sign-in shares no Chromium, cookie or
    process with another. The cost is a boot per window and its memory while it lasts, which the
    cap bounds.
  - **Egress: no rules and no cards, the sign-in's sites for the window's lifetime.** Not
    `Rule.ExpiresAt` rules: those are the environment's, show in its rule list and would apply to
    its other VMs until they ran out. Not the usual cards: a sign-in passes through identity
    providers the user can't judge better than the provider's page does, a card would stop it at
    each, and the answers would go with the window. The gateway takes a login VM's connections down
    a branch of their own (`internal/gateway/login.go`): HTTPS on 443 to public names, never
    `*.studio.internal`, IP literals, the local network list or a deny rule. Within that, the
    authorize host's site, plus a site a page of an allowed site redirects or navigates to
    (`Sec-Fetch-Mode: navigate` with its `Referer` or `Origin`), at most 24. An allowed page's
    loads pass without adding their site. TLS is always terminated so each request is decided on
    its own; nothing is recorded.
  - **Signed in** when the program answers a `GET` of the attempt's path with a 2xx or 3xx on the
    forwarded connection, read from its first lines. The sign-in is recorded as `via: window`.
  - **Ends** on that answer (after 2 seconds, so the user sees the program's page), Close, the
    attempt's expiry or replacement, 2 minutes with no live view watching, or a browser that didn't
    start. A restart removes leftover login VMs.
  - **Limits:** one window per attempt (a closed window doesn't reopen; Open in my own browser
    stays), 3 at once across environments, https pages only.
  - **Left out:** file uploads and drop-down lists drawn outside the page, which a teammate's live
    view has. Not tested on a real VM: the boot time of a login VM, a real provider's redirects
    through the site set, and Chromium's `Sec-Fetch-Mode` and `Referer` on them.

**Stage 6: hardening, as needed** (each small to medium): write-gated placeholders, elicitation as
cards, resources and prompts, per-teammate accounts, the OpenCode 2.x lock, built-in OAuth apps and
CIMD (D11).

**Companion programs (built 2026-12-07):** extra long-running programs next to a package server's
processes, for servers that are a client of a daemon. See [Companion programs in the
broker](#companion-programs-in-the-broker) and [mcp.md](../mcp.md#companion-programs).

## Risks

| Risk | Mitigation |
|---|---|
| Tool-description poisoning and shadowing (Invariant Labs; Trail of Bits' "line jumping") | Full descriptions at setup and on every card; new tools only at Review (D5 leaves them listed) |
| Rug pull (CVE-2025-54136, not re-checked) | Hashed definitions; a changed tool drops back to Review with a diff card; artifact pins |
| Injection through results; the lethal trifecta | Results are untrusted; the computer's network approvals stay the backstop; secrets masked |
| Harness OAuth on a 401 | `mcp.studio.internal` never sends one |
| Confused deputy, SSRF, URL injection in OAuth | Flows start only in Studio's UI; `DialPublic`; https-only URLs, never passed to a shell |
| Arbitrary code from Custom JSON | It runs only in its broker VM, after Studio shows the exact command. That's a VM like any computer, not a "third-party plugin runtime" inside Studio's process. |
| The registry is a preview (API v0.1, data resets possible) | The installed `server.json` is stored; a cached client; templates don't depend on the registry |
| Approval fatigue | Per-tool Allow, "Always allow this tool", read-only hints as defaults |
| Broker memory, and root in the VM | Idle stops, one VM per server; the boundary is the gateway and the vault, not files |
| A companion download that changes under its address | Its SHA-256 is pinned at the first install, or given; a reinstall that finds another hash fails |
| A companion's terminal showing a login code | Only on the server's page, at the login window's step-up tier; never a shell, and never to an agent |

## Decisions

Each one has a recommended answer.

- **D1. Studio terminates MCP and is the client for remote servers,** instead of a proxy that adds the
  header. *Yes:* tokens never leave Studio, the protocol eras get translated, and there's one gate.
  S-M4 makes this cheaper than feared, since go-sdk does both sides.
- **D2. One broker VM per stdio server,** shared by its computers, with a process per computer.
  *Yes*, rather than one broker per environment.
- **D3. stdio secrets: the value in the broker by default** (as requested), with a placeholder switch per
  server that's on for tested templates. Write-gating comes later. *Yes.*
- **D4. A review holds the call for 30 s, then queues it,** and the result comes through
  `studio wait`. *Yes.* Always-sync runs into timeouts, and always-async slows down quick yeses.
- **D5. New or changed tools are listed at once, at Review,** with a diff card. *Decided 2026-12-05,*
  over keeping them hidden until accepted.
- **D6. Brokers ask for every host no rule covers, whatever the level.** No curated list, and no AI
  reviewer for broker hosts or `mcp.call`. *Yes.*
- **D7. Tools only at first.** Resources, prompts and elicitation (as cards) come later; sampling isn't
  planned. *Yes.*
- **D8. One account per server per environment.** Per-teammate accounts come later. *Yes.*
- **D9. npm and PyPI first, OCI next;** no NuGet, MCPB or cargo. *Yes. OCI built 2026-12-19.*
- **D10. OpenCode moves to 2.x first** (stage 0b), so all three harnesses get a real lock from
  stage 1. *Decided 2026-12-05.*
- **D11. Outward-facing OAuth steps:** registering Studio as an OAuth app with GitHub, Atlassian and
  others, and hosting a CIMD document on the project site. *Decided 2026-12-05: not yet.* Start with
  DCR, your own client ID and paste-back, and ask again per provider.
- **D12. OAuth path 2 uses a Studio-only login browser VM that forwards into the broker,** not Chromium
  inside the broker. *Yes.*
- **D13. A new server defaults to All my computers,** plain computers included, with its tools at
  Review. *Yes.*
- **D14. `request_mcp` and the registry (stage 2) come before brokers (stage 3).** *Yes.*

## Settled by the build

- **The spikes:** S-M1 to S-M4, plus the tool-timeout defaults and the values to inject.
- **Which chat made a call.** HTTP carries no chat ID; Codex's `env_http_headers` could add one.
  Without it, cards name the computer.
- **Restarts:** restarting a TUI while the user is typing in it.
- **Brokers:** the process cap, memory and idle times; npm `--ignore-scripts`; queued calls against an
  expired old-era upstream session.
- **Lifecycle:** brokers and assignments through fork, rebase and export or import; a doctor check for
  leftover brokers.
- **Dialing:** whether Studio's own dials can use the Local network and This machine lists.

## Borrowed from ToolHive and Docker MCP Gateway, and why we don't embed them

**Borrowed.**

- **From ToolHive:** a list filter and a call gate that both fail closed; one JSON-RPC message per
  request; a never-forward header list; network hosts in `server.json` `_meta`; npm and PyPI behind an
  install gate; vMCP's argument-hashed single-use grants (the idea behind secret level 4).
- **From Docker:** digest-pinned catalog entries; scanning results for secrets (`--block-secrets`); the
  before-interceptor contract, which short-circuits with a `CallToolResult` and has no fixed timeout.
  ToolHive's webhooks stop at 30 s, too short for a person.
- **From Stacklok's brood-box:** the shape. Agents run in microVMs, with the proxy and the policy on
  the host and one endpoint in the VM.

**Why neither is embedded.**

- **Overlap.** Their containers and proxy env vars repeat the broker VM and the gateway.
- **Ownership.** Each keeps its own catalog, config and token store, and puts secrets in containers as
  env vars.
- **Gaps.** Neither pins tool definitions or asks a human.
- **Weight.** ToolHive has 108 direct dependencies, a release every two days, and no stability promise
  outside `pkg/vmcp`.
- **Docker's gateway can't be imported:** it has a go.mod `replace`, a "do.not.use" dependency, and
  `pkg/` importing `cmd/`.

If S-M4 rules out go-sdk, ToolHive's `pkg/transport/proxy/streamable` can be copied under Apache-2.0
with a NOTICE.
