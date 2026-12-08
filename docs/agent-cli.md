# Agent command

`studio` in a sandbox runs the tools of the `studio` MCP server as commands, so an agent can
script, pipe and loop over them in its shell, and the user can run them over SSH. The concept
is in the [data as files artifact](https://claude.ai/artifact/ReJo1R59jU3s6QLKpUL1DS); this
page is what was built.

The MCP server keeps the memory, task, git and pull request tools, and `studio` runs them too.
The browser is the exception: it is a command only (see [Browser](#browser)).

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

The commands are built from `agentcall.Tools`, so a new tool gets a command without extra
work:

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
- **`studio mcp …`** runs the tools of the MCP servers Studio gives the computer as commands,
  and watches them; see [MCP servers](#mcp-servers).
- **`studio forge sync`** is the one command that is not an MCP tool
  (`agentproto.MethodForgeSync`); see below.

## Output and exit codes

- A result that is a string is printed as it is.
- Any other JSON result is printed as indented `key: value` lines in the order of the JSON.
  Text over several lines becomes an indented block.
- `--json` prints the result as JSON instead.
- An image, such as a screenshot, is written to `-o <file>`, or else to
  `$TMPDIR/studio-<tool>-<time>.png`, and the command prints the path.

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
- The error starts with "waiting for the user" or says "call again", as for a browser action
  on a site not yet allowed, or for a takeover.

With `--wait` the command keeps asking every 5 seconds:

- `pr create` waits through `git_pull_request_status`.
- `pr review` waits through `git_pull_request_review_status`.
- `pr comment`, `pr resolve` and `soul propose`, which have no status tool of their own, wait
  through `approval_status`.
- A refusal that only waits is retried as it was.

### Waiting for the user

An answer that waits for the user names its approval: `approval` in `pr review`'s, `pr
comment`'s, `soul propose`'s and `mcp request`'s answers and in `pr create`'s `pullRequest`, and on a pending push in `git pushes`. The command's stderr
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

- `pr create` answers with the pushed branch's pull request once one is proposed.
- `pr review`, `pr comment` and `pr resolve` take `--idempotency-key <key>`. A call with a key this sandbox
  already asked with answers with what that call asked for instead of asking again, which
  for a review would replace the draft. The key is kept in the approval's payload as
  `idempotencyKey` (`store.ApprovalByKey`).
- `soul propose` with the same text and reason from the same sandbox answers with the card
  that waits; a different proposal of the teammate replaces it.

## Links into Studio

`studio links` prints the `studio:` addresses a message can link to (`internal/agentcall/links.go`),
without asking Studio. The web UI turns them into chips ([chat](design/chat-mode.md#links-into-studio));
the two lists must stay in step.

## MCP servers

`studio mcp` runs the tools of the [MCP servers Studio owns](mcp.md) that the computer has, as
commands made at run time: each run asks Studio for the pinned tools (`mcp_servers`,
`mcp_tools`), so a new tool shows up without a new agent binary. A call (`mcp_call`) goes
through the call socket to Studio, which passes it through the same
[limits](mcp.md#limits) and [gate](mcp.md#the-gate) as the harness's MCP client's. The design
is [design/mcp-scripting.md](design/mcp-scripting.md).

    studio mcp                              the servers: slug, title, status, Scripting, tools
    studio mcp <server>                     its tools: name, read or write, policy, description
    studio mcp <server> <tool> --help       the tool's flags, from its input schema
    studio mcp <server> <tool> [--flags]    one call
    studio mcp watch <server> <tool> ...    a watch, below
    studio mcp watches                      the computer's watches
    studio mcp watch stop <id>              stops one
    studio mcp --server <name> ...          a server named like one of the subcommands

- **Scripting.** A call or a watch needs the server's Scripting switch on. Off, Studio asks
  the user once per computer and server (an `mcp.scripting` card) and holds the call up to 30
  seconds; then it exits 75 with the approval, and `--wait` or `studio wait <id>` waits.
  After **Not now** the computer hears so at once for an hour. Listing needs no Scripting.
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
  - the user takes the server from the computer, turns the server off, turns its Scripting
    off, or deletes it or the computer;
  - the tool is turned Off or to Review, its definition changes, the server no longer lists
    it, or it no longer counts as a read (the user turned Treat as read off);
  - its card, at Review, gets **Not now**, is closed, or waits a day without an answer.
- A tool argument named like a watch flag (`every`, `for`, `select`, `until`, `note`, `wait`,
  `args`) is the tool's after the tool; the watch's own flag then goes before the server:
  `studio mcp watch --every 5m <server> <tool> --every …`.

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
