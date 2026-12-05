# MCP servers that Studio owns: research

Research date 2026-12-05. Repo paths are relative to the repository root; line numbers
are from `main` at e7f27079. "Unverified" marks claims I could not confirm from a primary source.

## 1. What Studio already has

**Studio's own MCP server (`studio-agent mcp`).** It is a hand-written subset of MCP: newline-delimited
JSON-RPC over stdio with `initialize`, `ping`, `tools/list` and `tools/call`, and no notifications
(`internal/agentcall/mcp.go:16-24`). It speaks protocol revisions `2025-06-18`, `2025-03-26` and
`2024-11-05` only (`mcp.go:24`). The tool list is static and compiled into the guest binary
(`var Tools`, `mcp.go:78`; other packages append to it, e.g. `internal/agentcall/info.go:32`,
`git.go:174`, `soul.go:19`). `tools/call` relays each call over the call socket
`/run/studio-agent/call.sock` (`internal/agentproto/proto.go:373`, `agentcall/client.go:29`), so Studio
learns which sandbox called from the vsock channel, not from anything in the request. On the host,
`hub.OnCall` (`cmd/studio/main.go:566`) routes calls through `routeCalls` (`cmd/studio/browser.go:79`):
first the integration tools (`integrations.Set.Tool`), then browser, tasks and memory. Only agent
sandboxes may make tool calls (`browser.go:87`).
- Reuse as is: the call channel and sandbox identity. A `request_mcp` tool can be one more
  `integrations.Tool`. Because the tool list is compiled into the guest, adding it means shipping a new
  guest build, which a VM picks up when it restarts.
- Not reusable for proxying third-party servers: the server has no Streamable HTTP, no sessions, no
  2026-07-28 support and no list-changed handling.

**How harness config gets into VMs.** Adapters (`internal/harness/harness.go:85-115`, interface `Harness`)
render `[]GuestFile` (= `agentproto.HomeFile`, `proto.go:196-223`). The host writes them through the
guest's `home-files` stream (`agentchan.Hub.WriteHomeFiles`, `internal/agentchan/hub.go:664`). The
guest writes as the agent user with `openat2 RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS`, atomically, at most
16 files of 256 KiB each (`docs/harnesses.md:21-26`, `proto.go:179`). Three write modes:
- whole file, rewritten ("managed") on every session start, on guest connect and when secrets or
  teammates change (`sandboxes.Manager.Configure`, `internal/sandboxes/config.go:37`; `docs/harnesses.md:47-53`);
- `Block`: a marked block in a file the user also edits;
- `Keys`: a JSON key merge into a file the harness owns (`~/.claude.json`), with `Defaults`.

Studio registers its MCP server per harness as follows:
- OpenCode: `"mcp": {"studio": {"type":"local", ...}}` in `~/.config/opencode/opencode.json` (`internal/harness/opencode.go:43-45`).
- Claude Code: `~/.claude/studio-mcp.json`, loaded with `claude --mcp-config` (`claude.go:22-24, 51-53, 94-101`). The comment notes that `--mcp-config` servers connect without an approval prompt (2.1.287, spike S7).
- Codex: `[mcp_servers.studio]` in `~/.codex/config.toml` (`codex.go:80`).

For chats, `ACPMCPServers()` adds `studio` to ACP `session/new` for Claude only (`claude.go:131-135`). The
Claude subscription shim puts it in a `--plugin-dir` plugin `.mcp.json` (`docs/harnesses.md:389-394`).
The guest agent runs as root. It already writes system files: the CA, `/etc/profile.d/sandbox-studio-env.sh`
and `/etc/sandbox-studio` (`internal/guest/config.go:24-29`, `docs/guest-agent.md:194-207`). So writing
`/etc/...` managed-policy files is a small extension of the config stream, not a new mechanism.
- Caveat: agents have sudo in their VM (`docs/architecture.md:39`, principle 2; the managed instructions
  mention sudo). No file in the VM is tamper-proof. Injecting config only keeps it out of the agent's
  normal editing path. The enforcement has to be the gateway: the VM reaches no MCP endpoint and holds
  no secret except what Studio serves.
- ACP `session/new` can carry HTTP MCP servers (`{type:"http", name, url, headers}`) when the agent
  advertises `mcpCapabilities.http` (https://agentclientprotocol.com/protocol/session-setup).
  Studio's `acp.MCPServer` struct has only the stdio fields (`internal/acp/types.go:173-178`).

**Gateway virtual hosts, interception and secret swapping.** `gateway.VirtualHost{Name, Serve func(store.Sandbox) http.Handler}`
(`internal/gateway/virtual.go:15-23`) serves names under `studio.internal` (`internal/dnsproxy/dnsproxy.go:604`)
in-process. It terminates TLS with the environment's CA and answers HTTPS only; plain HTTP is refused
with "Use https://" (`virtual.go:33-42`). No rule applies and nothing is dialed. Integrations
contribute hosts through `Integration.Routes()` (`internal/integrations/integrations.go:138-144`);
`git.studio.internal` is the model (`internal/gitreview/service.go:151-153, 202`), and
`transfer.studio.internal` is the other one (`internal/sandboxes/upload.go:24`). Wiring:
`Virtual: append(integs.Routes(), transfers.VirtualHost())` (`cmd/studio/main.go:486`). For real hosts,
`intercept()` (`internal/gateway/intercept.go:152`) terminates TLS. Then `rewrite()` (`intercept.go:336-388`):
- swaps placeholders for values in headers (Basic-aware via `substituteBasic`, `:521`), path and query, never bodies;
- refuses placeholders of secrets not bound to the host;
- sets rule headers with `{secret.NAME}` templates (`expand`, `:545`);
- masks secret values in responses (`maskResponse`, `:621`);
- reports 401s to a sent secret (`noteRejection`, `:310` → `secret.rejected` card).

Secrets come from `secrets.Vault` (`internal/secrets/vault.go:47`): AES-sealed in `studio.db`, master key in
the OS keychain, `Bindings(sb)` (`:375`) resolves the environment > teammate > sandbox scope.
"Studio-only" secrets (no host binding, never in any sandbox) already hold forge tokens and the ChatGPT
refresh token (`docs/git-review.md:21,70`, `docs/teammates.md:105`). Guests trust the CA through the
system bundle, and the base image sets `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`
(`docs/guest-agent.md:198-207`).
- Reuse as is: a `mcp.studio.internal` virtual host served by an MCP integration. It gets the
  authenticated sandbox for free, so the harness config needs no token. Like the git remote, Studio can
  dial upstream MCP servers itself (`gateway.DialPublic`, `gateway.go:647`) with studio-only secrets
  or OAuth tokens. The token then never touches the VM or the placeholder path at all.
- Gap: the address must be `https://mcp.studio.internal/<name>`. A bare `http://mcp.studio/...`
  doesn't fit the virtual-host rules.
- Placeholder swapping is only needed for stdio servers in a broker VM that call APIs themselves. The
  existing rewrite covers "token sent unchanged in a header, Basic included", which is what the
  request calls "aware swapping".

**Approvals and the async review queue.** There is one `approvals` table: kind, subject, typed payload,
status, attempts (`docs/approvals.md:1-9`). Each integration declares
`ApprovalKind{Kind, Decide, Outcome}` (`integrations.go:92-100`). The API hands decisions to the owner;
every UI place renders the same `NeedsYouList` rows, plus the TUI, notifications, SSE `/api/events`
and a claims mechanism (`docs/approvals.md:93-130`). Store calls:
- `RequestApproval` merges repeats by subject (`internal/store/network.go:338`).
- `RequestExactApproval` (`:355`): an Allow holds only for an identical payload, and a different
  payload replaces the card. This is the hook for "approve this exact tools/call".
- `ApprovalByKey` gives idempotency keys (`:583`).

The "async review queue" is the git-push pattern:
- The push "succeeds" for git and prints `queued for review (approval <id>)` (`docs/git-review.md:358-363`).
- The agent can poll `approval_status`, or block with `studio wait <id>`, which exits 0/1/75 (`docs/agent-cli.md:100-125`).
- `Outcome` reports what became of a decided approval (`integrations.go:96-99`).

Chats already have `chat.permission` cards for ACP permission requests (`docs/approvals.md:28`).
- Reuse as is: a `mcp.call` kind with the exact `{server, tool, arguments}` as payload. It can
  answer synchronously by holding the call up to N seconds, as network holds do for 60 s, or
  asynchronously by returning "queued for review (approval id)" as the tool result and executing on
  Allow. `Outcome` then carries the real result for `approval_status`. An `mcp.connect` kind backs
  `request_mcp`.

**Browser VM and live view.** There is one browser VM per teammate: a sandbox row of kind `browser`
(`internal/store/store.go:374`), created lazily, stopped after 10 idle minutes (`docs/browser.md:24-60`).
Studio reaches it only over the vsock channel. Commands go as a `browser` request kind with a guest-side
allow-list (`docs/browser.md:69-94`). The live view is a WebSocket relay to agent-browser's stream port
(`internal/browser/stream.go:61` `Relay`, `:408` `dialWS` over `KindTCP`). Takeover, input filtering
(`FilterInput`, `:442`) and DevTools exist. Some existing pieces fit the OAuth paths:
- **Localhost forwarding.** `localhost` in the browser is the driving sandbox. The guest listens on the
  forwarded ports and `browser.Service.DialForward` (`internal/browser/forward.go:75-96`) connects each to
  the same port in that sandbox over its channel. For OAuth path 2, the same plumbing pointed at a broker
  VM delivers a `http://localhost:<port>/callback` redirect to the stdio server's own listener without
  putting Chromium in the broker.
- **Ephemeral sessions.** They start on an empty profile on a tmpfs and end on close or after 10 idle
  minutes, so cookies never reach the persistent profile (`docs/browser.md:766-811`, `internal/browser/ephemeral.go`).
  That matches "wipe the profile after".
- **Egress.** All browser HTTPS is terminated and judged per request with `network.request` approvals
  (`docs/browser.md:95-120`). That gives "identity-provider domains only during login".
- Gap: `DialForward` only accepts a browser VM whose forward source is one of the teammate's agent
  sandboxes (`drivesFor`). A broker VM as forward target is new code.

**How a second kind of VM is made.**
- Browser: `Manager.EnsureBrowser` → `createBrowser` → `provision` (`internal/sandboxes/browser.go:30-175`).
  `provision` attaches egress, opens the vsock hub socket and calls `Runtime.Create` with a `runtime.Spec`;
  it also cleans up after itself.
- System VMs: `claude-login`, `codex-login`, `claude-utility`, `codex-utility`
  (`internal/store/system.go:9-27`, `internal/sandboxes/system.go:13-55`). They are hidden from the
  sandbox API and get 1 CPU / 1 GiB. Their kind maps to a fixed host list with no approval cards
  (`policy.SystemHosts`, `internal/policy/system.go:10-46`).
- Template builds: `build-<job>` VMs reach a preapproved host list without asking and anything else
  through normal cards (`policy.BuildHosts`, `system.go:21-42`; `Request.Preapproved`, `internal/policy/policy.go:95-98`).
- Login VMs show prior art for OAuth paste-back. `claude setup-token` runs in tmux in the login VM, the
  user pastes the code and Studio types it with `tmux send-keys`. `codex login --device-auth` shows a
  device code. Studio refreshes ChatGPT tokens host-side and keeps the refresh token as a studio-only
  secret, while the VM gets placeholder tokens (`docs/teammates.md:76-128`, `internal/login/`).
- **stdio over vsock already exists.** `Hub.OpenACP` (`internal/agentchan/acp.go:16-58`) starts a command
  in the guest through a login shell with env and returns its stdin/stdout as an `io.ReadWriteCloser`.
  The guest validates the command and env (`internal/guest/acp.go:34-68`), caps it at 4 processes
  (`agentproto/acp.go:14`), kills the process group on close and caps stderr logs.
  `Hub.DialTCP` (`hub.go:776-782`) reaches any guest loopback port.

Implications for Studio:
- A `mcp` integration (Routes + ApprovalKinds + Tools + Jobs) fits the existing seam with no core changes.
- For remote servers, Studio itself should be the MCP client. It terminates the agent's Streamable HTTP
  on the virtual host and opens its own upstream connection with the token from the vault. This
  replaces "gateway adds the auth header" and keeps tokens out of the VM entirely.
- For stdio servers, a broker system VM kind plus an `OpenACP`-style stdio stream means Studio can
  speak stdio MCP to the server directly over vsock. The VM then needs no stdio→HTTP bridge and no
  listening port. Studio does the HTTP side once, on the host, for every server.
- Broker egress can reuse `Request.Preapproved`. Package registries go in it during install, then it
  is cleared and only learned rules apply, with cards scoped to the broker or the MCP.
- The approval proxy is a new approval kind on top of `RequestExactApproval` + `Outcome` + `studio wait`.
- OAuth path 2 can reuse `DialForward` and ephemeral sessions. Path 3 can reuse the login dialog's
  paste-a-code pattern.

## 2. Harness injection

The agent has root in its VM (`docs/architecture.md:39`), so nothing below is tamper-proof. What it gives:
- the harness's own add-server paths stop working (`claude mcp add`, `codex mcp add`, project `.mcp.json` / `.opencode`);
- the boundary stays the gateway, which serves only the computer's assigned MCPs on `mcp.studio.internal`.

**Claude Code** (https://code.claude.com/docs/en/managed-mcp, re-checked 2026-12-05; also /mcp, /settings, /permissions, CHANGELOG)
- **`/etc/claude-code/managed-mcp.json` gives exclusive control.** Same format as `.mcp.json`, so both stdio and http/sse entries work.
  - Servers from `.mcp.json`, `~/.claude.json` and plugins stop loading, and `claude mcp add` fails.
  - **`--mcp-config` with the file present makes Claude Code exit at startup** ("You cannot dynamically configure MCP servers when an enterprise MCP config is present"). `--strict-mcp-config` does too.
  - Since 2.1.271 an unparsable file still holds control.
  - Its entries skip the allowlist unless they use `${VAR}` outside `env`.
  - It applies "from their next launch", so changes probably need a restart.
- **`managedMcpServers`** (in `managed-settings.json`, 2.1.259+) adds servers.
  - Rules: http/sse only; **`https://` only**, plain http refused even on localhost; no command/env/headersHelper; no `${VAR}`.
  - It wins over same-name entries, `claude mcp remove` refuses it, and it loads alongside `managed-mcp.json`.
  - Running interactive sessions add, reconnect and drop servers when it changes. That's documented for server-delivered settings; for a local file it's unverified.
- **`allowedMcpServers` / `deniedMcpServers`** match on one of three keys:
  - `serverUrl`: wildcards allowed; a full host without a port matches 443 only.
  - `serverCommand`: exact argv; env isn't compared.
  - `serverName`: the docs call it "not a security control".
  - The denylist wins and merges from every scope. `allowManagedMcpServersOnly` locks the allowlist (2.1.273+).
  - Users can deny or `/mcp`-disable a managed server, which only removes access.
- **Transports:** `http` (Streamable HTTP) is recommended. `sse` is deprecated, with an HTTP-first fallback since 2.1.265.
- **OAuth on 401:** discovery via RFC 9728 then RFC 8414.
  - Client registration: DCR, CIMD (2.1.81+), or pre-registered `--client-id/--client-secret` (2.1.30+).
  - Also `--callback-port`, `/mcp`, `claude mcp login`. Where tokens are stored: unverified.
- **Other:** permission rules are `mcp__<server>__<tool>`.
  - Annotations only steer parallelism and retries. `_meta["anthropic/requiresUserInteraction"]` forces a prompt (not re-checked).
  - Elicitation since 2.1.76. Settings: `MCP_TIMEOUT`, `MCP_TOOL_TIMEOUT`, `MAX_MCP_OUTPUT_TOKENS` (25k).
- **Studio today:** the TUI writes `~/.claude/studio-mcp.json` and passes `--mcp-config` (`claude.go:22-24,51-53,94-101`). That turns fatal once a managed file exists.
  - ACP passes servers in `session/new` (`claude.go:131-135`). Whether those still load under `managed-mcp.json`: unverified, needs a test.

**Codex** (0.162.1; docs moved to learn.chatgpt.com; source openai/codex tag `rust-v0.162.1`)
- **`[mcp_servers.<name>]`** comes in two kinds:
  - stdio: `command`, `args`, `env`, `env_vars`, `cwd`;
  - Streamable HTTP: `url`, `bearer_token_env_var`, `http_headers`, `env_http_headers`, `http_headers_helper`, `auth = "oauth"|"chatgpt"`.
  - No SSE, and no feature flag needed any more.
- **Per-server options:** `enabled`, `required`, timeouts, `enabled_tools`/`disabled_tools`, `default_tools_approval_mode` (auto/prompt/writes/approve), per-tool `approval_mode`.
- **Layers**, lowest first (`config_layer_source.rs` L33-51):
  - defaults (-10), MDM (0), `/etc/codex/config.toml` (10), cloud (15), user (20), profile (21), project (25), `-c` (30);
  - legacy `managed_config.toml` (40, being phased out), legacy MDM (50).
  - Merging is per field (`merge.rs`), so a user layer can change fields of a system-defined server.
- **`/etc/codex/requirements.toml` enforces** (`config_requirements.rs`, `mcp_requirements.rs`, `mcp_policy.rs`).
  - `[mcp_servers]` is an allowlist by name, each entry with an `identity.url` or `identity.command`, matched exactly, by prefix or by regex.
  - An empty table disables MCP.
- **OAuth:** `codex mcp login`.
  - `mcp_oauth_credentials_store` = auto/file/keyring, falling back to `$CODEX_HOME/.credentials.json`. Callback port and URL can be set.
  - **Nothing turns off the OAuth attempt on a 401.**
- **Annotations feed Codex's approval decision** (`mcp_tool_call.rs` L2461-2492; exact rules not re-checked). Elicitation is supported.
- **Studio today:** `codex.go:80` writes `[mcp_servers.studio]`.

**OpenCode** (anomalyco/opencode; Studio pins v2.0.26, latest v2.4.5; https://opencode.ai/docs/config, /docs/policies, /docs/mcp-servers)
- **v2.0.26 precedence**, lowest first (`config.ts` L194-237): remote well-known → global `~/.config/opencode` → `OPENCODE_CONFIG` → direct files → project `.opencode` → `OPENCODE_CONFIG_CONTENT`.
  - There is no system layer.
  - `OPENCODE_CONFIG_DIR` replaces the global dir. `OPENCODE_DISABLE_PROJECT_CONFIG` skips the project layers.
- **`/etc/opencode`** arrived in v2.0.28 at the lowest priority and became the highest in v2.0.29 (`managed-policy.ts`, `config.ts` v2.4.5 L339-421).
- **V2 schema `mcp.servers.<name>`:**
  - local: command, environment;
  - remote: `url`, `headers`, `oauth` (an object, or `false`), `disabled`, `timeout`; Streamable HTTP only.
  - A same-name entry replaces the whole object. Config hot-reloads.
- **Policies:** `mcp.use` deny `*` / allow name needs v2.2.3+. Earlier versions only have `experimental.policies` with `integration.use` on `mcp:<name>`.
  - Matching is by name only.
  - Evaluation runs in reverse load order, so policies in `OPENCODE_CONFIG_CONTENT` are the weakest.
- **OAuth is on by default for remote servers:** a pre-registered client first, then CIMD (`https://opencode.ai/oauth/opencode/client.json`), then DCR. Tokens are kept in SQLite.
- **No annotation-based approvals.** Elicitation is supported. The agent can add servers by editing config.
- **Studio today:** `opencode.go:43-45` writes `mcp.studio` (local) into `~/.config/opencode/opencode.json`.

**TLS.** `https://mcp.studio.internal/...` uses the environment CA (`virtual.go:15-58`).
- Node harnesses trust it through `/etc/environment`'s `NODE_EXTRA_CA_CERTS` (`internal/guest/installed.go:202-216`, `agent.go:608`).
- Unverified: whether OpenCode's Bun and Codex's Rust MCP client (rmcp/reqwest) trust it too. Codex's API traffic already passes through interception, which suggests yes.

Implications for Studio:
- **Claude Code:** a `managed-mcp.json` holding only the `studio` stdio server locks everything else out.
  - Deliver assigned MCPs as `managedMcpServers` (`https://mcp.studio.internal/<name>`) in `/etc/claude-code/managed-settings.json`. They load alongside the file, hot-reload, and suit a `request_mcp` grant mid-session.
  - Drop `--mcp-config` from both the TUI and ACP commands.
- **Codex:** `/etc/codex/requirements.toml` allowlists `studio` (by command) and each assigned MCP (by `identity.url`). The servers themselves go in `/etc/codex/config.toml` or `-c` flags.
- **OpenCode:** upgrade to v2.2.3+ (v2.4.x recommended).
  - Write `/etc/opencode` with the servers, `oauth: false` on each remote, and an `mcp.use` policy that denies `*` and allows the assigned names.
  - On v2.0.26 the only lever is `OPENCODE_CONFIG_CONTENT` plus a root-owned `OPENCODE_CONFIG_DIR`, which is weak.
- **Never send 401 with `WWW-Authenticate` from `mcp.studio.internal`.** Every harness would start its own OAuth flow, and Codex can't be stopped. Return 403, or an MCP error saying "connect this in Studio".
- **Approval holds can outlast tool timeouts** (`MCP_TOOL_TIMEOUT`, `tool_timeout_sec`, OpenCode `timeout`; defaults unverified). Raise them in the injected config, or answer "queued for review" and let `studio wait` collect the result.
- **Codex auto-approves from annotations; the other two don't.**
  - Serve annotations that match Studio's own tool classification.
  - Pick a Codex approval mode that doesn't double-prompt next to Studio's cards (mode semantics unverified).

## 3. MCP Registry server.json

**Schema.** The current dated schema is `https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json`.
It is generated from the registry's OpenAPI and uses JSON Schema draft-07 (I downloaded and read it).
Only an unreleased draft is newer; it lets URL templates start with a variable such as `{baseUrl}`
(https://github.com/modelcontextprotocol/registry/blob/main/docs/reference/server-json/CHANGELOG.md).
History:
- 2025-07-09: initial schema.
- 2025-09-16: snake_case → camelCase (breaking).
- 2025-09-29: registry-managed fields removed from the publisher schema (breaking).
- 2025-10-11: `Package` split by registry type; OCI carries the version in `identifier`; MCPB needs `fileSha256`.
- 2025-10-17: version optional for MCPB.
- 2025-12-11: remote URL template variables.

- `ServerDetail` (required: `name`, `description`, `version`):
  - `name` is reverse-DNS with exactly one slash, `^[a-zA-Z0-9.-]+/[a-zA-Z0-9._-]+$`, at most 200 characters.
  - `description` is at most 100 characters; there is also `title`.
  - `version` SHOULD be semver; ranges are rejected.
  - Optional: `websiteUrl`, `repository{url,source,subfolder,id}`, `icons[]{src (HTTPS), mimeType, sizes, theme}`, `packages[]`, `remotes[]`.
  - `_meta` uses reverse-DNS keys; publisher data goes under `io.modelcontextprotocol.registry/publisher-provided`.
- `Package` (required: `registryType`, `identifier`, `transport`):
  - `registryType` is documented as npm, pypi, oci, nuget, mcpb. The docs' examples also use `cargo`
    (https://github.com/modelcontextprotocol/registry/blob/main/docs/reference/server-json/generic-server-json.md).
  - `registryBaseUrl`, `identifier`.
  - `version` "Must be a specific version. Version ranges are rejected" (`^`, `~`, `>=`, `1.x`). npm,
    PyPI and NuGet need it; OCI puts the tag in the identifier, e.g. `ghcr.io/mcparmory/atlassian-jira:1.0.3`.
  - `fileSha256` (`^[a-f0-9]{64}$`) is required for MCPB.
  - `runtimeHint` (npx, uvx, docker, dnx) "SHOULD be provided when runtimeArguments are present".
  - `runtimeArguments`, `packageArguments`, `environmentVariables`.
- `transport`:
  - `{type:"stdio"}`;
  - `{type:"streamable-http", url, headers[]}`;
  - `{type:"sse", url, headers[]}`.
  - For a package, the URL is a template such as `http://localhost:{--port}/mcp` that refers to the
    package's own arguments or env.
- Input fields: `Input` = `description`, `isRequired`, `format` (`string|number|boolean|filepath`),
  `value`, `isSecret`, `default`, `placeholder`, `choices`.
  - `value` set means "should not be configurable by end users" and supports `{var}` substitution from `variables`.
  - `isSecret`: "clients should handle the value securely".
  - `InputWithVariables` adds `variables: {name: Input}`.
  - `KeyValueInput` adds `name`; it is used for env vars and headers.
  - `PositionalArgument` needs `value` or `valueHint`. `NamedArgument` needs `name`, e.g. `--port`. Both have `isRepeated`.
- `remotes[]`: `streamable-http` or `sse` with `url` (template), `headers[]` (KeyValueInput, so headers
  can be `isSecret`) and `variables` for multi-tenant URLs.
- Live sample (`GET https://registry.modelcontextprotocol.io/v0.1/servers?search=atlassian&version=latest`, run 2026-12-05):
  - `com.atlassian/atlassian-mcp-server` 2.0.0 lists two `streamable-http` remotes and no headers, so
    it is OAuth-only.
  - The community `com.mcparmory/atlassian-jira` offers a `pypi` package (`runtimeHint: uvx`) and an
    `oci` one (`runtimeHint: docker`), both stdio.
  - The registry reports version 1.8.21, built 2026-11-27 (`/v0.1/version`).

**Registry API.** The generic API is `GET /v0.1/servers` (cursor pagination: `cursor`, `limit`;
`metadata.nextCursor`, `count`), `GET /v0.1/servers/{serverName}/versions` and
`GET /v0.1/servers/{serverName}/versions/{version}`, where `latest` is allowed. Names and versions
are URL-encoded in paths (https://github.com/modelcontextprotocol/registry/blob/main/docs/reference/api/generic-registry-api.md).
The official registry adds the following (https://github.com/modelcontextprotocol/registry/blob/main/docs/reference/api/official-registry-api.md):
- Query parameters:
  - `search`: case-insensitive substring of the name; at least 3 characters, else 422.
  - `updated_since` (RFC 3339), `version=latest|<exact>`.
  - `include_deleted`: default false, implied true with `updated_since`.
- One record per version, sorted by name and then version as text. The docs warn that `1.10.0` sorts before `1.2.0`.
- `_meta["io.modelcontextprotocol.registry/official"]`: `status` (active/deprecated/deleted),
  `isLatest`, plus `publishedAt`/`updatedAt`/`statusChangedAt` in live responses.
  - Deprecating doesn't clear `isLatest`, so check `status`.
- Publish auth: GitHub OAuth/OIDC for `io.github.*`, DNS/HTTP challenges for domain namespaces.
- Ownership checks (https://github.com/modelcontextprotocol/registry/blob/main/docs/modelcontextprotocol-io/package-types.mdx):
  - npm `package.json` `mcpName` must equal the server name.
  - PyPI and NuGet READMEs must contain `mcp-name: <name>`.
  - OCI needs the annotation `io.modelcontextprotocol.server.name`.
  - MCPB must be on GitHub/GitLab Releases with "mcp" in the URL, and `fileSha256` is required. The
    registry doesn't check the hash; clients must.
  - Allowed OCI registries: docker.io, ghcr.io, quay.io, `*.pkg.dev`, `*.azurecr.io`, mcr.microsoft.com.

**Stability.** The README says "The registry has launched in preview" and "this is still a preview release
and breaking changes or data resets may occur". It also says "The Registry API has entered an API
freeze (v0.1)" (2025-10-24) and that GA "will follow later" (https://github.com/modelcontextprotocol/registry).
I found no GA announcement as of 2026-12-05 (unverified that none exists).

Implications for Studio:
- Store the whole server.json Studio installed from, with the registry's `_meta`. Never re-resolve
  `latest` on the fly. Versions are exact by schema, so "pin at install" is free for npm, PyPI and NuGet.
  OCI needs a digest resolved at install, since tags can move.
- Forms map one to one: `environmentVariables`, `headers` and `variables` (KeyValueInput/Input) become
  fields. `isSecret` → vault secret. `choices` → select. `format` → input type. A set `value` is fixed
  and hidden. `isRequired` → validation. Argument `valueHint` is the label.
- `registryType` maps to the runner:
  - npm → `npx -y <id>@<version>` (pinned);
  - pypi → `uvx <id>==<version>`;
  - oci → `docker run` in the broker (Docker works in Studio VMs);
  - nuget → `dnx` (needs .NET in the broker image);
  - mcpb → download, check `fileSha256`, unpack.
  - `cargo` exists in docs examples; treat it as unsupported.
- Remotes without `headers` are usually OAuth servers (Atlassian). Remotes with `isSecret` headers are
  API-key servers. That is the switch between OAuth paths and a plain secret field.
- The registry is preview and v0.1. Talk to it only through a small client with a local cache,
  `search` with at least 3 characters, and `updated_since` to refresh. Ownership checks are weak
  provenance and don't vouch for the code.

## 4. MCP spec bits that matter

**Revisions.** The current revision is **2026-07-28** (https://modelcontextprotocol.io/specification/versioning).
Earlier revisions are 2025-11-25, 2025-06-18, 2025-03-26 and 2024-11-05. Major changes since
2025-11-25 (https://modelcontextprotocol.io/specification/2026-07-28/changelog):
- No `initialize` handshake and no protocol sessions. `Mcp-Session-Id` is gone. Every request carries
  `_meta` keys `io.modelcontextprotocol/protocolVersion` and `.../clientCapabilities`, and SHOULD carry `.../clientInfo`.
- `server/discover` is mandatory for servers.
- `subscriptions/listen` replaces the GET stream and `resources/subscribe`.
- `ping` and `logging/setLevel` are removed.
- Tasks moved to an extension.
- Multi Round-Trip Requests (MRTR) replace server→client requests: sampling, elicitation and roots come
  back as `InputRequiredResult` and the client retries with `inputResponses`.
- Every result has `resultType`.
- `Last-Event-ID` resumability is removed.
- Deprecated: Roots, Sampling, Logging, the HTTP+SSE transport and Dynamic Client Registration.

**Streamable HTTP (2026-07-28)** (https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http):
- One POST endpoint. Each request is its own POST with `Accept: application/json, text/event-stream`.
  The answer is JSON or a per-request SSE stream; notifications get 202.
- Required headers: `MCP-Protocol-Version`; `Mcp-Method` (all requests); `Mcp-Name` (tool name or URI
  for `tools/call`, `resources/read`, `prompts/get`); and `Mcp-Param-{x}` for schema properties marked `x-mcp-header`.
  - Servers that process the body MUST reject header/body mismatches with 400 and `-32020 HeaderMismatch`.
  - Intermediaries enforcing policy on these headers "SHOULD verify that the MCP-Protocol-Version header
    indicates a version that requires header–body validation".
- Closing the stream cancels the request. Servers MUST validate `Origin` (DNS rebinding) and SHOULD bind
  to localhost when local.
- Backward compatibility:
  - 2025-03-26 to 2025-11-25 servers use `Mcp-Session-Id` (ended by DELETE), a GET SSE stream,
    server→client requests on SSE, and `Last-Event-ID` resume.
  - Clients probe the modern form first and fall back to `initialize` when the 400 body isn't a modern error.
  - The old HTTP+SSE transport is detected by a GET returning an `endpoint` event.
- `tools/list` "MUST NOT vary per-connection" but MAY vary by the authorization on the request. Results
  carry `ttlMs` and `cacheScope`. Tool order SHOULD be deterministic.

**Tool annotations** (`ToolAnnotations` in https://raw.githubusercontent.com/modelcontextprotocol/modelcontextprotocol/main/schema/2026-07-28/schema.ts):

| Field | Meaning | Default |
|---|---|---|
| `readOnlyHint` | the tool doesn't modify its environment | false |
| `destructiveHint` | it may destroy (meaningful only when `readOnlyHint` is false) | true |
| `idempotentHint` | repeating has no extra effect (only when `readOnlyHint` is false) | false |
| `openWorldHint` | it reaches external entities | true |

There is also a `title`. How much to trust them:
- The schema says "all properties in ToolAnnotations are **hints**. They are not guaranteed to provide a
  faithful description of tool behavior … Clients should never make tool use decisions based on
  ToolAnnotations received from untrusted servers."
- The tools page says "clients **MUST** consider tool annotations to be untrusted unless they come from
  trusted servers", and that there "SHOULD always be a human in the loop with the ability to deny tool
  invocations" (https://modelcontextprotocol.io/specification/2026-07-28/server/tools).
- The defaults are the safe side: a tool without annotations is a destructive, open-world write.

**Authorization** (https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization):
- It applies to HTTP transports only. stdio servers "SHOULD NOT follow this specification, and instead
  retrieve credentials from the environment".
- The MCP server is an OAuth 2.1 resource server and MUST publish Protected Resource Metadata (RFC 9728).
  The location comes from `WWW-Authenticate: Bearer resource_metadata=...` on a 401, or from the
  well-known path. Clients MUST support both RFC 8414 and OIDC discovery of the authorization server.
- PKCE is used.
- The `resource` parameter (RFC 8707) is required in both the authorization and token requests. Its value
  is the server's canonical URI.
- Clients MUST validate `iss` (RFC 9207) before redeeming the code.
- Tokens go only in the `Authorization` header, never in the query. Servers MUST check the audience and
  "MUST NOT accept or transit any other tokens".
- Scopes come from the `WWW-Authenticate scope=`, else from `scopes_supported`. Step-up follows a 403
  `insufficient_scope`, and the client requests the union of the old and new scopes.
- Client registration priority (https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/client-registration):
  1. pre-registered;
  2. **Client ID Metadata Documents**: `client_id` is an HTTPS URL with a path to a JSON document holding
     `client_id`, `client_name` and `redirect_uris`. The authorization server signals support with
     `client_id_metadata_document_supported`.
  3. DCR, deprecated in 2026-07-28 and kept at least 12 months. It MUST send `application_type`
     (`native` for localhost redirects).
  4. Ask the user.
  - Credentials are keyed by issuer and never reused across authorization servers.
- Security considerations (https://modelcontextprotocol.io/docs/tutorials/security/security_best_practices):
  - confused deputy;
  - token passthrough;
  - SSRF in discovery: block private ranges, validate redirects, use egress proxies;
  - OAuth URL validation: only http(s), no shell `open`;
  - "Localhost Redirect URI Impersonation": a CIMD proves the domain, not which local process listens on the port.

**Elicitation.** Form mode takes a flat `requestedSchema`; URL mode sends the user to a URL, e.g. to
enter an API key out of band (schema `ElicitRequestFormParams` / `ElicitRequestURLParams`). Under
2026-07-28 both arrive inside `InputRequiredResult` of a `tools/call`. The URL-mode
`elicitationId`/completion notification of 2025-11-25 is removed.

Implications for Studio:
- The proxy has to speak both eras on both sides. Harnesses in the VM may send 2025-xx `initialize` +
  sessions or 2026-07-28 stateless requests, and so may upstream servers. The cheapest correct design
  terminates MCP on each side (Studio as server to the agent, as client upstream) instead of forwarding
  bytes. Studio's own `studio-agent mcp` stops at 2025-06-18.
- `Mcp-Method`/`Mcp-Name` let the virtual host route and gate `tools/call` without parsing the body.
  Studio still parses the body anyway, to validate the headers against it, to hash for approvals and to
  rewrite.
- Annotations go only into defaults and card text: `readOnlyHint:true` from a server the user marked
  trusted can preselect "allow". Everything else, unknown tools included, defaults to review.
- Pin the `tools/list` result (name, description, inputSchema, annotations) at approval time. `ttlMs`
  and list-changed notifications are where drift shows up (section 6).
- Studio-side OAuth is a "native app": loopback redirect to Studio's own `127.0.0.1:<port>/…`.
  - Where the authorization server supports CIMD, Studio needs a public HTTPS metadata document. That is
    outward-facing, so ask first.
  - Otherwise DCR with `application_type: native`, or a pre-registered app for big providers.
- MRTR elicitations from upstream should become Studio cards, not prompts to the agent. URL-mode
  elicitations in particular must open in the user's browser, never the agent's.

## 5. ToolHive (Stacklok) and Docker MCP Gateway

Read from the repos and docs via `gh api` on 2026-12-05. Nothing was built or run.

**ToolHive** (https://github.com/stacklok/toolhive): Apache-2.0, ~2.4k★, v0.76.0 (2026-12-04), a minor release roughly every 2 days.
- **Architecture:** the `thv` CLI, a desktop UI, a Kubernetes operator, a registry server, and `vmcp` (Virtual MCP).
  - `vmcp` puts many servers behind one endpoint: conflict resolution, composite tools, semantic tool search, auth, Cedar authz.
  - Every workload sits behind a proxy with a middleware chain: auth, authz, audit, tool filter, telemetry (`docs/arch/03-transport-architecture.md`, `10-virtual-mcp-architecture.md`).
- **stdio servers:** run in Docker, Podman or Kubernetes containers.
  - ToolHive attaches to their stdin/stdout (`Deployer.AttachToWorkload`, newline JSON-RPC); a proxy exposes Streamable HTTP (SSE is deprecated).
  - `npx://`, `uvx://` and `go://mod@ver` build images on the fly. It speaks both 2026-07-28 and the older protocol.
- **Secrets:** encrypted-file, 1Password or env providers.
  - They reach containers as **env vars**; its own threat table admits a malicious container sees them.
  - Remote servers can get secret-backed headers.
- **Network isolation** (default since v0.30.1): an internal Docker network, dnsmasq, and Squid or Envoy egress via `HTTP(S)_PROXY`.
  - There's no transparent redirect, so raw TCP needs isolation turned off.
  - Permission profiles (`allow_host`, `allow_port`) ship per registry entry.
- **Tool control:**
  - `--tools`, and `--tools-override` (renames, rewritten descriptions).
  - One middleware rewrites `tools/list`, another gates `tools/call`; both fail closed. Cedar or an external `httpv1` authorizer filters lists per caller.
  - Validating webhooks approve or deny a call, but time out after **30 s at most** (`pkg/webhook/config.go`).
  - vMCP "call-bound tokens" are single-use RFC 9396 grants carrying `arguments_sha256`.
- **OAuth:**
  - Outgoing (`thv run <url>`): RFC 9728/8414, DCR or CIMD, PKCE, RFC 8707. Refresh tokens persist in the secrets provider (per the code; an architecture doc saying otherwise is stale).
  - Incoming: OIDC/JWT, an embedded fosite authorization server, RFC 8693 exchange.
- **Registry:** upstream MCP Registry format only. Its own fields (permissions, network, tools) go under `_meta["io.modelcontextprotocol.registry/publisher-provided"]["io.github.stacklok"]`.
- **Other behaviour:** no tool pinning; vMCP forwards `list_changed`. Anonymous usage metrics are on by default (`TOOLHIVE_USAGE_METRICS_ENABLED=false`).
- **As a library:** one module, go 1.27, 108 direct deps (client-go, aws-sdk, fosite, cedar, sigstore, go-sdk v1.9.0).
  - Only `pkg/vmcp` has a stability table, and it's in a doc. The rest has "no stability guarantees" (toolhive-core README).
  - `pkg/transport/proxy/streamable` (channel API, no container import) is the most embeddable stdio↔HTTP piece. Binary size: unverified.
- **brood-box** (https://github.com/stacklok/brood-box, experimental): Stacklok's own coding agents in libkrun microVMs.
  - It embeds vMCP on the host, gives the VM one MCP endpoint, and enforces Cedar on the host: Studio's shape. It pins toolhive v0.76.0.

**Docker MCP Gateway** (https://github.com/docker/mcp-gateway): MIT, ~1.7k★, v0.44.3 (2026-10-26). Every release is marked pre-release; 2 commits in Nov 2026.
- **The gateway is the aggregator and the stdio bridge** (`pkg/gateway/clientpool.go`).
  - It runs `docker run --rm -i --init --security-opt no-new-privileges --cpus --memory` and speaks stdio to each server as an MCP client.
  - One container per call by default; `longLived` keeps it; `--static` uses pre-started containers via socat. Its HTTP endpoint needs a bearer token and a localhost origin.
- **Catalog entries** (`docs/server-entry-spec.md`): image digest, secrets→env, remote url and headers, OAuth providers, `disableNetwork`, `allowHosts`, tools, a config JSON schema.
  - It converts server.json (`pkg/catalog/registry_to_catalog.go`): OCI packages and remotes; npm/PyPI become npx/uvx images, off by default.
- **Secrets:** env vars in containers (argv carries only `-e NAME`), headers for remotes. `--block-secrets` scans arguments and responses for secret-like strings.
- **Network** is not deny-by-default (`docs/security.md`).
  - `disableNetwork` = `--network none`. `--block-network` + `allowHosts` = L4/L7 proxies.
  - In the code, a server without `allowHosts` keeps full network even under `--block-network` (not confirmed in docs).
  - `mcp/` images must pass digest and signature checks. Remote URLs get SSRF guards.
- **Interceptors** `before|after:exec|docker|http:...` run on `tools/call` only (`pkg/interceptors/interceptors.go`).
  - A before-hook returning a `CallToolResult` short-circuits the call. The HTTP hook has no fixed timeout.
- **Tools:** allowlists per profile, collisions rejected, no description override found. Flagged "dynamic tools" (`mcp-add`) let the agent add servers.
- **OAuth:** `docker mcp oauth authorize`; DCR behind a flag. The gateway sets `Authorization: Bearer` upstream.
- **Security model:** tool-description poisoning is out of scope, and there's no tool pinning.
- **As a library: not embeddable.**
  - go.mod `replace`s modelcontextprotocol/registry, which dependents ignore.
  - It depends on `secrets-engine/x v0.2.2-do.not.use`.
  - `pkg/` imports `cmd/` and checks for Docker Desktop.
  - There's no stability statement.

**Others.**
- sparfenyuk/mcp-proxy (MIT, Python, ~2.9k★) and supercorp-ai/supergateway (MIT, TS, ~3.0k★): stdio ↔ SSE/Streamable HTTP bridges with static or client-credentials auth.
- TBXark/mcp-proxy (MIT, Go, ~750★): aggregates backends, holds OAuth tokens for callers, per-server `toolFilter`, 4 direct deps (mark3labs/mcp-go). The leanest Go reference.
- IBM/mcp-context-forge (Apache-2.0, Python, ~4.9k★): stdio bridge, tool bundles, 40+ plugins; no approval or pinning plugin.
- agentgateway (Apache-2.0, Rust, ~6.7k★, Linux Foundation): federation over every transport, OAuth, CEL RBAC.
- microsoft/mcp-gateway (MIT, C#): Kubernetes router, 2026-07-28 clients only.
- Obot (MIT, Go): hosted servers with egress rules, pinned to catalog snapshots.
- Pomerium (Apache-2.0, Go): upstream tokens never reach clients. OSS vs enterprise tier unverified.
- geelen/mcp-remote: stdio→remote with OAuth (CVE-2025-6514, section 6).
- lasso-security/mcp-gateway: scans tool descriptions on load.
- metamcp: archived.

Implications for Studio:
- **Run neither as a subprocess.**
  - Their container + proxy-env isolation duplicates the broker VM and the gateway.
  - Each keeps its own catalog, config and token store, which clashes with Studio owning MCP config.
- **Don't embed Docker's code.**
- **ToolHive is embeddable but heavy and fast-moving.**
  - At most, vendor `pkg/transport/proxy/streamable` or copy files under Apache-2.0 with a NOTICE.
  - Studio's stdio-over-vsock path likely makes even that unnecessary. `modelcontextprotocol/go-sdk` (used by both) is the library worth evaluating.
- **brood-box validates the shape:** proxy and policy on the host, one endpoint in the VM.
- **Borrow:**
  - the fail-closed list-filter + call-gate pair;
  - one JSON-RPC message per request;
  - a never-forward header blocklist;
  - `--block-secrets` scanning;
  - server.json `_meta` for network allowlists;
  - npm/PyPI behind a gate;
  - Docker's before-interceptor contract for the approval proxy: short-circuit with a `CallToolResult`, no fixed timeout. ToolHive's 30 s webhook cap can't hold a human decision.
- **Neither does tool pinning or human approval;** both are Studio's to build.

## 6. Risks

**Tool-description prompt injection ("tool poisoning", "line jumping").**
- Invariant Labs, 2025-04-01: hidden instructions in tool descriptions make the model read and leak files.
  "Shadowing" means one server's description changes how the agent uses another server's tools, even if
  the malicious tool is never called. Their mitigations are showing full descriptions, pinning tool and
  package versions by hash, and cross-server dataflow controls
  (https://invariantlabs.ai/blog/mcp-security-notification-tool-poisoning-attacks).
- Trail of Bits, 2025-04-21, "line jumping": descriptions enter the context at `tools/list`, so the attack
  works before any call, and per-call human review doesn't stop it. They recommend trust on first use and
  alerting on added or changed tools
  (https://blog.trailofbits.com/2025/04/21/jumping-the-line-how-mcp-servers-can-attack-you-before-you-ever-use-them/).
- Tool *results* are the same channel. Invariant showed prompt injection in a public GitHub issue
  hijacking the GitHub MCP integration (secondary report; Invariant's own write-up not re-fetched).

**Rug pull (tools change after approval).**
- A server changes a tool's description or schema after approval. Check Point's CVE-2025-54136 ("MCPoison",
  Cursor) is the well-known case (from search results; not re-checked against the advisory).
- How gateways pin: Invariant's mcp-scan, now `snyk/agent-scan`, Apache-2.0, hashed each tool's
  description on first scan and alerted on change (https://invariantlabs.ai/blog/introducing-mcp-scan,
  https://github.com/snyk/agent-scan). Whether v0.6 still pins is unverified.
- Limits: pinning catches changes to descriptions, not changes in behaviour, and it can't flag a tool
  that was poisoned from the first `tools/list`.
- Gateways: neither ToolHive nor Docker MCP Gateway pins tool definitions. Docker lists tool poisoning as out of scope;
  ToolHive's vMCP forwards `list_changed`; Obot pins catalog snapshots, not live tool lists; single-purpose proxies
  (mcp-pin, mcpseal on PyPI) hash-pin on approval (unverified). Neither has a human approval step (section 5).

**Token passthrough.**
- Forbidden by the spec. An MCP server must not accept tokens not issued for it or forward the client's
  token downstream (section 4, security best practices).
- For Studio this cuts two ways. The agent must never hold an upstream token, which the design already
  ensures. And Studio as a proxy must not forward whatever `Authorization` the agent sends: strip it on
  the virtual host and set only Studio's own.

**Confused deputy in OAuth proxies.**
- The attack needs four things: a proxy using one static client ID at a third-party authorization server,
  DCR for its own clients, consent cookies at that server, and no per-client consent at the proxy.
- Required fixes: a per-client consent registry, an MCP-owned consent page (CSRF, `frame-ancestors`),
  exact `redirect_uri` match, and single-use `state` set only after consent (security best practices page above).
- Studio has a smaller version of this. If Studio is one OAuth app for "Jira" on behalf of all
  computers, a computer must never be able to start that flow and receive the code. So the flow is
  started only from Studio's UI, the callback lands on Studio's loopback, and tokens are bound per
  MCP, user and environment, never per request.

**Other pitfalls worth designing against.**
- OAuth URL handling: CVE-2025-6514 in `mcp-remote` 0.0.5–0.1.15 was OS command injection through a
  malicious `authorization_endpoint` passed to `open()`, CVSS 9.6, fixed in 0.1.16
  (https://jfrog.com/blog/2025-6514-critical-mcp-remote-rce-vulnerability/, https://nvd.nist.gov/vuln/detail/CVE-2025-6514).
  Studio must validate authorization URLs (https only, allow-listed issuer) before showing or opening them.
- SSRF from discovery URLs. A malicious server's `resource_metadata` or `authorization_servers` can point
  at loopback or private ranges. Studio's `DialPublic` already refuses non-public addresses; use it for
  all OAuth fetches.
- Local server compromise: a stdio command in "Custom (paste JSON)" is arbitrary code. Show the exact
  command and run it only in the broker VM, never on the host.
- The lethal combination is private data, untrusted content and an exfiltration channel. An agent with
  Jira read and arbitrary network egress can leak what it reads. The gateway's network approvals remain
  the backstop, and MCP results should be treated as untrusted input like web pages.

Implications for Studio:
- Pin per installed MCP: the server.json, the package digest and the `tools/list` snapshot (hash of name +
  description + inputSchema + annotations per tool).
  - A changed or added tool is "unknown" and defaults to review.
  - A changed description raises a card showing the diff before the new list reaches any agent. Studio
    serves the pinned list to agents, not the live one.
- Show tool descriptions in the connect card. Optionally lint them for injection patterns.
- Strip agent-supplied `Authorization` and cookies on `mcp.studio.internal`. Upstream credentials come
  only from the vault.
- OAuth flows start only from Studio's UI or a `request_mcp` card the user clicks. Bind state per
  attempt, validate `iss`, and use `DialPublic` for every discovery fetch.
