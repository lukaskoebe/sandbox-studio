# MCP servers Studio owns

Studio can own an MCP server for an environment: Jira, Linear or any other remote MCP server.
Studio keeps its credentials, and its computers reach it at
`https://mcp.studio.internal/<slug>`, through the gateway, with no credentials of their own.
Studio is the MCP client of the real server. It pins each tool's definition and passes each call
through a gate, which can ask the user first. Package `internal/mcp`; the design and the user's
decisions are in [design/mcp-servers.md](design/mcp-servers.md).

Stage 1 is built: remote servers, set up from custom JSON in Settings → MCP servers
(`web/src/components/settings/mcp*.tsx`), with the `mcp.call` and `mcp.tools` cards on Home
and a **Restart to apply** chip on a computer's screen (`web/src/components/mcp/`). The user
guide is `site/src/content/docs/mcp-servers.md`. Stage 3's server side is built too:
[local servers](#local-servers), npm and PyPI packages that run in a broker VM of their own,
through the API; the Settings page doesn't set them up yet. Templates, the registry, OCI images
and sign-in with OAuth are later stages.

## Setting a server up

`POST /api/environments/{env}/mcp` takes custom JSON and the values of its fields:

- A `server.json` of the MCP registry with `remotes`: `streamable-http` or `sse`, and its
  `headers` and URL `variables` as fields.
- A Claude-style `mcpServers` entry with one server of `type` `http` or `sse`, and `url` and
  `headers`. A header's `${VAR}` becomes a secret field named `VAR`. A header with a literal
  value becomes a secret field whose value the JSON already holds.
- A package: a `server.json` with `packages`, or a Claude-style entry with a `command`. These
  are [local servers](#local-servers).

Studio refuses plain `http://`, a user name or password in the URL, and the headers Studio sets
itself, such as `Host`. The slug comes from the name, and `studio` is taken: it is Studio's own
MCP server in every harness.

Before it stores a remote server, Studio connects with the values given and lists the tools. A
server that refuses the credentials or can't be reached is refused with 422, and nothing is kept.
A package is stored at once and installed afterwards.
Each secret field's value goes into the vault as a studio-only secret, `MCP_<SLUG>_<FIELD>`,
which no computer is sent ([secrets vault](network.md#secrets-vault)). An existing secret can be
given instead (`secretIds`). A secret a server uses can't be deleted (409); a new value
(`PATCH /mcp/{id}`) is tried first, like a setup. Deleting the server deletes the secrets it
made.

A server is assigned to every agent and plain computer of its environment, present and future,
unless the user picks some (`PUT /mcp/{id}/assignments`). Builds and system VMs never get one.

## Reaching it

`mcp.studio.internal` is a [virtual host](network.md#gateway-pipeline) of the `mcp`
integration. The gateway terminates TLS with the environment's CA and hands the request to a
stateless go-sdk server, one per slug. A computer the server isn't assigned to gets an MCP error
that Studio has no such server for it.

Towards the agent:

- Studio answers `tools/list` from the pinned tools and `tools/call` through the gate. It never
  forwards anything else of the agent's request: not its `Authorization`, `Cookie` or
  `Mcp-Session-Id` headers.
- Studio never answers with 401 or `WWW-Authenticate`, which would start a harness's own OAuth
  flow. A server that refuses Studio's credentials gives the agent an MCP error (code -32000)
  saying so, and that the user updates them in Studio. The server's status becomes
  `needs-login` until a call works again.

Towards the server:

- One client session per server and computer, over Streamable HTTP. A 4xx other than 401 and
  403 at the start falls back to the old HTTP+SSE transport. A session idle for 15 minutes is
  closed.
- Studio adds the server's headers, with the secrets' values, to every request. It dials public
  addresses only, as the gateway does for a computer, and follows a redirect only to the same
  origin.
- A connection gets 30 seconds, a call 4 minutes. A result over 256 KiB is dropped, and the
  agent gets an error asking for less. Secret values of four characters or more are masked in
  results and errors, also as JSON escapes them.

## Local servers

A package runs in a broker VM of its own, of the kind `mcp-broker`, one per server
(`internal/sandboxes/broker.go`, `internal/mcp/broker.go`). A broker isn't a computer: it isn't
listed, and it has no teammate, no security level and none of the environment's secrets. Like
the browser VM, it is created from the base image when first needed, started when needed, and
stopped after 10 idle minutes.

**What Studio takes.**

- `server.json` `packages` of `registryType` `npm` or `pypi`, from the default registry, at an
  exact version, over `stdio`. An OCI package isn't usable yet; the setup says so, and the others
  still are. The arguments become fields, as `named` (`--flag=value`) or `positional`.
- A Claude-style entry whose `command` is `npx` or `uvx`, with an exact version: `pkg@1.2.3`, or
  for `uvx` also `pkg==1.2.3`. `npx -p` and `uvx --from` pick a program of the package. Studio
  refuses any other command, a range or `latest`, and options it doesn't know, such as
  `--registry`. The other `args` are the program's arguments, where `${VAR}` is a field. Each
  `env` entry is a secret field: `${VAR}` names it, and a literal value is one the JSON holds.

A secret never goes on a command line: a `server.json` argument with `isSecret` is refused. So is
an env name the guest sets itself, such as `PATH` or `NODE_OPTIONS`.

**The command.** The parse and the server have `command`: the install's steps as shell lines,
the hosts the install reaches, the program with its arguments, and its env. Secrets show as
`****`; a field in placeholder mode shows its placeholder. The UI shows it before the install.

**The install.** The setup answers 201 at once, with the status `installing`, and the install
runs in the background. Studio starts the broker and asks its guest agent to install
(`mcp-install`, [guest agent](guest-agent.md#mcp-broker-streams)):

- npm: `npm install --prefix /opt/mcp/<slug> … <pkg>@<version>`. The pin is the lockfile's
  integrity of the package.
- PyPI: a venv made by uv, then `uv pip compile --generate-hashes` and `uv pip install
  --require-hashes`. The base image has no uv, so mise fetches uv 0.8.22 and checks it. The pin
  is the SHA-256 hashes of the release's files.

The registry's hosts (`agentproto.MCPInstallHosts`) need no card while the install runs, and only
then. The install runs as the agent user, then the directory becomes root's. It records the one
program a process may run (`.studio-install.json`), and gets 10 minutes. Studio then starts one
process to list the tools, pins them as for a remote server, and stops the broker. The status
note says which step runs, and each change publishes an event. A failed install sets the status
`failed` and keeps its output for `GET /mcp/{id}/log`. If Studio stops during an install, the
server is `failed` when it starts again.

A reinstall (`POST /mcp/{id}/install`) installs again in the same broker, whose network rules and
process files stay. It must find what the first install pinned: the same integrity for npm, and
for PyPI no file the first install didn't have. Otherwise the server fails, and the log says what
was pinned and what was found.

**Processes.** A computer's first call starts the broker and a process for that computer (`mcp`):
the recorded program with the arguments, and the env with the fields' values, in
`~/mcp/<slug>/<computer>`. Studio speaks MCP over the process's stdio (go-sdk's `IOTransport`)
where it speaks HTTP to a remote server. The gate, the pinning, the policies and
`https://mcp.studio.internal/<slug>` are the same. A process idle for 10 minutes stops. At most 8
run at once; a ninth waits up to 10 seconds while Studio stops the one used least recently. A list
comes from the pinned tools and never starts the broker. A test does.

**Secrets.** Each secret field has one of two modes:

- Value, the default: the process's env holds the value. It stays in the broker, which no
  computer can reach.
- Placeholder (`placeholders`, by field, with the hosts the server sends it to): the env holds a
  placeholder, `studio-` and 32 base32 characters. The gateway swaps it for the value in that
  broker's HTTPS requests to those hosts, in headers, the path and the query, as for any secret
  ([secrets vault](network.md#secrets-vault)). It fails where a server signs with the value or
  checks its format.

**Network.** No level, curated list or reviewer decides a broker's connections: rules do, and
only the broker's own and the denies. A rule that allows a host for the environment or a teammate
allows computers, not brokers: otherwise a server, and a secret it holds, could reach every host
the user allowed them (`brokerRules` in internal/policy). A host no rule covers raises the usual
`network` card, which names "<title> MCP server". The rule it makes is the broker's alone, whatever
scope the decision names: one for the environment would let every computer reach the host. Deleting the server deletes the broker, with its disks and rules.

## Tools and policies

Studio keeps each tool's definition as the server listed it, with its hash. Each tool has a
policy:

- `allow`: calls go through.
- `review`: each call raises an `mcp.call` card.
- `off`: agents don't see the tool, and a call to it is refused.

At setup, a tool the server marks read-only (`readOnlyHint`) starts at `allow`; every other
starts at `review`. The hint is the server's word only, so the user can change either.

Studio lists the tools again on a test, on each new session, and every 15 minutes. A new or
changed tool is listed to agents at once, at `review`, even one that was allowed, and raises an
`mcp.tools` card with the definition before and after. The tool's state is `changed` until the
user decides the card or sets the tool's policy. A tool the server no longer lists is `removed`:
it is left out of the list, and its card says so. Allow on the card takes note of the changes;
Deny turns the new and changed tools off.

## The gate

A call to a tool at `review` raises an `mcp.call` approval through
`Store.RequestExactApproval`. Its subject is `<slug>/<tool>/<hash>`, where the hash is 16 hex
digits of the SHA-256 of the canonical arguments, so the same call made twice waits on one
card. Studio holds the call for up to 30 seconds:

- Allowed in time, Studio makes the call and the agent gets the server's answer.
- Denied, the agent gets an error result with the user's note.
- Undecided, the agent gets an ordinary result: "Queued for review (approval `<id>`)", and that
  `studio wait <id>` prints the result. The card stays. Allowed later, Studio makes exactly that
  call, with the arguments on the card, and keeps the answer on the approval: `studio wait`
  ([agent command](agent-cli.md)) prints it.

**Always allow this tool** (`remember`) sets the tool to `allow`. A tool whose definition
changed after the call was made doesn't run: the agent is told to make the call again, against
the new definition.

Every call goes into the server's call log (`GET /mcp/{id}/calls`): the computer, the tool, a
hash of the arguments (never the arguments), who decided and how it went. The log keeps 7 days,
at most 5,000 calls per server (job `mcp-prune`).

## In the harnesses

A computer's config carries system files (`agentproto.Config.System`), which the guest writes as
root, mode 0644, atomically. It writes only the paths in `agentproto.SystemPaths` and removes
those it wrote before that the config no longer carries. A computer with no MCP server gets none,
and its harnesses' own MCP settings work as before.

| | Claude Code | Codex | OpenCode 2.4.5 |
|---|---|---|---|
| File | `/etc/claude-code/managed-settings.json` | `/etc/codex/config.toml` and `requirements.toml` | `/etc/opencode/opencode.json` |
| Servers | `managedMcpServers`, `type: http` | `[mcp_servers.<slug>]` with `url` | `mcp.<slug>`, `type: remote`, `oauth: false` |
| Lock | `allowManagedMcpServersOnly`, with `allowedMcpServers` naming the commands of `studio-agent mcp` and `studio-agent claude-permission` | `requirements.toml` lists the allowed servers: `studio` by its exact command, the rest by URL | `policies`: `mcp.use` denied for `*`, allowed for `studio` and each server |
| Timeouts | `MCP_TOOL_TIMEOUT` 300 s | `tool_timeout_sec = 300`, `startup_timeout_sec = 30` | `timeout` 300 s |

The lock keeps an agent from adding MCP servers of its own while Studio owns some, and keeps
Studio's own `studio` server working: the TUI's `--mcp-config`, the ACP `session/new` servers and
the subscription shim's plugin all run `studio-agent mcp`. Spike S14
([spikes](spikes.md)) settled the Claude and Codex forms. The tool timeout is longer than the gate
holds a call. `internal/harness/testdata/mcp-system.golden` has the files for one server.

Harnesses read their MCP config when they start. Claude Code's TUI picks up a change of the
managed settings while it runs; the others, and every chat agent, need a restart. Studio records
the set of servers each chat agent and harness session started with, in memory.
`GET /sandboxes/{id}/mcp` says whether one of them started with another set (`restartNeeded`)
and which (`stale`), for a **Restart to apply** chip.

## API and events

Under `/api/environments/{env}`:

| Endpoint | Does |
|---|---|
| `GET /mcp`, `POST /mcp` | list; set up from custom JSON with `values`, `secretIds`, `assignAll`, `sandboxIds`, and for a package `package` (which one) and `placeholders` |
| `POST /mcp/parse` | reads custom JSON for the form: the suggested slug, the remotes and packages with their fields, which fields the JSON already filled, a package's `command`, or why it can't be used (`unusable`). Echoes no value |
| `GET`, `PATCH`, `DELETE /mcp/{id}` | `PATCH` takes `title`, `off`, `values`, `secretIds` and `placeholders`. A package server has `transport` `stdio`, `install`, `command`, `placeholderHosts` and `installing` |
| `POST /mcp/{id}/install` | reinstalls a package server: 202; 409 while an install runs, 422 for a remote server |
| `GET /mcp/{id}/log` | a package server's last install output (`install`), and its processes' stderr while the broker runs (`processes`, by computer) |
| `PUT /mcp/{id}/assignments` | `{all, sandboxIds}` |
| `GET /mcp/{id}/tools`, `PATCH /mcp/{id}/tools/{name}` | the pinned tools, with `definition` and `before`; `{policy}` |
| `POST /mcp/{id}/test` | connects and lists the tools; `changed` says the list differed |
| `GET /mcp/{id}/calls` | the call log, newest first |
| `GET /sandboxes/{id}/mcp` | the computer's servers, the hash of the set, `restartNeeded` and `stale` |

Without a configured service the endpoints answer 501. Changes publish `events.TopicMCP`
(`mcp`), with the server as `ID`. Cards are on `TopicApprovals`, and `ApprovalView` carries
`mcpCall` (`mcp.CallPayload`) or `mcpTools` (`mcp.ToolsPayload`). They are decided with the
decide endpoint: `allow`, `deny` with a `note`, or `dismiss`, and `remember` on `mcp.call`.

## Tests

`internal/mcp` runs against a fake server in both protocol eras (`fake_test.go`): headers that
mustn't be forwarded, no 401 to the agent, masking and the cap, policies, changed tools, and the
gate's hold, queue and outcome. `internal/harness/mcp_test.go` checks the files, and
`internal/guest` checks that a path off the list is refused. In the e2e build the fake
upstream serves an MCP server at `https://mcp.example.test/mcp`, and the fake guest calls
`mcp.studio.internal` through the gateway (`POST /api/e2e/sandboxes/{id}/mcp`);
`web/e2e/mcp.spec.ts` goes through setup, the locks, an allowed tool and the gate, then through
the UI: Custom JSON, the form, a call allowed on its card, and a changed tool's diff card.

For local servers, `internal/mcp/package_test.go` checks parsing, command lines and pins, and
`broker_test.go` runs installs and processes against a fake broker and guest: install hosts,
idle stops, masking, placeholder mode, a tampered reinstall and the process cap.
`internal/guest/mcp_test.go` checks what `StartMCP` may run, and `internal/policy` that no level
applies to a broker and that its rules are its own. In the e2e build a broker's fake guest
installs by reaching the registry, and its process is a scripted stdio server
(`internal/e2e/broker.go`). `web/e2e/mcp-broker.spec.ts` sets one up with its key in placeholder
mode, calls it from a computer, allows its host on the card, and checks that the gateway swapped
the key in.
