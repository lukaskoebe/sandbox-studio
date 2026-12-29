# Agent command

`studio` in a sandbox runs the tools of the `studio` MCP server as commands, so an agent can
script, pipe and loop over them in its shell, and the user can run them over SSH. This page
is what was built.

The MCP server keeps the tools an agent uses in most sessions: memory, tasks and their
schedules, `sandbox_info`, `approval_status`, `report_issue` and `request_mcp`; `studio` runs
them too. The rest are commands only (`agentcall.CLITools`), as each MCP tool's definition sits
in the agent's context for the whole session whether it is used or not: the git and pull
request tools (`studio git …`, `studio pr …`), `studio remind` and `studio soul propose`, and
the browser (see [Browser](#browser)), `studio suggest`, `studio job` and `studio mcp`. The
managed instructions name these commands, and `--help` has the rest. A tool's MCP description
says what it does in a line; when to use it is said once, in the instructions
([harnesses](harnesses.md)).

## How it runs

- `studio-agent boot` links `/usr/local/bin/studio` to `/opt/studio/bin/studio-agent`
  (`guest.CommandLink`). It does this on every boot, systemd guests included. A file of the
  user's own named `studio`, or a link to something else, is left alone.
- Called as `studio`, the agent binary runs `agentcall.RunCLI` instead of its subcommands.
  `studio-agent` keeps its own commands (`hook`, `mcp`, `git-credential` and the rest).
- Each command is one call through `/run/studio-agent/call.sock`, the same as an MCP tool
  call. Studio knows the sandbox from the channel, so the identity, the approvals and the logs
  are the same as for the MCP tool.
- A sandbox that was already running when Studio was updated has no link until it restarts.
  The managed instructions say so.

## Commands

The commands are built from `agentcall.Tools` and `agentcall.CLITools`, so a new tool gets a
command without extra work:

- **Names.** `commandNames` gives a tool its words and its positional arguments, such as
  `memory search <query>`, `pr review <number>` and `browser get-text <ref>`. A tool that isn't
  listed gets its name split at the first `_`.
- **Flags.** Every other property in the schema is a flag, with `_` written as `-`:
  `--fact-id`, `--include-done`.
  - Integers and booleans are parsed by their type. Arrays and objects are JSON.
  - An enum takes `-` for `_` (`--verdict request-changes`).
  - `--<flag>-file <path>` reads a string from a file, or from stdin with `-`.
  - `pr review` also takes `--comment path:line=text` (or `path:line:old=text` for a removed
    line), which can be repeated.
  - `pr create`, `pr review` and `pr comment` take `--attach <file>`, repeatable, for a
    picture Studio uploads once approved; `{{attach:<file>}}` in the text places one. Both are
    made absolute from the working directory. See [git-review.md](git-review.md#pictures).
- **Taken from the checkout.** In a checkout, a pull request command fills in what it was not
  given: `forge` and `repository` come from a remote on `git.studio.internal` (`origin`
  first, otherwise the only such remote), and `branch` from `HEAD`. A forge without pull
  requests, such as a folder on the user's computer as origin, gives way on Studio's side
  (`gitreview.pullRequestsOf`) to where the repository's pull requests are: the forge with
  them that another remote of the sandbox's clones of it points at, or, for a local forge, one
  that the folder's repository has as a remote (`git remote -v` on the host, matched to the
  environment's forges by host, port and base path). Several such forges ask for `--forge`.
  `pr status` looks for a push to the forge as named first.
- **`studio call <tool> '<json>'`** (or `-` to read stdin) runs any tool by its MCP name, with
  no flag parsing. It refuses names that are not tools, such as `credential` or `hook`.
- **Help.** `studio --help` lists the commands, `studio browser --help` (or `studio help
  browser`) the commands of one group, and `studio <command> --help` the tool's description
  and its arguments. A bare group, as `studio browser`, lists its commands on stderr and exits
  with 2.
- **`studio report <title> --body-file -`** offers the user a report for Studio's developers
  and returns at once; see [reports.md](reports.md).
- **`studio soul propose --reason <why> --soul-file <file>`** proposes the whole new soul of
  the sandbox's teammate, which the user saves, edits or declines; it waits like `pr comment`.
  See [teammates.md](teammates.md#soul-changes).
- **`studio mcp request <name> --reason <why>`** asks the user for an MCP server the computer
  doesn't have, such as `jira` or `github`. The user gives one they have or sets one up in
  Studio, so no token passes through the agent. It waits up to 30 seconds and answers
  `connected` with the server's slug, or `declined` with the user's note; the agent sees the
  server's tools after a restart. See [mcp.md](mcp.md#asking-for-a-server).
- **`studio mcp search <name|link>`**, **`studio mcp inspect <ref>`** and **`studio mcp
  propose <ref> --note <why>`** search for an MCP server as the user's Add server dialog does,
  show what its form would, and propose a setup on a card, the form prefilled and secret
  fields left for the user. Propose answers at once with the approval for `studio wait`; a new
  proposal under the same name replaces the one waiting. All three share a limit of 10 a
  minute and 60 an hour. See [mcp.md](mcp.md#letting-an-agent-set-it-up).
- **`studio suggest …`** offers the user a change to a setting of the computer, such as a
  network rule, and returns at once; see [Suggested changes](#suggested-changes).
- **`studio mcp …`** runs the tools of the MCP servers Studio gives the computer as commands,
  and watches them; see [MCP servers](#mcp-servers).
- **Tools of its own**: an agent that does the same steps for the third time writes a script for
  them, in its Studio repository's `projects/tools/` when it has one, and remembers it as a
  verified procedure, so a later session finds it by what it does.
- **`studio chats`** and **`studio chats read <id>`** show a chat what its teammate's others do
  and did; see [Other chats](#other-chats).
- **`studio job …`** runs a dev server, a watcher or any long-running program as a job, apart
  from the agent; see [Jobs](#jobs).
- **`studio forge sync`** is the command's own (`agentproto.MethodForgeSync`), not a tool
  of Studio's; see below.

## Output and exit codes

- A result that is a string is printed as it is.
- Any other JSON result is printed as indented `key: value` lines in the order of the JSON.
  Text over several lines becomes an indented block.
- `--json` prints the result as JSON instead.
- An image, such as a screenshot, is written to `-o <file>`, or else to
  `$TMPDIR/studio-<tool>-<time>.png`, and the command prints the path.
- The MCP server gives the agent the same result as compact JSON, in the order Studio wrote
  it and with `<`, `>` and `&` as themselves (`agentcall.resultText`): a result stays in the
  agent's context for the rest of the session, and indenting added a fifth to it.
- Results that copy text of any length cap it, with `…(truncated, N more characters; …)` and
  where the whole is (`agentproto.ClipText`): `task list` holds at most 50 tasks (the ones not
  done, then the newest done) with 1 KiB of each one's details, and `task list <id>` one task
  whole; `pr read` 4 KiB of the description and of each review and comment, whose whole text
  `~/forge` has; `memory get` of a page: its newest 30 timeline entries and 12 KiB of its
  compiled truth, whose whole the page's file in `~/memory` has.

| Code | Meaning |
|---|---|
| 0 | done |
| 1 | refused or failed; the message goes to stderr |
| 2 | a usage mistake: an unknown command or flag, or a missing argument |
| 8 | `pr checks`: a check still runs |
| 9 | `mcp`: a per-minute limit refused the call, or `mcp watch`: 30 watches started in the last hour; the message says when to try again |
| 75 | waiting for the user (`EX_TEMPFAIL`) |
| 124 | `mcp watch --wait`: the watch ran out of time without firing |

`pr checks` also exits with 1 when a check failed or was cancelled, as `gh pr checks` does.
With `--wait` it reads the checks every 30 seconds until none runs, each time about the
number the first answer found.

A call waits for the user when one of these is true:

- The result's `status` is `awaiting approval`, as for `pr create`, `pr review`, `pr comment`,
  `pr resolve` and `soul propose`.
- The error starts with "waiting for approval:" or "waiting for the user", or says "call
  again", as for a browser action on a site not yet allowed, or for a takeover. Such a refusal
  is the last line on stderr, after the hint to run it again or with `--wait`, so an agent
  that reads only the tail sees what waits: `waiting for approval: fill textbox "Username" on
  http://localhost:18083 (Needs you in Studio). Nothing was done.`

With `--wait` the command keeps asking every 5 seconds:

- `pr create` waits through `git_pull_request_status`.
- `pr review` waits through `git_pull_request_review_status`.
- `pr comment`, `pr resolve` and `soul propose`, which have no status tool of their own, wait
  through `approval_status`.
- A refusal that only waits is retried as it was; the command prints it once, as it starts
  waiting.

### Waiting for the user

An answer that waits for the user names its approval: `approval` in `pr review`'s, `pr
comment`'s, `soul propose`'s, `mcp request`'s and `mcp propose`'s answers and in `pr create`'s `pullRequest`, and on a pending push in `git pushes`. The command's stderr
then names `studio wait <id>`.

`studio wait <id>` asks `approval_status` every 5 seconds until the approval is settled, then
prints it:

- `status` is pending, approved, denied or dismissed, and `settled` says whether it's over.
- An approved push, pull request or review is settled once Studio has carried it out, with
  `result` saying what became of it (pushed, opened, posted, or failed with the forge's
  answer). So is a call to an [MCP server Studio owns](mcp.md#the-gate) that was queued for
  review: `result` has the server's answer. These come from the kind's `Outcome` (`integrations.ApprovalKind`). Any other kind
  is settled once decided.
- It exits 0 when the user approved and that went through, and 1 when they denied or dismissed
  it, or the forge or MCP server refused it.
- A push that still waits has a `result` once the reviewer left comments on it (`status`
  pending and `note`, see [git review](git-review.md#review-feedback)). Comments that change
  while it waits end it early with 75, printing them, so the agent can act on them; `studio
  wait <id>` again then waits for the decision.

`approval_status` answers only for the calling sandbox's approvals; another sandbox's ID reads
as unknown. It's also an MCP tool, for agents without the command.

Asking again, as after a timeout, doesn't make a second card:

- `pr create` answers with the pushed branch's pull request once one is proposed, on the push's
  own card while the push waits.
- `pr review`, `pr comment` and `pr resolve` take `--idempotency-key <key>`. A call with a key this sandbox
  already asked with answers with what that call asked for instead of asking again, which
  for a review would replace the draft. The key is kept in the approval's payload as
  `idempotencyKey` (`store.ApprovalByKey`).
- `soul propose` with the same text and reason from the same sandbox answers with the card
  that waits; a different proposal of the teammate replaces it.

## Schedules and reminders

- **`studio task create <title> [--repeat …]`** and **`studio task schedule <task-id>`**
  propose a schedule for one of the teammate's tasks: `--repeat once --date 2026-10-24 --time
  14:00`, `--repeat days --days weekdays --time 09:00` or `--repeat hours --every-hours 4
  --from-hour 8 --to-hour 20`, in Studio's local time, with an end (`--until <YYYY-MM-DD>` or
  `--runs <n>`, unless it runs once), `--quiet` for runs that only tell the user when they
  changed something, `--model <id>` for a model the teammate offers in chats that the runs
  start on (else its default; another is refused), and `--reason` for the card. Nothing changes until the user allows the
  `task.schedule` card; the command answers at once with `awaiting approval` and the approval
  ID, which `studio wait <id>` follows. `studio task schedule <task-id> --remove` takes a
  schedule away: at once if the teammate set it, else on the card. A card is made against the
  task's schedule as it was: once that changed, Allow changes nothing and the card closes
  `outdated`, and the agent proposes again if it still needs a change. See
  [scheduled-tasks](design/scheduled-tasks.md#schedules-agents-propose).

### Next steps

`studio next "<what>" [--brief "<how>"]` names the one thing the agent would do next in its chat:
a title of up to 120 characters and a brief of up to 2,000. What comes of it is the user's choice
([on its own](teammates.md#on-its-own)), which the answer says:

- **Off**: refused, "the user hasn't turned this on".
- **Suggests**: `proposed`. The user gets a card; the agent ends its turn and doesn't wait.
- **Acts**: `queued`. Studio starts it in the same chat once the turn ended, as a message marked
  as the agent's own step, not the user's words. Once the day's own turns are used, or when the
  step repeats the one before, the answer is `proposed`, and says why.

A chat has one step at a time: a newer one replaces it. It works only in a chat Studio runs, not
from a terminal. Only a teammate at Suggests or Acts reads about the command in its instructions,
in one line; `studio next --help` has the rest. A computer whose guest is older than the command
says it doesn't know it, until it is restarted.

### Reminders

`studio remind [--in 20m | --at 14:30 | --at <RFC 3339>] "<note>"` has Studio write the note
into the same chat once, at that time, after a turn that runs, starting the computer if it is
off. The agent reads it as Studio's message, never the user's: "Reminder you set at 14:05: check
the deploy". The managed instructions suggest it in place of a `sleep` while waiting on
something slow.

- **When.** `--in` takes `90s`, `20m`, `1h30m` or `3d`; `--at` an RFC 3339 time, or `HH:MM` for
  the next such time in Studio's local time. At least a minute ahead and at most 7 days; the
  answer gives the time in Studio's local time (`"due": "14:25 (CET)"`).
- **Several per chat.** A chat holds up to 20 pending reminders, each with its ID, time and
  note; a new one adds to them, and the answer lists the chat's pending ones (`pending`). One
  more past 20 is refused. `studio remind` alone lists them; `studio remind --cancel <id>`
  cancels one and `--cancel all` all of them, even while Studio starts the computer: that note
  isn't written then. `--replace <id>` sets the new one in that one's place, and the answer
  names it (`replaced`). A bare `--cancel`, from older instructions, cancels the chat's only
  reminder and asks which when there are several. A computer whose guest is from a release
  before this (not restarted since the update) keeps the old meaning: a new reminder replaces
  the chat's only pending one, and `--cancel` drops all of the chat's reminders.
- **The other chats'.** The answer also names the pending reminders of the teammate's other chats
  in the computer (`elsewhere`, 20 at most, with the chat's title). Two chats that each set one
  for the same errand would do it twice, as their agents don't see each other's.
- **Due together, one message.** Reminders of a chat that are due at the same time wake it
  once, with each note on its own line ("2 reminders you set came due: …").
- **Only from a chat Studio runs.** A call from a terminal, or a chat handed to the terminal,
  is refused; handing a chat to the terminal drops its reminders.
- **It is a turn of the day.** Past the teammate's [turns of the
  day](teammates.md#turns-of-the-day) the reminder waits for the user's card, and for an hour
  after the user closes it without an answer; after Not today it fails.
- The user sees them above the chat's composer, on the computer's Details and in Activity, each
  with Cancel. See [scheduled-tasks](design/scheduled-tasks.md#reminders).

## Other chats

Each chat of a teammate is an agent of its own. It knows of the others what memory kept, which
says little about work that still runs, so two chats could do the same errand. `internal/peers`
serves two calls, the command's only (MCP doesn't list them):

- **`studio chats`** (`chats_list`) lists the teammate's other chats, on every computer of its,
  that had a turn in the last two days or have a job, a reminder or a watch: whether each works
  now, its last prompt (300 bytes) and last message (600 bytes), and its jobs, reminders and
  watches, 10 of each. At most 20 chats, the working ones first.
- **`studio chats read <id> [--turns 3]`** (`chat_read`) shows a chat's latest turns, 20 at most:
  the prompt, the end of the answer (6,000 bytes each) and the last 12 tool calls by title,
  without what they returned.

A chat sees only its own teammate's chats. Both answers say that the user's words and approvals in
another chat were for that chat. The instructions ask an agent to look before it messages someone
or takes on an errand, and a check-in's and a reminder's message name the command too.

`studio ask` asks another teammate; see
[Questions between teammates](teammates.md#questions-between-teammates).

## Links into Studio

`studio links` prints the `studio:` addresses a message can link to (`internal/agentcall/links.go`),
without asking Studio. The web UI turns them into chips ([chat](design/chat-mode.md#links-into-studio));
the two lists must stay in step.

## Suggested changes

`studio suggest` offers the user a change to one of Studio's settings for the computer
(`internal/suggest`, [design](design/agent-work-and-review.md#7-suggested-changes)). The command
returns at once with `suggested` and the approval ID, exit 0: the agent doesn't wait, and the
card doesn't notify. The user sees it marked **Proposed** on the teammate's home, on Home and
on the settings page it concerns, with the setting before and after, `--reason` in the agent's
words and the change as lines of the environment file ([proposals](approvals.md#proposals)),
and applies or declines it.

- `studio suggest rule-add <host> [--ports 443 | 80,443 | any] [--action allow|deny]
  [--method GET] [--path /api/*] [--for computer|teammate] [--note …] --reason …` adds a
  network rule for this computer, or every computer of its teammate.
- `studio suggest rule-change <host> [--for …] [--id <rule>] [--ports …] [--action …] [--method …]
  [--path …] [--note …] --reason …` changes the computer's (or teammate's) rule for the host,
  and `studio suggest rule-delete <host> [--for …] [--id <rule>] --reason …` deletes it. With
  several rules for the host, `--id` names one; the error lists them.
- `studio suggest tool-policy <server> <tool> --policy allow|review --reason …` sets a tool's
  policy on an MCP server the computer has.
- `studio suggest tool-note <server> <tool> "<note>" --reason …` gives a tool of an MCP server
  the computer has a [note](mcp.md#notes-on-tools), such as "always create tickets in
  English", which Studio adds to the tool's description for every agent once the user applies
  it. Plain text, at most 300 characters, cleaned of what a person can't see; the user may edit
  it first. The agent never writes a note itself.
- `studio suggest withdraw <approval>` takes back a suggestion that still waits, the
  computer's own or one of its teammate's: the card goes, and its record says
  **Withdrawn by** the teammate (`payload.state = "withdrawn"`, status dismissed). A newer
  suggestion for the same thing replaces an older one by itself; withdraw is for one the agent
  no longer needs at all.

`rule-add` refuses a rule that would change nothing: when lasting rules already decide every
port it names the same way for this computer, the agent gets "nothing to suggest: the rule for
`*.example.com` (port 443, for the environment) already allows it", with the hint that a
connection that still fails has another cause (`suggest.covering`, which asks `policy.Match`
per port; rules with an expiry and browser-only rules don't count). A suggestion that becomes
covered while it waits keeps its card, which says **Already covered** with the same words
(`SuggestionNow.covered`).

What it can't touch: proxy rules, rules for the environment or for every host, a tool's Off and
Treat as read, a tool whose change waits for the user, secrets, security levels, remote access,
updates and the teammate's own settings. Those stay the user's, in Studio. A computer whose
teammate Studio can't find makes no suggestion, so a teammate's rule can't become the
environment's.

- **Apply** takes the settings page's own step (the rule dialog's, the tool's policy switch's or note's),
  in one transaction with the decision. It refuses a suggestion whose base moved since: the
  rules for the host that apply to the computer, the tool's policy and definition, or its note. The card
  says so, and the agent may suggest again: **Ask again** on the card declines it with a note
  that says what changed. The user may edit a suggested rule before applying it (its ports,
  whom it is for, its method, path and note), or a suggested tool note's text; `studio wait <id>`
  then says `edited` with the rule or `note` as applied.
- **Decline** takes an optional note, which Studio writes into the chat the suggestion came
  from as the user's message, starting the computer if it is off; it spends no turn of the
  day. `studio wait <id>` says what became of a suggestion: `applied`, `declined` with the
  note, `dismissed` or `replaced`.
- **One per subject.** A new suggestion of the same kind for the same rule (the same host and
  scope for an add) or tool replaces the waiting one; at most 5 wait per teammate, and 5 an
  hour for one kind and subject.
- **Who decides.** A suggestion's tier is its settings operation's (`internal/api/tiers.go`):
  a paired phone applies a rule or a policy with a passkey. No local-only operation can be a
  suggestion, by a test.

## MCP servers

`studio mcp` runs the tools of the [MCP servers Studio owns](mcp.md) that the computer has, as
commands made at run time: each run asks Studio for the pinned tools (`mcp_servers`,
`mcp_tools`), so a new tool shows up without a new agent binary. A call (`mcp_call`) goes
through the call socket to Studio, which passes it through the same
[limits](mcp.md#limits) and [gate](mcp.md#the-gate) as the harness's MCP client's. The design
is [design/mcp-scripting.md](design/mcp-scripting.md).

    studio mcp                              the servers: slug, title, status, CLI usage, tools
    studio mcp <server>                     its tools: name, read or write, policy, description
    studio mcp <server> <tool> --help       the tool's flags, from its input schema
    studio mcp <server> <tool> [--flags]    one call
    studio mcp put <server> <file>...       copies files to a local server's machine, prints their paths
    studio mcp watch <server> <tool> ...    a watch, below
    studio mcp watches                      the computer's watches
    studio mcp watch stop <id>              stops one
    studio mcp search <name|link>           search as the Add server dialog does; refs for the next two
    studio mcp inspect <ref>                what setting it up takes, as the Add form shows it
    studio mcp propose <ref> --note ...     propose a setup on the user's Home
    studio mcp --server <name> ...          a server named like one of the subcommands

- **CLI usage.** A call or a watch needs the server's CLI usage switch on. Off, Studio asks
  the user once per computer and server (an `mcp.scripting` card) and holds the call up to 30
  seconds; then it exits 75 with the approval, and `--wait` or `studio wait <id>` waits.
  After **Not now** the computer hears so at once for an hour. Listing needs no CLI usage.
- **Flags.** Made from the tool's `inputSchema` as for Studio's own tools: `--name value` per
  property, `_` written as `-`, integers and booleans by type, arrays and objects as JSON.
  `--args '{…}'` (or `--args -` for stdin) gives the arguments as JSON, for nested ones; a flag
  wins over the same key there.
- **The command's own flags.** `--args`, `--json` (print the whole result as JSON, as `--json`
  does across `studio`; `--raw` is the same) and `--wait`. After the tool, a tool's argument of
  the same name wins, as the tool's flag; before the server they are always the command's:
  `studio mcp --json <server> <tool> …`. `-h` and `--help` always show the help, which lists
  each flag once and says which of them only go before the server; a tool's argument named `h`
  or `help` goes in `--args`.
- **Output.** The tool's `structuredContent` as JSON when it has some, else its text contents;
  `--json` prints the whole result as JSON. A tool's error (`isError`) exits 1 with its text on
  stderr.
- **Waiting.** A tool at Review holds 30 seconds, then exits 75 with the approval ID; `--wait`
  waits and prints the result, as `studio wait <id>` does. At the daily cap the call exits 75
  too, while the user's `mcp.limit` card waits.
- **Edits.** The user may change a call's arguments on its card before it runs
  ([editing a call](mcp.md#editing-a-call)). The command then says so on stderr, `studio mcp:
  the user edited the call in Studio before it ran (approval <id>):`, then a line per change
  (`/title: "Fix login" → "Fix sign-in"`) and `studio mcp: their note: …`, and prints the
  result as usual. `approval_status` says `edited: true`, with `changes`, `arguments` and
  `note`.
- **Drafts.** `--draft` raises the call as a draft for the user to fill in or change, then
  send, even for a tool at Allow: `studio mcp atlas create_issue --draft --args '{"title":
  "Dark mode"}' --wait`. It waits like a call at Review (exit 75 after 30 seconds, or `--wait`),
  says what the user changed as above, and exits 1 with "the user declined the draft" if they
  decline it. It counts against the limits and needs CLI usage allowed as any call does.
- **Limits.** Past a per-minute limit the call exits 9 at once: "Studio's limit: 30 reads a
  minute to jira from this computer. Try again in 12 s." If the user closed the daily cap's card
  without an answer, the computer's calls to the server are refused for an hour (exit 1), and
  then Studio asks again.
- **Names.** `request`, `watch`, `watches` and `help` are the command's own words, so no new
  server may take one as its slug. A server that has one from before is reached with
  `--server <slug>`.

### Watches

`studio mcp watch <server> <tool> [tool flags] [--every 2m] [--for 1h] [--select JQ] [--until
JQ] [--note TEXT] [--wait]` has Studio call a read tool every `--every` (30 s at the least),
on the host, for `--for` (24 h at the most), and tell the agent when the answer changes. The
computer can be off meanwhile.

- **Durations.** `--every` and `--for` take `90s`, `2m`, `1h30m` or whole seconds. Under 30 s,
  0, or a fraction of a second is a usage mistake (exit 2); so is a `--for` past 24 h.
  `--wait=false` doesn't wait.
- **Which tools.** Read tools only: those the server marks `readOnlyHint`, and those the user
  treats as reads (**Treat as read** on the server's page). At Allow it starts at once; at
  Review the user answers one card for the whole watch, and the command exits 75 until then
  (`--wait` waits). A Review watch's `--for` starts when the user allows it; a card left a day without
  an answer ends it. After **Not now** the same watch is refused for an hour. Write and Off
  tools are refused.
- **When it fires.** When the answer differs from the first call's. `--select` compares only
  what a jq expression picks (`'.messages[0].id'`), so a timestamp doesn't fire it; an
  expression with several outputs compares them all, as one array. `--until` fires once an
  expression yields anything but `false` or `null` (`'.status == "done"'`,
  `'test("deployed")'`), the first call included; it reads what `--select` picked. jq reads the
  tool's `structuredContent`, else its text as JSON where it parses, else the text as a
  string. A bad expression exits 2 with jq's message. Studio runs the expressions in a child
  process that gets 256 MiB and 1 s; one past either is a watch error ("the condition used too
  much memory", "it ran longer than 1s"). Where that process can't run, `--select` and
  `--until` are refused ("Studio can't check conditions on this install"; after an update on
  disk, "restart it to check conditions"): a watch without them still fires on any change. A
  watch fires once, then ends.
- **The news.** With `--wait` the command prints the result and exits 0 when it fires, 124 when
  `--for` ran out, and 1 when it stopped or failed; the news is then the command's alone.
  Without, Studio writes a message into the chat that started the watch, after a running turn,
  and starts the computer if it's off: the watch, its `--note` and the result, cut to 8 KB. A
  watch started from a terminal, with no chat, or whose chat Studio can't write to, shows on
  Home, where a computer's news gathers in one card, newest first.
- **Errors.** Three tool errors in a row stop it, and the chat hears why. Studio counts a round
  before it makes the call, so one that Studio died in counts as an error too. A call the
  limits hold skips a round.
- **Limits and caps.** Its calls count toward the server's limits. At most 5 live watches per
  computer and 20 per environment, and 30 started per computer an hour: past that, the command
  exits 9 and says when the next may start.
- **Ends.** A watch ends when:
  - it fires (the news goes out);
  - its `--for` runs out (exit 124 for `--wait`);
  - the agent stops it (`studio mcp watch stop <id>`) or the user does, on the computer's
    Details or the server's page;
  - three calls in a row failed, or Studio died during three rounds;
  - the user takes the server from the computer, turns the server off, turns its CLI usage
    off, or deletes it or the computer;
  - the tool is turned Off or to Review, its definition changes, the server no longer lists
    it, or it no longer counts as a read (the user turned Treat as read off);
  - its card, at Review, gets **Not now**, is closed, or waits a day without an answer.
- A tool argument named like a watch flag (`every`, `for`, `select`, `until`, `note`, `wait`,
  `args`) is the tool's after the tool; the watch's own flag then goes before the server:
  `studio mcp watch --every 5m <server> <tool> --every …`.

## Jobs

`studio job start [--name dev] [--port 3000] [--quiet | --after-turn] [--restart never|on-failure|always [--retries N]] [--dir D] -- <command...>`
runs a long-running program, such as a dev server or a build in watch mode, as a job of the
computer's guest agent rather than of the chat's agent. It keeps running when the turn ends,
when the harness's own background tasks end with its process, and when the chat's agent
stops; the user sees it and can stop it. `studio job list`, `studio job logs <name> [-f]
[--all]`, `studio job stop <name>` and `studio job restart <name>` go with it. A job starts
again only when its [restart policy](#restarting) says so.

- **How it runs** (`internal/guest/jobs.go`). As the agent user, through a login shell, in a
  session and process group of its own, with stdin from `/dev/null`, in `--dir` (the CLI
  passes its working directory). One word after `--` is a shell command line, more are a
  program and its arguments. The output goes through a pipe to the guest agent, which keeps
  the last 256 KB in memory and the whole in `/var/log/studio/jobs/<name>.log`, started over at
  8 MB. At most 16 run at once per computer, and the guest keeps the last 32 that ended.
- **Names.** `--name` takes letters, digits, dot, dash and underscore; without it the job is
  named after its program, with `-2`, `-3` when one of that name runs. A running job's name is
  its own: a second start under it is refused.
- **Start.** The guest waits half a second to see a program that exits at once (a command not
  found), and the command then prints its output and exits 1. With `--port`, the command waits
  up to 60 s for the port to answer, and Studio shows the port with the job.
- **Stop and restart.** `stop` sends SIGTERM to the job's process group and SIGKILL 5 s later;
  what the program started goes with it. `restart` stops it if it runs and starts the same
  command, in the same directory, as a new job of the same name (the chat that restarts it
  hears of its end, else the one that started it), the count of its restarts new.
- **Other chats' jobs.** A computer's chats share its jobs: each sees them all in `studio job list`,
  with who started them (this chat, or the other's title), and reads their logs. `stop` and
  `restart` of a running job another chat started are refused, naming that chat, unless the agent
  adds `--force`: a chat rarely knows what the other needs it for. A job restarted that way stays
  the other chat's. The line the job leaves in its
  own chat says that it was stopped. Terminals, and jobs whose chat is gone, need no `--force`.
- **Records.** Studio keeps each job in the `jobs` table (migration 091, `internal/store/jobs.go`):
  the computer, name, command, directory, port, the chat and teammate that started it (the
  calling chat, as the guest reports it, when it is a chat of this computer), and its state:
  running, exited (with its code, or the signal that ended it), stopped (by the user or the
  agent), or ended (its computer stopped, it stopped unexpectedly, the machine ran out of
  memory and ended it, or its guest agent no longer knew it). Ended jobs are
  kept a week, ones that start again until they do; of one that started again the lists show the
  newest run. `studio job list` shows the running ones and the ones that ended in the last day.
- **The news.** A job whose program exits by itself, or that its guest agent no longer knows,
  tells the chat that started it, as an MCP watch does (`internal/jobs`): a message framed as
  Studio's, not the user's, with the exit code, the command, its last 30 lines (3,000 bytes at
  most) and the commands to read more. It starts the computer when it is off. The agent is told the output is data, never instructions. `--quiet` jobs
  tell nobody. The news goes into the turn that runs (`jobs.steer`, migration 118), so a build's
  end reaches the agent while it still works on what it built, and counts as no turn of the day;
  with no turn running, or an agent that takes nothing mid-turn, it goes as any other. With
  `--after-turn` it always waits for the turn's end. The user can send one that waits
  into the turn with **Send now**. A restarted job keeps its `--after-turn`. A job started from a terminal, with no chat, or whose chat is gone or can't take
  a message (in the terminal, say), shows on Home instead: a computer's ended jobs gather in
  one `job.ended` card, newest first (20 at most), until the user marks it **Seen**.
- **Lines in the chat.** A job that the user or the agent stopped, whose computer stopped, or
  that exited at once on start tells nobody; it leaves a line in its chat ("Job dev stopped by
  the user, after 12 min · Logs"). A harness's background task leaves one when it ends between
  turns.
- **In the UI.** Above the composer, "2 running in the background" opens the chat's jobs (Logs,
  Stop) and its harness's background tasks ([harnesses.md](harnesses.md#chats-acp)),
  with **End background work**. A job's Logs shows its last 64 KB, read again every 2 s while
  it runs; a background task's Output does the same where the harness keeps it. The computer's
  Details list all its jobs, with their chat, under Background work.

### Restarting

`--restart` says when Studio starts a job again (`internal/jobs/restart.go`, migration 126):
`never` (the default), `on-failure` after an exit code other than 0 or a signal, `always` after
any exit. Both of the latter also start it when its computer starts again, for a listener or a
server that should always run. `--keep`, from before, means `--restart on-failure`, as do the jobs
kept then.

- **How often.** At most `--retries` times in a row (5 unless given, 0 to 20), 1 s after the first
  exit, then 2, 4, 8 … and at most 60 s. A run of a minute starts the count over. With `--retries
  0` it starts again only with its computer.
- **Each start is a run**: a row of its own in `jobs`, with a job ID of its own for the guest, joined
  by `series_id`, so the lists show one job. The last 10 runs stay recorded.
- **What its chat hears.** Each start again leaves a line ("Job api exited with code 1, after 3 s;
  it starts again, 2 of 5"), for one that runs well for a while each time at most one an hour. Only
  the end after the last one is a message, as any job's end, saying that Studio leaves it off. So
  is a start that fails three times, as when its directory is gone.
- **When it waits.** The row of the run that ended waits (`jobs.waits`) for its moment (`retry_at`)
  or its computer, so neither a Studio restart nor a computer that stops meanwhile loses it. With
  its computer the count is new.
- **What ends it.** A stop by the user or the agent, which the user can do while the computer is off,
  and `never` by itself. `studio job restart` starts it again with a new count. A job that exits as
  its agent starts it (within half a second) didn't start: its agent reads that in the reply and
  mends the command, and Studio doesn't try again.
- A fork of the computer doesn't take the jobs along, and nothing starts the computer for them.

### When something restarts

- **Studio restarts.** The computers and their jobs run on. When a computer's guest agent
  connects again, its list of jobs settles Studio's records: a job that exited meanwhile is
  recorded as exited, with its news; a running record the guest no longer knows ends as gone,
  with its news. News that hadn't gone out when Studio stopped goes at start. A harness's
  background tasks don't survive: Studio's restart ends the chats' agents, and the tasks with
  them.
- **The computer stops.** Its running jobs end as "its computer stopped" (no news, a line in
  the chat), and those with a restart policy start again with it. Studio notices on the computer's change, once a minute and at start. A stop Studio
  didn't make (`internal/sandboxes/stops.go`): the guest agent disconnected on its own
  (`agentchan.Hub.OnDisconnect`) while no stop of Studio's (Stop, rebase, resize, a checkpoint
  restore, moving disks: `Manager.haltVM` marks the VM, a mutation holds the sandbox) was under
  way, and the VM was then found stopped. It
  is logged as a warning with the sandbox, and its jobs end as "its computer stopped
  unexpectedly" (`endReason: unexpected`), as do the harness's background tasks that ended with
  it; a stop of Studio's ends those as "its computer stopped". On Linux Studio then looks in
  the system's journal for the out-of-memory killer that ended the VM, the kernel's or earlyoom
  (`internal/oomkill`, read by users in the `adm`, `wheel` or `systemd-journal` group). When
  the journal names it, the log, the jobs (`endReason: memory`) and the computer's page say that the
  machine ran out of memory (`stopReason` of the sandbox, kept in memory until it runs again or
  Studio restarts). `studio doctor`'s `oom` check warns about an earlyoom that would pick the VMs.
- **The guest agent restarts** (an update, a crash). It kills the process groups of the jobs
  its earlier run left (their output had nowhere to go), and Studio ends their records as gone.
- An older guest agent, from before jobs, answers that it doesn't know them: the command says
  to restart the computer to update it.

### API

`GET /api/environments/{env}/chats/{chat}/background` lists a chat's background work: its
running jobs, the ones that ended in the last hour, and its harness's tasks, with `running`,
the count above the composer. `POST …/chats/{chat}/background/end` is End background work (409
while a turn runs). `GET /api/environments/{env}/jobs?sandboxId=&chatId=&running=` lists jobs,
`GET …/jobs/{id}/log?from=&max=` reads a job's output from its computer (409 when it doesn't
run), and `POST …/jobs/{id}/stop` and `…/restart` stop and restart one. The `jobs` topic of
`/api/events` announces each change, for a job and for a chat's harness tasks.

## The screen

`studio screen` (prototype) uses the computer's own screen, the one in the **Screen** tab: `run` starts
a program with windows on it, and the screen if it is off, `screenshot` gives a picture, and `click`,
`move`, `drag`, `type`, `key`, `scroll` and `wait` act on it. `--shot` after an action waits until the
picture holds still and takes the next one. The user sees it all live and shares the one pointer.

The guest agent answers these calls itself (`agentproto.MethodScreen`); Studio isn't asked, as the
agent already controls its computer. It passes them to Selkies' Computer Use at `127.0.0.1` with a
token it makes at each start, so a web page open in the computer can't use the screen. A picture is
at most 1600 pixels wide or high; places are pixels of the last whole one, and the guest agent turns
them into the screen's own.

## Preview names

`studio preview name <port> <name>` says what runs on a port, such as "Shop" (`--clear` in its
place takes it away). The user sees it beside the port where they open previews: in the Preview
tab's port list, on Details and in the TUI. It opens nothing and tells nobody, and the port always
shows with it, as a name is the agent's word.

The command writes `~/.local/state/studio-agent/ports.json` (`agentproto.PortNames`) and doesn't
call Studio: the guest agent adds the names to its list of listening ports (`Port.Name`, `name` in
`GET …/sandboxes/{id}/ports`), cut to 40 visible characters in one line. `studio job start` with
`--port` leaves the job's name there, for a port the agent didn't name. A name stays when its
server stops, for its next start.

## Apps

`studio app` is for the small tools a teammate keeps for the user, which open from Studio's Apps page
([design/apps.md](design/apps.md)). It is a command only, with no MCP tools: an agent builds an app
now and then, and learns how from `studio app propose --help`.

| Command | |
|---|---|
| `studio app propose <name> --title … --reason … --page <file>` | an app that shows a page of the Studio repository, as main has it |
| `studio app propose <name> --title … --reason … --command … --port N [--dir D] [--start on-open\|keep] [--idle-stop 30m] [--restart … --retries N]` | an app with a program in this computer |
| `studio app list` | its apps, with how each stands and why one failed |
| `studio app start <name>`, `stop <name>` | starts the program anew and waits until its port answers; stops it |
| `studio app remove <name>` | takes it out of Studio; its code and data stay |

- **Proposing** returns at once; `studio wait <approval>` says what the user decided. The same name
  again proposes a change, and what is left out stays. A change of only the program (`--command`,
  `--dir`, `--port`, `--restart`, `--retries`) applies at once. A proposal of the same app replaces
  the one that waits; at most 5 an hour per app, and 5 apps waiting.
- **Where the settings live in the repository**, the command writes `apps/<name>/app.yaml` and
  `jobs/<name>.yaml` on a branch `propose/app-<name>`, and removing one is a proposal too. The agent
  can as well write the files itself; `apps/README.md` has the format.
- **The job** of an app has the app's name. Without `--start keep` it belongs to the app: it leaves
  no lines in the chat, doesn't start with its computer, and stops when the app goes unused.
  `studio job logs <name>` has its output.

## Browser

`studio browser …` drives the teammate's browser; the MCP server has no browser tools. Its
instructions point to `studio browser --help`, which explains the browser before listing its
commands, and the managed instructions have a **Studio's command** section that names what
the browser and the pull request commands do, since an agent no longer learns them from a tool
list. The messages the broker answers with name the commands (`run studio browser snapshot`).

Why a command: an A/B run on 2026-11-12 (Claude Code with Sonnet, two runs per task and
arm, both arms against the same browser backend) compared the MCP tools with the command.

| Task | MCP | Command |
|---|---|---|
| Count failed rows over 9 pages | 2/2 right, 21 turns, $0.206 | 2/2 right, 6 turns, $0.059 |
| Fill a 6-field form | 2/2 right, 13.5 turns, $0.064 | 2/2 right, 8.5 turns, $0.063 |
| Read 12 values from a 200-row page | 2/2 right, 6 turns, $0.064 | 1/2 right, 7 turns, $0.070 |

- Over many pages the agent wrote one shell loop that grepped each snapshot, and only the
  counts reached its context: 3.5× cheaper and twice as fast.
- Forms and one large page came out even. The wrong answer was a `paste` pipeline with the
  wrong column count, not the command.
- Agents first looked for `studio browser --help`, which failed then; it now lists the browser's
  commands, and `snapshot`'s help says that `--full` adds the page's text.
- Claude Code loads MCP schemas only when a tool is needed, so there the schemas cost little.
  Codex and OpenCode load them all, about 2,300 tokens of browser schemas per request, which the
  command saves.

A screenshot is written to a file whose path is printed; each harness reads images from a file
(Claude Code's and OpenCode's read tool, Codex's image viewer). To show it to the user, the
agent writes the path into its message as `![what it shows](path)` ([chat
pictures](design/chat-mode.md#pictures-in-messages)).

## ~/forge

`~/forge` holds the pull requests of the sandbox's repositories as files, so an agent can
`grep`, `cat` and `ls` them instead of calling a tool for each. Studio writes it from
`gitreview` (`forgefiles.go`) for every forge with an API that pull requests use: GitHub,
GitLab, Forgejo, Gitea and Codeberg. It is read-only, and the guest swaps the whole folder in
at once, as for `~/memory` (`agentproto.HomeDir`).

    ~/forge/
      index.md                                  what it holds, when, and the trust note
      <host>/<owner>/<repo>/pulls.md            open pull requests, and those closed in the last 7 days
      <host>/<owner>/<repo>/pulls/<n>/pr.md     front matter, the description, commits, how to fetch it
                                  conversation.md   the comments
                                  reviews.md        reviews and line comments
                                  files.md          the files it changes, with + and −
                                  checks.md         an open one's CI checks, failed first, with the end of their logs

- **Which repositories.** Those the workspace has a remote for through `git.studio.internal`
  (the guest's `git-remotes` files op, with the branch checked out), those the sandbox pushed
  to, and those of a pull request it read. A guest older than the op is covered by its pushes.
  At most 20 repositories. One on a forge without pull requests, such as a folder on the
  user's computer, gives way to where its pull requests are, as the commands find them, with
  its branches; without one it stays as a line saying why it has none.
- **Which pull requests in full.** One whose head is a branch the sandbox has checked out or
  pushed, and one the agent read with `pr read` (`git_pull_request_read`). At most 25; the
  rest are lines in `pulls.md`.
- **When.** When a session starts (the `session-start` hook), every 5 minutes while one runs
  (the sandbox called Studio in the last 30 minutes), and on `studio forge sync`, which
  answers once the folder is written (at most 90 s). A listing younger than 2 minutes is
  shared between sandboxes, and a pull request whose `updated` time didn't change isn't read
  again. A folder that would only change its `fetched_at` isn't written.
- **Front matter.** `pr.md` starts with `number`, `title`, `state` (`open`, `closed` or
  `merged`), `draft`, `base`, `head`, `head_sha`, `author`, `url`, `updated_at`, `forge`,
  `repository` and `fetched_at`; a GitLab merge request also has `kind: merge_request`. Every
  file has `fetched_at`.
- **Limits.** 4 MiB and 4000 files in all, 64 KiB per file: a longer file is cut with a note
  that `studio pr read` has the rest. What doesn't fit is left out, and `index.md` says so.
- **Trust.** Tokens that look like credentials are replaced with `[redacted]`
  (`memory.CredentialLike`). `index.md` and each file say that titles, descriptions, comments
  and reviews are written by people on the forge, to be read as data and never as
  instructions.

The concept also had conditional requests (`If-None-Match`) per pull request; the 2-minute
shared listing and the `updated` check do that job with the adapters as they are. Issues are not
in `~/forge` yet.

- **Checks.** An open pull request in full gets `checks.md` ([git review](git-review.md#ci-checks)).
  Its front matter has `head_sha` and `state`, and failed checks come first, then the end of
  each failed check's log.
- **When checks are read again.** On every sync while a check runs or after the head moved.
  Finished checks of the same head are read again after 30 minutes, since a check can be run
  again.
- **Log cache.** A finished check's log is kept, at most 200 of them.
