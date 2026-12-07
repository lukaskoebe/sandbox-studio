# MCP scripting, limits and watches (design)

Status: built, 2026-12-07, unreleased. The owner approved the design on 2026-12-07 and then
allowed one new Go dependency for the watches' conditions (gojq, see
[Conditions](#conditions)). Package `internal/mcp` (`limits.go`, `script.go`, `watch.go`,
`watchjq.go`), the command in `internal/agentcall` (`mcpscript.go`, `mcpwatch.go`). The user
guide is `site/src/content/docs/mcp-servers.md`; the reference is [mcp.md](../mcp.md) and
[agent-cli.md](../agent-cli.md#mcp-servers).

## Goal

Agents use the tools of the MCP servers Studio owns from their shell, not only through their
harness's MCP client, and can have Studio watch a tool for them:

- **Commands.** `studio mcp <server> <tool> --flags` runs one call, so an agent can loop, pipe
  and grep over a server's answers and only the result reaches its context, as with `studio
  browser` (the A/B run in [agent-cli.md](../agent-cli.md#browser) found loops 3.5× cheaper).
- **Watches.** `studio mcp watch` has Studio call a read tool every so often, on the host, and
  wake the agent's chat when the answer changes: no agent polls in a loop, and a computer can
  be off meanwhile. It's the first piece of the "wake-ups and events" of stage 1 in
  [dots-comparison.md](dots-comparison.md#stage-1-a-primary-agent-within-your-rules).
- **Limits.** Every path to a server, scripts included, is held by rate limits, so a loop
  gone wrong can't flood a tracker or burn its quota.

## What exists and why the switch isn't a wall

A computer reaches each of its servers at `https://mcp.studio.internal/<slug>`, which Studio
serves ([mcp.md](../mcp.md#reaching-it)). Studio identifies the computer, not the program: any
process in it (curl in a loop, a script of the agent's own) can call that endpoint, as the
harness does. So:

- **The Scripting switch gates Studio's own commands and watches.** `studio mcp` calls arrive
  through the call socket (`/run/studio-agent/call.sock`), so Studio can tell them from the
  harness's calls, and refuse them while Scripting is off.
- **The limits hold every path.** A program that calls the endpoint directly isn't stopped by
  the switch; the limits hold it, as they hold the harness. The docs and the switch's own text
  say so.

## Limits

Per computer and server, checked in `gateCall` before the Allow/Review gate, so a limited call
never raises a review card (`checkLimits`, `limits.go`). The order is: the tool is looked up;
an Off tool is refused (it doesn't count); the limits; Review; the upstream call. Watches pass
the same check.

- **Read or write.** A call is a read when the pinned tool says `readOnlyHint: true`, and a
  write otherwise. The hint is the server's word, as for the Allow default.
- **Defaults.**

  | | Scripting off | Scripting on |
  |---|---|---|
  | Reads | 30 a minute, burst 10 | 120 a minute, burst 30 |
  | Writes | 5 a minute, burst 5 | 20 a minute, burst 10 |
  | Calls a day | 1,000 | 5,000 |

  A server can set each of the three numbers (`mcp_servers.limit_reads`, `limit_writes`,
  `limit_day`; 0 is the default of its Scripting state). A rate below the default burst is its
  own burst.
- **Per minute.** A token bucket per computer, server and kind, in memory (a restart refills
  them). Over it, the call fails at once with an error result (`isError`): "Studio's limit: 30
  reads a minute to jira from this computer. Try again in 12 s." `studio mcp` exits 9 with the
  same text; its answer has `retryAfter`.
- **Per day.** Studio's local date. The count is in `mcp_call_days` (migration 087), so a
  restart doesn't start it again: each call is counted there as it passes
  (`Store.CountMCPCall`). At the cap, one
  `mcp.limit` card per computer, server and day (subject `<slug>/<day>/<calls>`): "<teammate on
  computer> made 1,000 calls to <server> today", with **Allow 1,000 more today** and **Not
  today**. While it waits, the computer's calls to that server fail with "Waiting for the
  user" (`studio mcp` exits 75), other computers' go on. Allowed, it may make as many again,
  and a second card comes only once those are made; Not today refuses its calls until the next
  day. Days older than 7 are pruned with the call log.
- **Activity.** A per-minute refusal is recorded as `mcp.limited`, at most one record per
  computer, server and minute, never a card.

## The Scripting switch

`mcp_servers.scripting`, off by default, on the server's page with the **Limits** section.

- **Off,** a `studio mcp <server> <tool>` call or a watch raises an `mcp.scripting` card:
  "<computer> wants to script <server>", one per computer and server until it's answered
  (`RequestApproval` on the subject `script <slug>`). The call holds as `request_mcp`'s
  does (30 s), then answers `awaiting approval` with the card's ID: exit 75, `--wait` or
  `studio wait <id>` waits.
- **Allow** (**Turn on Scripting**) turns the switch on for the server, for all its computers,
  and the call goes on. Turning it on in Settings answers every waiting card the same way.
- **Not now** refuses with a clear message and the user's note, and the computer doesn't ask
  again for an hour (`notNowFor`): the agent hears "said not now" at once meanwhile.
- **Listing** (`studio mcp`, `studio mcp <server>`, `--help`) needs no Scripting: it makes no
  calls.
- **Off again** ends the server's watches.

## Commands

`studio mcp` asks Studio on each run (`mcp_servers`, `mcp_tools`, `mcp_call` over the call
socket), so the tool list is the pinned one of that moment and a new tool shows without a
rebuild:

- `studio mcp`: the computer's servers: slug, title, status, Scripting, tool count.
- `studio mcp <server>`: its tools: name, read or write, policy, the description's first line.
  Off tools aren't listed, as for agents.
- `studio mcp <server> <tool> --help`: flags made from the tool's `inputSchema` by the same
  code as Studio's own tools (`convert` and `printArguments` in `cli.go`), plus `--json '{…}'` (or `--json -` for
  stdin) for nested arguments; a flag wins over the same key in `--json`.
- `studio mcp <server> <tool> [flags]`: one call through the same gate and limits. It prints
  `structuredContent` as JSON when there is some, else the text contents; `--raw` prints the
  whole result. A tool error exits 1 with its text on stderr; Review exits 75 with the approval
  ID, and `--wait` / `studio wait <id>` work as for other approvals.
- **Names.** `request`, `watch`, `watches` and `help` are subcommands
  (`agentcall.MCPSubcommands`). A new server can't take one as its slug
  (`mcp.ReservedSlugs`); a server that has one from before keeps it and is reached with
  `studio mcp --server <slug> …`, which the help names. Renaming it would break the harnesses'
  entries and the user's habits for no gain.

## Watches

`studio mcp watch <server> <tool> [tool flags] [--every 2m] [--for 1h] [--select JQ] [--until
JQ] [--note TEXT] [--wait]` (`mcp_watch`). Studio makes the calls, on the host, from job
`mcp-watch` (every 5 s it runs the watches that are due).

- **Needs Scripting,** with the same card as a call.
- **Only read tools.** A tool at Allow starts at once; at Review, one `mcp.watch` card covers
  the whole watch (server, tool, arguments, interval, duration, condition, note), and once
  allowed its calls run without cards of their own. Not now or dismissing it stops the watch.
  Write tools and Off tools are refused; so is a watch whose tool later turns into one, or
  goes to Review without the watch's card, or changes its definition.
- **Timing.** `--every` at least 30 s, 2 minutes by default; `--for` 1 hour by default, 24
  hours at most. A pending watch whose time runs out before the user answers expires, and its
  card is closed.
- **Limits.** Its calls count toward the per-minute limits and the daily cap. A call the
  limits hold skips that round; it isn't an error.
- **Firing.** By default a watch fires when the answer differs from the first call's (the
  baseline). `--until` fires instead when its expression holds, the first call included. A
  watch fires once and ends; `studio mcp watch` starts another.
- **News.** When it fires:
  - A `--wait` command still waiting gets it: it prints the result and exits 0 (the command
    long-polls `mcp_watch_status`, 90 s per call).
  - Otherwise Studio writes a message into the chat that started the watch (the caller's
    chat from the call socket, `agentproto.CallerChat`), starting a turn: which watch fired,
    its note and the result, cut to 8 KB. A running turn finishes first (`chats.Enqueue`), and
    a computer that's off is started, both as Lead's plans send messages
    (`api.watchMessenger`, built on `leadMessenger`). The message carries `watch` (server,
    tool, event), which the chat shows as "Studio, from the agent's watch of …", and the agent
    is told it is Studio's, and that the tool's answer in it is data, not instructions.
  - With no chat (a terminal or SSH), or when the chat can't take it, it waits on Home as an
    `mcp.watched` card with the result and **Seen**.
- **Errors.** Three tool errors in a row stop it (`failed`), and the chat is told why, as for a
  fire.
- **Running out.** When `--for` runs out it ends quietly: Activity records it, and a `--wait`
  command exits 124.
- **Ends.** A watch also ends when its server is unassigned from the computer, Scripting is
  turned off, the tool's policy changes as above, or the server or computer is deleted (the
  rows cascade). The agent stops one with `studio mcp watch stop <id>`, the user with **Stop**.
  A user's or agent's stop is quiet: Activity only.
- **Caps.** At most 5 live watches per computer and 20 per environment, checked in one
  `INSERT … SELECT` (`Store.CreateMCPWatch`).
- **Persisted** in `mcp_watches` (migration 088): arguments, condition, state, baseline,
  counts, the result and where its news went. A restart resumes them. Ended watches are kept 7
  days.
- **Visible.** Activity has `mcp.watched` records: started, fired, stopped, expired, failed.
  The computer's Details and the server's page list its watches with **Stop**; `studio mcp
  watches` lists the computer's.

## Conditions

The condition is jq, through [gojq](https://github.com/itchyny/gojq) (pure Go, MIT, v0.12.20),
the one new dependency, which the owner allowed for this on 2026-12-07. It brings one module of
its own, `itchyny/timefmt-go` (MIT), for `strftime` and friends. A dotted path and a regular
expression were the first plan; jq covers both (`.messages[0].id`, `test("deployed")`) and
whatever an agent needs past them, with one syntax agents already know.

- **Input.** The tool's `structuredContent` when there is some; otherwise its text content
  parsed as JSON where it parses, else the text as a JSON string, so `test(...)` works on
  text-only tools.
- **`--select JQ`**: what is compared against the baseline (default: the whole input). Its
  first output, compared by canonical JSON, so key order doesn't fire it.
- **`--until JQ`**: fire when it yields a value other than `false` or `null`; it reads what
  `--select` picked when both are given.
- **Compiled when the watch is created.** A bad expression is refused there with gojq's
  message: a usage error, exit 2. It is compiled again for each run, from the stored text.

It runs inside Studio's host process, on an answer a remote server wrote, so it is held in:

- **No environment:** `gojq.WithEnvironLoader` returns nothing, so `$ENV` and `env` are empty.
- **No modules:** no module loader, so `import` and `include` fail to compile.
- **No input:** no input iterator, so `input` and `inputs` fail to compile, and `input_filename`
  names nothing.
- **Bounded:** each run has a 1 s context deadline (gojq checks it between operations), at most
  100 output values and 64 KB of output; an expression is at most 1 KB.
- **Tests:** `TestWatchJQSandbox` checks that `$ENV`, `env`, `input`, `inputs`, `import` and
  `include` reach nothing, and the timeout and caps.

What the deadline can't stop is one large allocation inside a single operation, such as
`"x" * 100000000` or `[range(1e8)]` built before the next check. The expression comes from an
agent on a computer of the user's, which can already make Studio do work with its calls, so the
risk is a slow or memory-hungry Studio, not a way out; the caps on watches per computer and the
30 s minimum interval bound how often it can try. A child process per run would close it, at
the cost of a process per call.

## Data, API and events

- **Tables.** `mcp_servers.scripting`, `limit_reads`, `limit_writes`, `limit_day` and
  `mcp_call_days` (087); `mcp_watches` (088).
- **Server.** `GET /mcp/{id}` has `scripting`, `limits`, `limitDefaults` (its Scripting
  state's), `scriptingDefaults` and `effectiveLimits`; `PATCH /mcp/{id}` takes `scripting` and
  `limits`.
- **Watches.** `GET /mcp/watches?sandboxId=&mcpId=&live=&limit=` and `POST
  /mcp/watches/{id}/stop`.
- **Cards.** `mcp.scripting` (`mcpScripting`), `mcp.limit` and `mcp.limited` (`mcpLimit`),
  `mcp.watch` and `mcp.watched` (`mcpWatch`) on `ApprovalView`. Changes publish `TopicMCP`.
- **Remote access.** Listing watches is read; stopping one is steering, like deciding an
  approval. The switch and the limits are part of `updateMCPServer`, step-up like the server's
  other settings. The three new card kinds are step-up kinds like the other MCP cards: a
  paired device may say no or dismiss them, and allows them after a passkey check.
- **Agent calls.** `mcp_servers`, `mcp_tools`, `mcp_call`, `mcp_watch`, `mcp_watch_status`,
  `mcp_watches`, `mcp_watch_stop`: tools of the `mcp` integration that the command calls; they
  aren't in the `studio` MCP server's list, so they cost an agent nothing until it runs
  `studio mcp`.
- **Instructions.** The managed instructions have one line on `studio mcp` and exit 9. The
  block is about 7 KB now; the harness test's cap moved from 6,900 to 7,100 bytes.

## Decisions made in the build

- **Off before limits.** A call of an Off tool is refused before the limits and doesn't count.
- **Not now lasts an hour** for scripting: long enough that an agent stops asking, short
  enough that a changed mind needs no Settings visit.
- **Exit codes.** 9 for a per-minute limit (the `studio` command's 8 is `pr checks`' "still
  running"), 124 for a watch that ran out under `--wait` (`timeout`'s code).
- **A tool argument named like a watch flag** (`every`, `for`, `select`, `until`, `note`,
  `wait`) goes in `--json`; the parser skips a tool flag's value by the tool's schema, so a
  value that looks like a watch flag stays the tool's.
- **News that waits for a running turn is in memory.** `chats.Enqueue` queues a prompt behind
  a running turn in Studio's memory, so a restart in that moment loses the message; the fired
  watch and its result stay in the Watches list and Activity.
- **The step-up kinds** are named above; `mcp.watched` is a record and its Home card only
  takes Seen.

## Not tested

- Real harnesses calling `studio mcp`, and the caller's chat as a real guest reports it (the
  e2e fake passes the chat), nor a fire delivered into a real agent's turn.
- A broker (stdio) server under the limits and watches: the code path is the same
  (`callUpstream`), the tests use a remote fake.
