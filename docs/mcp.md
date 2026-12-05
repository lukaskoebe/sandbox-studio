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
guide is `site/src/content/docs/mcp-servers.md`. Templates, the registry, stdio servers in a
broker VM and sign-in with OAuth are later stages.

## Setting a server up

`POST /api/environments/{env}/mcp` takes custom JSON and the values of its fields:

- A `server.json` of the MCP registry with `remotes`: `streamable-http` or `sse`, and its
  `headers` and URL `variables` as fields.
- A Claude-style `mcpServers` entry with one server of `type` `http` or `sse`, and `url` and
  `headers`. A header's `${VAR}` becomes a secret field named `VAR`. A header with a literal
  value becomes a secret field whose value the JSON already holds.

Studio refuses `command` and `packages` (stdio comes later), plain `http://`, a user name or
password in the URL, and the headers Studio sets itself, such as `Host`. The slug comes from the
name, and `studio` is taken: it is Studio's own MCP server in every harness.

Before it stores anything, Studio connects with the values given and lists the tools. A server
that refuses the credentials or can't be reached is refused with 422, and nothing is kept.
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
| `GET /mcp`, `POST /mcp` | list; set up from custom JSON with `values`, `secretIds`, `assignAll`, `sandboxIds` |
| `POST /mcp/parse` | reads custom JSON for the form: the suggested slug, the remotes and their fields, and which fields the JSON already filled. Echoes no value |
| `GET`, `PATCH`, `DELETE /mcp/{id}` | `PATCH` takes `title`, `off`, `values` and `secretIds` |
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
