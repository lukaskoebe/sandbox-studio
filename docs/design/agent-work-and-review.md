# Agents' own schedules, background work, readable reviews and suggestions (plan)

Status: plan, approved to build on 2026-12-08 after a review, whose findings are folded in
below. Smaller feedback items of the same time were fixed directly; this covers the larger
ones, each as one general mechanism rather than a fix per server, harness or page.

| # | Feedback | Section |
|---|----------|---------|
| 1 | (found in review) cards that aren't questions hold up scheduled runs | [Which cards block](#1-which-cards-block-the-agent) |
| 2 | Show the long-running tasks agents start in their harness | [Jobs](#2-jobs-background-work-in-view) |
| 3 | A nicer review of MCP call parameters; UI per tool kind; prefill with the user | [Readable MCP calls](#3-readable-mcp-calls) |
| 4 | Expand the unchanged lines in a diff | [Unchanged lines](#4-unchanged-lines-in-diffs) |
| 5 | Agents should be able to register recurring and long-running tasks | [Schedules and reminders](#5-schedules-and-reminders) |
| 6 | Agents linking to places in Studio | [Links](#6-links-into-studio) |
| 7 | Configuration changes through the agent, marked as suggestions | [Suggested changes](#7-suggested-changes) |
| 8 | The Teammate desk is hard to read with a card per thread | [The desk](#8-the-desk-as-one-list) |
| 9 | What's left for an always-on agent | [Always-on](#9-always-on-agents-whats-left) |

The sections are in build order.

## 1. Which cards block the agent

`PendingApprovals` (`internal/store/heartbeats.go`) counts every pending approval of a computer,
and scheduled runs and check-ins wait while it isn't zero (`internal/heartbeat/runs.go`,
`heartbeat.go`), up to 30 minutes, then skip. So an `mcp.watched` news card, which only tells
the user something, holds up the teammate's schedule today. The new cards of this plan would do
the same.

Each approval kind says whether it **blocks** the agent: it does when the agent waits on the
answer (a network request, a push, an MCP call at Review), it doesn't when the card is news or a
suggestion. The flag lives on the kind's registration (`integrations.ApprovalKind.NoWait`), and
the count that holds up runs and check-ins leaves those kinds out. Notifications stay as they
are; suggestions (section 7) set their own. Built 2026-12-08; since 2026-12-22 there is no flag, and
only a request that is held right now holds up a run.

## 2. Jobs: background work in view

**Built** (2026-12-08); see [agent-cli.md](../agent-cli.md#jobs) for what it does. Where it
differs from the proposal below:

- **Who hears of an end.** Only a job whose program exits by itself, or that its guest agent no
  longer knows (it or the computer restarted), sends news into its chat. A stop by the user or
  the agent, a computer that stops, and a job that exits at once on start leave a line in the
  chat instead, with Logs; the agent that started it learns of the last from the command
  itself. News with no chat to go to (a job started from a terminal, a chat that is gone or in
  the terminal) waits on Home, a computer's in one `job.ended` card.
- **"Studio restarted" is not an end.** Jobs run in the computer, so a Studio restart leaves
  them running; on reconnect the guest's list settles the records (exited meanwhile, or gone).
  A guest agent's restart does end them: it kills the process groups its earlier run left, and
  their records end as gone.
- **Restart** makes a new job record under the same name, rather than reusing the old one; the
  chat that restarts it hears of its end.
- **Harness tasks** stay in memory, as before; they end with the agent, and a Studio restart
  ends the agents. One that ends between turns leaves a line ("ended", no exit code); one that
  ends mid-turn leaves none, as the turn shows its work. End background work ends them with
  "ended with the agent".
- **`--port`** makes `studio job start` wait up to 60 s for the port to answer, so the agent
  doesn't poll a server that isn't up yet.
- **Sharing with companions.** The job supervisor (`internal/guest/jobs.go`) shares with MCP
  companions the wait for a program's exit that doesn't reap it (so its process group can be
  killed while its PID is its own) and the output tail. Its log file, its state watch for
  Studio and its PID records, which let a restarted guest agent end the jobs of its earlier
  run, are its own; companions restart by policy, jobs never do.
- The strip lists jobs and harness tasks only; watches and reminders, drawn in the mockup, stay
  where they are.

**What exists.** Studio's Claude subscription shim reports the commands and sub-agents Claude
Code runs in the background (`background_tasks_changed`: id, type, description;
`internal/claudeacp/claudeacp.go`). Studio keeps the agent running while one runs, in an
in-memory map, and shows nothing. No other harness reports background work: `claude-agent-acp`
(API-key Claude chats) is unchecked, and nothing shows Codex 2.1.1 or OpenCode 2.4.5 exposing
it. Studio's own instructions tell agents to start servers with `setsid nohup`, which no harness
lists. A chat's Stop does nothing when no turn runs, so an idle chat with background work can't
be stopped and keeps one of a computer's four agent slots.

**Proposal: jobs the guest supervises,** for every harness.

- `studio job start [--name dev] [--port 3000] -- npm run dev` starts a process in the computer
  under Studio's guest agent, detached from the chat's agent, with its output kept (a ring
  buffer and a log file). `studio job list`, `logs <name>`, `stop <name>`, `restart <name>`.
- Studio records each job: name, command, the chat and teammate that started it, started at,
  state (running, exited with code, stopped by whom, ended because the computer stopped or
  Studio restarted). A table, so it survives restarts; on start Studio asks the guest which jobs
  still run.
- A job that exits tells the chat that started it, as a watch does: a message, framed as
  Studio's, waiting behind a running turn, starting the computer if needed. `--quiet` jobs don't.
- Harness-reported tasks (Claude Code's, through the shim) show in the same list, marked as the
  harness's, read only, with what Studio knows: description and since when. Their end shows as
  "ended", not with an exit code, which the shim doesn't have.
- The harness instructions switch from `setsid nohup` to `studio job start`.
- **In the chat:** a strip above the composer, "2 running in the background", opening the list
  with logs and Stop. A job's end leaves a small line in the chat.
- **On the computer:** Details list all jobs of the computer, with their chat.
- **End background work:** a chat action that shuts its agent down when no turn runs, ending
  the harness's own background tasks with it; jobs have their own Stop.
- A job is not a service manager: no restart policy, no boot start. That keeps it simple; a
  "service" that outlives the computer's restart is out of scope.

**Effort:** medium. Guest process supervision exists for companions in brokers and can be
shared.

## 3. Readable MCP calls

**What exists.** A call waiting on review shows the tool's name, "What the tool says it does"
as plain text, and its arguments as JSON. An Allow runs exactly what was shown
(`internal/mcp/gate.go`), and numbers stay exact on the server (`pin.go`). A readable argument
list (key, value, nested lists, Raw) is being built now for the chat and the card.

**Stage A: a form from the schema, with edits and drafts.** Each tool's input schema is stored
(`mcp_tools.def`).

**Stage A built** (2026-12-08); see [mcp.md](../mcp.md#the-cards-form) for what it does. Where
it differs from the proposal below:

- **Its own route.** Allow with changes is `POST .../approvals/{id}/allow-edited` (patch and
  note, tier Steer like `decideApproval`, the same passkey step-up for a paired device), so
  the shared decide body didn't change. The Go side is `internal/mcp/edit.go`; validation uses
  `github.com/google/jsonschema-go`, now a direct requirement.
- **What a patch may do.** `replace`, `add` and `remove` only; a path must exist (an `add` may
  only add an argument the schema declares, or an item into a list), and a secret-like
  field, or a value holding a secret-like key, is refused server-side too, not only locked in
  the form. A value holding a stored secret of 8 characters or more is refused as well as one
  equal to it.
- **Order.** Studio stores definitions as Go re-marshals them, so properties come sorted by key;
  the form shows the required arguments first, in the order of `required` (a list, which keeps
  the server's order), then the rest.
- **Chips** show only on an explicit `true`, not on the MCP spec's defaults (`destructiveHint`
  and `openWorldHint` default to true, which would mark every unmarked tool).
- **The call log** keeps no arguments still: it hashes the arguments as run and marks the call
  **Edited** (migration 095). The chat's tool card finds an edited call by the line Studio
  puts first in its answer and shows the arguments as run from the approval, those asked
  folded.
- **A draft folded** has **Decline** and **Open**. Its subject ends in `/draft`, so it never
  shares a card with a call to review. A draft sent unedited tells the agent so.
- **Reuse.** The form is `web/src/components/schema-form.tsx` (`SchemaForm`: schema, value,
  base, `onChange`, `editable(path)`, problems), with `diffPatch` and `checkValue` in
  `web/src/lib/json-patch.ts`, for section 7's cards.

- The card shows the call as a read-only form: a field per argument the agent set, with the
  real key, the schema's title and description as plain text attributed to the server, enums
  with their real values, booleans, dates, long text, arrays and objects as groups. `oneOf`,
  `$ref` and deep nesting fall back to the key/value list. Arguments the agent didn't set aren't
  shown as set, and defaults aren't filled in. `destructiveHint` and `openWorldHint` show as chips.
- **Edit** turns it into a form; **Allow with changes** sends only a patch: the paths changed and
  their new values (a JSON Patch subset), never the whole object, so untouched values (64-bit
  IDs) can't be altered by the browser. The server applies the patch to the stored arguments,
  validates the result against the pinned schema, re-checks the tool's policy and definition
  hash, and stores both the asked and the run arguments. "Remember" isn't offered with an edit.
- The agent learns what changed the way a soul edit does: `edited`, the changes and the user's
  note, in `approval_status` and, for `studio mcp`, on stderr. The chat's tool card and the call
  log show the arguments as run.
- **Drafts:** `studio mcp <server> <tool> --draft --args '{...}'` raises the same card with a
  draft flag, even for a tool at Allow. It opens as the form, marked "Atlas's draft", with
  **Send** and **Decline**, and says that the agent will see the edits. CLI only: a harness
  can't add a flag to `tools/call`.
- Secret-like fields (`format: password`, `writeOnly`, names with key, token, secret or
  password) aren't editable on the card and point to Secrets; an edited value equal to a stored
  secret is refused. So a draft can't be used to make the user type a secret where the agent
  reads it.

**Stage B: a sentence per tool.** A form still shows `chat_jid` and `reply_to_message_id`. A view
says what the call does in a sentence with the values in it: "Send a message to
**15550100@chat.example**: *See you at 6*".

- A view is declarative data: a sentence template with placeholders, labels, which fields are
  technical, and formats (phone, email, date, plain text). Checked against a strict schema,
  rendered by Studio's components; no HTML, no links or images in values. It never resolves an
  ID to a name, since that would be an unreviewed call.
- The sentence always shows the tool's real name and, when a model wrote it, "AI-written". Every
  argument the agent set that the sentence doesn't show is under "Other details", open.
- Sources, first match wins: views shipped with Studio's templates (`templates.json`), then one
  the utility model writes, then the form.
- The model writes a view lazily, at a tool's first review, once per definition hash. No editor
  in the first version; Reset drops a written view.

**Stage B built** (2026-12-08); see [mcp.md](../mcp.md#a-sentence-per-call) for what it does.
Where it differs from the proposal above:

- **One more format**, `message` (free text, quoted, cut with Show all), next to `text`,
  `phone`, `email`, `date` and `number`. A part in `[ ]` is left out when an argument in it isn't
  set, so one sentence fits calls with and without optional arguments.
- **Its own route, not the card.** The view isn't put into the `mcp.call` payload: the card
  reads `GET .../mcp/{id}/views` and takes the entry whose definition hash is its own, so a
  view written in the background never rewrites an approval that may have been decided
  meanwhile. Writing publishes `mcp`, which the card already refetches on. Reset is
  `DELETE .../mcp/{id}/tools/{name}/view`, tier StepUp like a tool's policy.
- **The budget is memory's.** The write goes through `agentmem.Service.Call`: the environment's
  utility model (`EnvironmentUtility`), memory's daily budget of cost and calls, counted in its
  usage. No new model plumbing; the e2e build swaps in a fake model (`internal/e2e/mcpview.go`).
- **Refused answers are kept.** An answer that fails the checks is stored as refused, with why,
  so the model isn't asked again for that definition until Reset; a call that fails stores
  nothing and the next review retries. The tool list shows both.
- **Where "Other details" draws the line.** Only top-level arguments shown whole by a
  placeholder leave it: `{assignee.name}` leaves all of `assignee` there, and a value that is an
  object or a list of objects shows as "[label, below]". Labels show on hover and for an unset
  value, not as Other details' field names, which stay the real keys.
- **Templates.** No messaging template exists, so the shipped views are GitHub's
  (`issue_write`, `create_issue`, `add_issue_comment`, `create_pull_request`) and Linear's
  (`create_issue`, `create_comment`). They apply to servers set up from the template or from a
  registry entry with the same `server.json` name, and only when they fit the tool's schema.
- **The card.** The sentence sits in a box under Arguments, captioned "AI-written summary of
  `tool`" or "Studio's summary of `tool`"; **All arguments** brings back the whole form, and
  Edit shows the whole form with the sentence following the edit.

**Effort:** A medium, B medium.

## 4. Unchanged lines in diffs

The diff component can expand the lines between hunks when it has both versions of a file.
Diffs come from several places: a computer's working tree, a push review in Studio's staging
repository (the computer may be off), turn snapshots, commits and merges. Each source gets a
"file at a side" loader that fetches by the blob IDs in the patch's `index` line, so a file
edited since doesn't misalign, with a size cap. "Show 20 more lines" and "Show all" between
hunks. Effort: small to medium; it follows the scroll-flicker fix in the same component.

Built 2026-12-08 ([git review](../git-review.md#review-feedback), [frontend](../frontend.md)),
with two loaders: a computer's working tree (the guest's `git-blob` op, `git diff
--full-index`, the working tree's side read from the file while it still hashes to its ID) and
a push review with its commits (Studio's staging repository, only the versions its diffs
name). Turn snapshots don't expand: the guest's own diff has no `index` line and its snapshots
keep files by SHA-256 of their own. Nor do a forge's pull request reviews (the forge's diff has
abbreviated IDs or, on GitLab, none, and fetching would need the forge), an MCP definition's
diff or a tool call's edit in a chat. The library's buttons, labelled and keyboard-reachable,
and its Expand all button made visible in the stacked view (Shift-click in split), rather
than "Show 20 more lines" text; the trailing "More unchanged context may be available" shows
until the first load says how many. Expanded lines take no line comments.

## 5. Schedules and reminders

**What exists.** A task can get a schedule from the user, at the host's local time; each run
works in a chat of its own ([scheduled-tasks.md](scheduled-tasks.md)), at most 20 schedules per
teammate. Agents add tasks (`task_create`) but can't schedule them. Watches (`studio mcp
watch`, released in v0.37.0) poll a read tool and message the chat. And there is a way around
any budget today: a backgrounded `sleep 3600 && ...` makes Claude Code start a turn by itself
when it ends.

**Part 1: ends and quiet runs, for every schedule.**

- A schedule gets an end: a date or a number of runs.
- "Only tell me when something changed": Studio decides from facts, not the agent's word. A run
  that raised a card, made a write call, pushed, or changed files is never quiet. A quiet run's
  chat is marked quiet (new state) and doesn't notify; Activity counts quiet runs.
- The task API's `PUT` keeps fields a client doesn't send, so the TUI and older pages don't drop
  the new ones.

**Part 2: reminders, on the watch machinery.** `studio remind --in 20m "check the deploy"` or
`--at <RFC 3339 time>` wakes the same chat once: a timed watch, with its persistence, delivery
(waits behind a running turn, starts the computer), caps and list. One pending reminder per
chat, at least a minute ahead, at most 7 days. Studio echoes the resolved host time. The note
reaches the agent as Studio's message ("Reminder you set at 14:05: check the deploy"), never as
the user's. A chat that is deleted or handed to the terminal drops its reminders.

**Part 3: schedules agents propose.** `task_create` and `task_schedule` take a schedule; the
schedule waits in a `task.schedule` card until the user approves.

- The card shows the whole task text, the schedule in the host's time, the end (required for a
  proposed schedule), the computer it runs on, and that the teammate can add notes to the task.
- A proposed schedule is pinned to the proposing computer and ends with it, since its rules and
  MCP servers are what the user approved.
- An agent can't change a schedule the user set, except as a new proposal showing before and
  after.
- **Budget per teammate:** turns the agent starts without the user: schedule runs, reminders,
  watch and job messages, and Claude Code's own unprompted turns, 48 a day by default. Past it,
  they wait for a card "Atlas has used its 48 turns of the day" with Allow 24 more. The budget is
  a step-up setting.
- "Schedule without asking" is left for the rules of section 9, where it is one of the outcomes.

**Effort:** part 1 small, part 2 small, part 3 medium.

Built 2026-12-08 ([scheduled-tasks.md](scheduled-tasks.md#ends-and-quiet-runs), migrations 092
to 094). Where the build differs:

- Reminders have a table of their own (`chat_reminders`), not the watches': a watch polls a
  tool, a reminder has only a time. They share the delivery (`internal/api/reminders.go`
  follows the watch messenger), not `internal/mcp`'s code.
- The budget is one call, `budget.Spender.Spend(ctx, sandbox, kind)`, made by scheduled runs
  (`internal/heartbeat/runs.go`), reminders, watch news (`internal/api/mcpwatch.go`) and the
  harness's own turns (`chat.Service.OnOwnTurn`, which Claude Code's turns after a background
  task reach). Jobs spend `budget.Job` when a job's end is written into its chat
  (`internal/api/jobs.go`).
- Quiet runs are counted in the teammate's Check-ins and runs, where runs in a row fold into
  "3 quiet runs of …", not on the Activity page, which lists decisions.
- Check-ins and Run now don't count: the user set or started them.
- Past the budget a scheduled run waits as for a busy teammate, so 30 minutes at most, then is
  skipped; a reminder stays pending; watch and job news go to Home; an own turn is stopped, as
  Stop does. Not today skips, fails and stops them.
- Taking away a schedule the teammate set needs no card; taking away the user's is a proposal.
- A proposal's card subject carries the task's short ID, so two tasks of one title each have a
  card. A newer proposal for a task replaces its card, at most 5 an hour, and 5 of a
  teammate's wait at once.
- A proposal is made against the task's schedule, who set it and its computer, as suggestions
  are against their base: once that changed, Allow changes nothing and closes the card as
  `outdated`.
- A reminder refused by Not today fails, with the reason, rather than waiting a day. Closing
  the card without an answer is not Not today: it holds the turns for an hour, then asks again,
  so a reminder stays pending and a run waits, as for the card.
- The TUI shows ends and quiet runs, but no reminders or proposals: its sessions list has no
  watches either.

## 6. Links into Studio

Agents may write `studio:` links: `[the rule](studio:network/rule?host=github.com)`.

- Only in the agent's own message text; tool output, watch results, memory, tasks and Lead's day
  render them as plain text.
- A fixed grammar of places: the network list (filtered by host), an MCP server and its tools, a
  secret by name, a computer and a tab, a teammate and a tab, a settings section, a review. Search
  parameters are never passed through: several routes prefill forms from them.
- Rendered as a chip whose label Studio writes from the destination ("Network · github.com"),
  so the agent's text can't mislabel it.
- Agents get the list from `studio links`. Built 2026-12-08 ([chat](chat-mode.md#links-into-studio)):
  a teammate or computer is found by its ID or by its name in lower case with dashes; the
  managed instructions name the command.

## 7. Suggested changes

Suggestions are approval kinds, `suggest.<operation>`, like a soul edit: the payload sits on the
approval, and Allow calls the same server function as the settings page, in one transaction.

- Each kind has a strict typed payload (unknown fields refused), and its scope is the asking
  computer or teammate. The card computes before and after when shown and refuses a change whose
  base moved.
- Its tier (who may decide it, on a phone, with a passkey) comes from the settings operation's
  in `internal/api/tiers.go`. An operation in the Local tier can never be a kind, by a test.
  Never as a kind either: secrets and their hosts and scopes, security levels, proxy rules,
  remote access, host folders and logins, commit signing, updates, other teammates' settings, the
  budget.
- Caps and replacement as for soul edits: one pending per kind and subject, older ones replaced.
- The card is marked **Proposed** (it was **Suggested** until proposals got one frame,
  [gates and grants](gates-and-grants.md#stages) stage 5) with the agent's reason as the
  agent's words. Suggestions don't block the agent (section 1) and don't notify the OS; the
  settings page they concern shows a banner, "2 proposed changes", that opens them.
- `studio suggest <kind> ...` makes one.
- Kinds that have no flow today, first: a network rule (add, change, delete) for this computer,
  and a tool's policy on an MCP server this computer has. Giving a computer an MCP server
  (`mcp.connect`), soul edits and the hold-and-ask network card already exist; they get the
  Suggested look, not a new flow.

**Effort:** medium for the mechanism and two kinds.

**Built** 2026-12-08 ([agent-cli.md](../agent-cli.md#suggested-changes), `internal/suggest`,
`web/src/components/suggestion.tsx`). Kinds `suggest.createRule`, `suggest.updateRule`,
`suggest.deleteRule` and `suggest.setMCPToolPolicy`, named after the settings operations; Apply
calls `api.changeRule` and `api.setToolPolicy`, which the Network page's and the server page's
handlers now call too, and writes the rule or policy with the decision in one store transaction
(`store.ApplySuggestion`). `TestSuggestionKinds` checks every kind against `tiers.go` and the
never list; a phone decides them with a passkey (`deviceMayDecide`). Where it differs:

- **Caps.** One waiting per kind and subject (for an add the host and scope, for a change or a
  delete the rule, for a policy the tool), 5 an hour per kind and subject, and 5 waiting per
  teammate.
- **Decline.** The note goes into the chat the suggestion came from, as the user's message with
  a line naming the suggestion, and `studio wait` answers `declined` with it. It spends no turn
  of the day.
- **The CLI** names a rule by its host and scope, with `--id` only when several rules share
  them, so the agent needn't know IDs; `studio info` lists them.
- **Not offered:** environment-scoped rules, the `*` host, proxy and Caddy rules, a tool's Off
  and Treat as read, and a tool whose definition changed (`changed`). Applied rules keep origin
  `manual`, as the dialog's.
- **The Suggested look** goes on `mcp.connect` and soul edits (the chip in the list). The
  hold-and-ask network card doesn't get it: it is a held connection that stops the agent, not the
  agent's proposal.
- **Where they show:** the desk's and the full home's second `CardGroup` ("Suggested", dashed,
  "No notification; Atlas doesn't wait"), a Suggested section below Needs you on Home, and the
  banner on the Network page's Rules and on an MCP server's Tools. `usePendingApprovals` leaves
  them out, so they count in no badge, title or notification; `usePendingSuggestions` lists them.
- **No chat card** and no new link kind: the agent links the place with `studio:network/rule` or
  `studio:mcp/<slug>`. No migration.

## 8. The desk as one list

Today the desk is a timeline of a card per thread, with day dividers and smaller events. The
sidebar already lists threads as rows, so the desk should add what the sidebar can't: grouped by
what needs the user, with the waiting cards inline, one line of the last message, a thread's
jobs and reminders as badges, and suggestions in their own group below *Needs you*. Mockups
compare an inbox (A), a running log (B) and two panes (C); A is recommended. The desk is
decided before section 2's badges and section 7's group land on it.

Built 2026-12-08 as A ([teammates](../teammates.md#the-conversation), `teammate/inbox.tsx`):
the waiting cards first, then the threads in Needs you, Working and Earlier, the thread at work
open on its last lines with Open thread and Stop. Differences from the mockup:

- A waiting row says what it asks in the cards' words ("Asks to run make test"), as the thread
  cards did, rather than "Waits on Network access: …".
- A row names its computer only when the teammate has more than one.
- What the sidebar can't show and the mockup left out, the facts learned, tasks added and done
  and terminal sessions, is a **Lately** list of short rows under the computers (below the
  threads on a narrow page). Agents in terminals are rows under Working; the Now card stays for
  the browser alone.
- The last lines open on a wide list only; a phone has the rows alone.
- Finished threads older than two weeks wait behind "N older threads" at the list's foot.
- The desk beside an open computer has the same list in two-line rows, the first 8, then All N
  threads.
- Left for later: section 7's group goes in the page's list of card groups (`CardGroup` in
  `home.tsx`), section 2's and 5's badges in a row's `badges` (`RowBadge` in `inbox.tsx`), and
  a thread whose jobs run can move to Working in `deskGroup` (`lib/threads.ts`).

## 9. Always-on agents, what's left

An agent that works towards the user's goals around the clock, within rules the user writes.
Built: MCP scripting and watches, remote access with passkeys, the phone. Left: rules in plain
words and one reviewer for browser actions, MCP calls, messages and pushes, Lead dispatching
within the rules, and event triggers (section 5 gives it reminders, proposed schedules and a
budget); read-only runs; the user's laptop as a computer; notifications, channels, voice and
always-on.

## Cut

A soul migration onto suggestions, a view editor, a model or harness suggestion kind, a
separate "service" kind (jobs cover it), and per-call views written fresh for each review.
