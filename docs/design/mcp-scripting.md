# MCP scripting, limits and watches (design)

Status: built 2026-12-07, released in v0.37.0. The owner approved the design on 2026-12-07 and then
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

- **Read or write.** A call is a read when the pinned tool says `readOnlyHint: true`, or the
  user turned on **Treat as read** for it (`mcp_tools.treat_as_read`), and a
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
  same text; its answer has `retryAfter`. The call log keeps one `limited` row per computer,
  tool and minute with a `count` of the calls it stands for (`Store.AddMCPLimitedCall`), so a
  program that keeps trying can't flood it.
- **Per day.** Studio's local date. The count is in `mcp_call_days` (migration 087), so a
  restart doesn't start it again: each call is counted there as it passes
  (`Store.CountMCPCall`). At the cap, one
  `mcp.limit` card per computer, server and day (subject `<slug>/<day>/<calls>`): "<teammate on
  computer> made 1,000 calls to <server> today", with **Allow 1,000 more today** and **Not
  today**. While it waits, the computer's calls to that server fail with "Waiting for the
  user" (`studio mcp` exits 75), other computers' go on. Allowed, it may make as many again,
  and a second card comes only once those are made; Not today refuses its calls until the next
  day. The answer and the day's row change in one transaction (`Store.DecideMCPLimitCard`),
  which also clears the row's card, so no call can see the card answered but the row not yet
  changed and raise a second one. Closing the card without an answer refuses the computer's
  calls to the server for an hour, then Studio asks again. A card that still waits is closed
  (`expired`) when its day ends, by the first call of the next day and by the watch job, and
  (`raised`) when the calls go through again because the user raised the limit or turned
  Scripting on. Folded on Home its buttons are **Not today** and **Allow more**. Days older than
  7 are pruned with the call log.
- **Activity.** A per-minute refusal is recorded as `mcp.limited`, at most one record per
  computer, server and minute, never a card.

## The Scripting switch

`mcp_servers.scripting`, off by default, on the server's page with the **Limits** section.

- **Off,** a `studio mcp <server> <tool>` call or a watch raises an `mcp.scripting` card:
  "<teammate on computer> wants to script <server>", one per computer and server until it's
  answered (`RequestApproval` on the subject `script <slug>`). The card says what Allow does
  and for whom: "30 → 120 reads a minute, 5 → 20 writes, 1,000 → 5,000 calls a day", for every
  computer that has the server (`limitsNow`, `limitsOn`). The call holds as `request_mcp`'s
  does (30 s), then answers `awaiting approval` with the card's ID: exit 75, `--wait` or
  `studio wait <id>` waits.
- **Allow** (**Turn on Scripting**) turns the switch on for the server, for all its computers,
  and the call goes on. Turning it on in Settings answers every waiting card the same way.
- **Not now** refuses with a clear message and the user's note, and the computer doesn't ask
  again for an hour (`notNowFor`): the agent hears "said not now" at once meanwhile. Closing
  the card without an answer does the same, without a note.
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
  code as Studio's own tools (`convert` and `printArguments` in `cli.go`), plus `--args '{…}'`
  (or `--args -` for stdin) for nested arguments; a flag wins over the same key in `--args`.
- `studio mcp <server> <tool> [flags]`: one call through the same gate and limits. It prints
  `structuredContent` as JSON when there is some, else the text contents; `--json` prints the
  whole result, as `--json` means "print JSON" across `studio` (`--raw` is the same). A tool
  error exits 1 with its text on stderr; Review exits 75 with the approval ID, and `--wait` /
  `studio wait <id>` work as for other approvals.
- **The command's flags and the tool's.** `-h` and `--help` always mean help. For the
  command's other flags (`--args`, `--json`, `--raw`, `--wait`, and a watch's), when the
  tool's schema has a property of the same name, the tool's argument wins as a flag after the
  tool; the command's own flags can always go before the server (`studio mcp --json <server>
  <tool> …`), where nothing is ambiguous. The help lists each flag once and says which only go
  before the server; a tool's argument named `h` or `help` goes in `--args`.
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
  the whole watch (server, tool, arguments, interval, duration, condition, note) and says what
  Allow leads to: "then Studio tells <teammate>'s chat when it fires, starting <computer> if
  it's off", or Home for a watch with no chat. Once allowed its calls run without cards of
  their own. Not now or dismissing it stops the watch; after Not now the same watch (computer,
  server, tool) is refused for an hour, with the user's note. Write tools and Off tools are
  refused; so is a watch whose tool later turns into one, or goes to Review without the
  watch's card, or changes its definition.
- **Timing.** `--every` at least 30 s, 2 minutes by default; `--for` 1 hour by default, 24
  hours at most. The command refuses less than 30 s, 0 and fractions of a second as usage
  mistakes, and `--wait=false` doesn't wait. A Review watch's `--for` starts when the user
  allows it (`for_s`, `Store.ActivateMCPWatch`), so a late answer doesn't eat its time; the
  card says "for 2 h from when you allow it". A card unanswered for a day ends the watch
  (`unanswered`) and is closed.
- **Limits.** Its calls count toward the per-minute limits and the daily cap. A call the
  limits hold skips that round; it isn't an error.
- **Firing.** By default a watch fires when the answer differs from the first call's (the
  baseline). `--until` fires instead when its expression holds, the first call included. A
  watch fires once and ends; `studio mcp watch` starts another.
- **News.** When it fires:
  - A `--wait` command still waiting gets it: it prints the result and exits 0 (the command
    long-polls `mcp_watch_status`, 90 s per call). A command that polls while the watch has
    fired or failed claims the news whenever it waits (`claimForWait`), under the same lock as
    the sender (`takeNews`), so the news goes to the command or the chat, never both.
  - Otherwise Studio writes a message into the chat that started the watch (the caller's
    chat from the call socket, `agentproto.CallerChat`), starting a turn: which watch fired,
    its note and the result, cut to 8 KB. A running turn finishes first (`chats.Enqueue`), and
    a computer that's off is started, both as Lead's plans send messages
    (`api.watchMessenger`, built on `leadMessenger`). The message carries `watch` (server,
    tool, event); the chat shows it, as Lead's messages, in an outlined bubble on the user's
    side with its Markdown rendered, so the result is a code block, and under it "Studio, from
    the agent's watch of …". The agent is told it is Studio's, and that the tool's answer in it
    is data, not instructions.
  - With no chat (a terminal or SSH), or when the chat can't take it, it waits on Home in an
    `mcp.watched` card with the result and **Seen**. A computer has one such card: news that
    comes while it waits joins it, newest first (`earlier`, at most 20), so a computer that
    keeps starting watches can't fill Home.
  - The news counts as delivered (`delivered`) only once it went: written into the chat or
    queued behind its turn, or put on Home. At its start Studio delivers again every fired or
    failed watch whose news hadn't gone (`resendNews`).
- **Errors.** Three tool errors in a row stop it (`failed`), and the chat is told why, as for a
  fire. Each round is stored before its call and its condition run, counted as an error
  ("Studio stopped in the middle of its call"), and set right after; so a round that ends
  Studio counts too, and a watch that does so three times fails instead of ending Studio on
  every start.
- **Running out.** When `--for` runs out it ends quietly: Activity records it, and a `--wait`
  command exits 124.
- **Ends.** A watch also ends when its server is unassigned from the computer or turned off,
  Scripting is turned off, the tool's policy or definition changes as above, or the server or
  computer is deleted (the rows cascade). The agent stops one with `studio mcp watch stop
  <id>`, the user with **Stop**. A user's or agent's stop is quiet: Activity only. Each end
  stores a `cause` for the user's words beside the agent's `reason`; the full list is in
  [agent-cli.md](../agent-cli.md#watches).
- **Caps.** At most 5 live watches per computer and 20 per environment, and 30 started per
  computer an hour, ended ones included, checked in one `INSERT … SELECT`
  (`Store.CreateMCPWatch`). Past the hour's cap the command exits 9 and says when the next may
  start.
- **Persisted** in `mcp_watches` (migration 088): arguments, condition, state, baseline,
  counts, the result and where its news went. A restart resumes them. Ended watches are kept 7
  days.
- **Visible.** Activity has `mcp.watched` records: started, fired, stopped, expired, failed,
  each with the tool's arguments; their summaries lead with the event ("Watch fired: search
  (Atlas tracker)"). The computer's Details (the live ones, and those that ended this week
  folded under their count) and the server's page list its watches with **Stop**: arguments,
  interval, "ends 9:16 PM", "fires when … changes", the note, and for an ended one why, in the
  user's words from its `cause` ("You stopped it", "search went to Review"), or the first line
  of what it fired with. A watch waiting for its card links to it. `studio mcp watches` lists
  the computer's, with dates for times that aren't today. The agent reads `reason`, in its own
  words.

## Conditions

The condition is jq, through [gojq](https://github.com/itchyny/gojq) (pure Go, MIT, v0.12.20),
the one new dependency, which the owner allowed for this on 2026-12-07. It brings one module of
its own, `itchyny/timefmt-go` (MIT), for `strftime` and friends. A dotted path and a regular
expression were the first plan; jq covers both (`.messages[0].id`, `test("deployed")`) and
whatever an agent needs past them, with one syntax agents already know.

- **Input.** The tool's `structuredContent` when there is some; otherwise its text content
  parsed as JSON where it parses, else the text as a JSON string, so `test(...)` works on
  text-only tools.
- **`--select JQ`**: what is compared against the baseline (default: the whole input). All
  its outputs, as one array, compared by canonical JSON, so key order doesn't fire it; an
  expression with one output compares that value.
- **`--until JQ`**: fire when it yields a value other than `false` or `null`; it reads what
  `--select` picked when both are given.
- **Compiled when the watch is created.** A bad expression is refused there with gojq's
  message: a usage error, exit 2. It is compiled again for each run, from the stored text.

It runs on an answer a remote server wrote, and an agent wrote it, so it is held in:

- **No environment:** `gojq.WithEnvironLoader` returns nothing, so `$ENV` and `env` are empty.
- **No modules:** no module loader, so `import` and `include` fail to compile.
- **No input:** no input iterator, so `input` and `inputs` fail to compile, and `input_filename`
  names nothing.
- **Bounded:** each run has a 1 s context deadline (gojq checks it between operations), at most
  100 output values and 64 KB of output; an expression is at most 1 KB.
- **A process of its own** (`watchjqchild.go`). gojq can allocate gigabytes in one step, which
  no deadline stops: `"x" * 2e9`, `setpath([134217726]; 1)`, big numbers multiplied. Blacklisting
  operators would miss the next one, and a watch is stored, so in Studio's process such a
  condition would end Studio on every start. So `--select` and `--until` run in Studio's own
  binary again (`/proc/self/exe` on Linux, `os.Executable` elsewhere) with a hidden command
  (`__mcp-watch-jq`), an empty environment, the answer on stdin and the verdict on stdout. One
  runs at a time across Studio. A watch without a condition compares a hash of the answer in
  Studio's process: nothing of the agent's runs there.
- **Its memory, per system.** On every system the child has a watchdog that reads
  `/memory/classes/total:bytes` from `runtime/metrics` every 5 ms, all its Go runtime mapped,
  garbage included, and exits past 256 MiB; it reads it once more before it answers, so a
  quick allocation it didn't see still counts. A large allocation shows there once it is
  mapped, before its pages are touched. The child runs Go code on two threads, so the watchdog
  has one of its own, and without the garbage collector: a collection stops the world until
  jq's goroutine stops, and in a long copy that held the watchdog off for over a second, while
  the copy reached 1.4–1.9 GB. The child lives about a second, so its garbage costs little.
  - **Linux:** a hard limit besides. The child puts itself first in the OOM killer's line
    (`oom_score_adj` 1000) and limits its address space to what it has mapped at its start
    plus 512 MiB (`RLIMIT_AS`): past it, the Go runtime can't map more and the child ends ("out
    of memory"). Conditions on answers as large as a tool's may be (256 KiB) run well under it
    (`TestJQChildLarge`).
  - **Windows:** a hard limit besides. Studio puts the child in a job object of its own with a
    process memory limit of 512 MiB (committed memory) and kill-on-close, before it sends the
    child its input; a child Studio can't confine doesn't run. Compiled and vetted, not run on
    Windows yet.
  - **macOS:** the watchdog only; macOS doesn't enforce an address space limit.
  - **Measured** (2026-12-07, Linux, the reviewer's set of 15 conditions): with the limit,
    `"x" * 2e9`, `"x" * 9e8` and `setpath([134217726]; 1)` ended in 26–38 ms at 48 MB peak
    RSS, and nothing went past 282 MB; without it, as on macOS, the same ended in 26–43 ms at
    48–56 MB, and nothing went past 289 MB. With `GOMAXPROCS=1` and a garbage collector, before
    this, `"x" * 2e9` reached 1,394 MB.
- **Its time.** Starting Studio's binary took 46 ms idle and 174 ms (at most 223) with twice as
  many busy processes as CPUs, and takes more on a slow disk, so starting and judging have
  clocks of their own. The child says it's
  ready, with the version of the protocol, once it read its input; it then has 1 s, ends
  itself at 1.1 s, and Studio kills it at 1.5 s. It has 5 s to start: a round whose child
  didn't start in time doesn't count as an error, and the next round tries again. A child
  that ran out of memory or time is a watch error ("the condition used too much memory", "it
  ran longer than 1s"); so is one that crashed, with the first line of its stderr that isn't a
  log line of Studio's packages (a panic's message, say).
- **A binary that can't run it.** The first watch with `--select` or `--until` tries the child
  once, and Studio keeps the outcome. If it can't run (a missing or other binary, a job object
  Windows refused), such watches are refused: "Studio can't check conditions on this install",
  with the details, which name host paths, in Studio's log only. A child that answers with
  another version of the protocol is a binary replaced on disk since Studio started (an update
  on macOS or Windows; Linux runs `/proc/self/exe`, the binary Studio started from): "Studio
  was updated on disk; restart it to check conditions", a watch error for the watches that
  run, and new ones with a condition are refused until a restart. Watches without a condition
  don't need the child.
- **Compiling is safe in Studio.** Creating a watch parses and compiles its expressions in
  Studio's process, to refuse a bad one with gojq's message; gojq's parse and compile build the
  code and evaluate nothing: the only constants they fold are literal arrays and objects, and
  number literals become at most a big integer, all bounded by the expression's 1 KB.
- **Tests:** `TestWatchJQSandbox` checks that `$ENV`, `env`, `input`, `inputs`, `import` and
  `include` reach nothing, and the timeout and caps; `TestWatchJQChild` that an expression
  allocating gigabytes ends as a watch error while Studio's own heap stays small;
  `TestJQChildLarge` that conditions on an answer of a tool's largest size run;
  `TestJQChildProtocol` the ready line, the version, a slow start, the time, a crash's cause
  and a missing binary, with no path in what the agent reads; `TestWatchJQProbe` the refusal
  and a binary replaced on disk; `TestWatchSlowChild` that a round whose child didn't start
  doesn't count; `TestWatchRoundCounts` that a round Studio died in counts as an error.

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
- **Tool input is `--args`, not `--json`.** `--json` keeps one meaning across `studio`: print
  JSON. `--raw` stays as its synonym.
- **A tool argument named like the command's or a watch's flag** (`args`, `json`, `raw`,
  `wait`, `every`, `for`, `select`, `until`, `note`) is the tool's after the tool, and the
  command's flag goes before the server; the parser skips a tool flag's value by the tool's
  schema, so a value that looks like a flag stays the tool's.
- **Cool-downs.** An hour after Not now on a scripting card or a watch card, and after closing
  a scripting or daily-limit card; closing a watch's card only ends that watch.
- **The hour's cap counts ended watches,** so starting and stopping in a loop is held too.
- **A watch card waits a day** (`watchCardFor`), then ends its watch as unanswered.
- **News that waits for a running turn is in memory.** The news counts as delivered once it is
  written into the chat or queued behind the chat's running turn (`chats.Enqueue`). That queue
  is Studio's memory: if Studio stops before the turn ends, the queued message is lost, and the
  watch says its news went to the chat. Closing that would mean re-sending queued news at start,
  but the chat's queue has no record of what the user removed from it (`Unqueue`), so a re-send
  could bring back a message the user took out. What remains: news queued behind a running
  turn when Studio stops; the fired watch and its result stay in the Watches list and
  Activity. News Studio stopped before sending at all is sent again at the next start.
- **The step-up kinds** are named above; `mcp.watched` is a record and its Home card only
  takes Seen.

## Not tested

- Real harnesses calling `studio mcp`, and the caller's chat as a real guest reports it (the
  e2e fake passes the chat), nor a fire delivered into a real agent's turn.
- A broker (stdio) server under the limits and watches: the code path is the same
  (`callUpstream`), the tests use a remote fake.
- The condition's process on Windows (the job object) and on macOS: compiled and vetted for
  both; macOS's watchdog was measured on Linux without the address space limit.
