# Gates and grants (design)

Status: started 2026-12-09. Built so far: the shared wait (`internal/approvals`), where every
gate notes what it holds (stage 1), one decision for every kind (stage 2), and the
kept answers behind one interface, with a time for the kinds that had none (stage 3), and
`unknown: ask | deny` with `studio allow` (stage 4). The rest is a plan. It builds on [approvals](../approvals.md)
as they are.

Studio's features come down to a few things the core does: run machines and their storage,
route their traffic, ask the user, reach into a guest, and keep scopes and secrets. Everything
else is a module that combines them ([integrations](../../internal/integrations)). Asking the
user is the least shared of these today. One `approvals` table and one decide endpoint exist;
below them every kind has its own way to wait, to remember an answer and to say how long the
answer holds. This design gives them one.

## What differs today

| | Network | MCP call | Browser action | Credential |
|---|---|---|---|---|
| Waits for an answer | 60 s, woken by a channel per environment | 30 s, then queued | 30 s | 100 s |
| What stays allowed | `rules` | `mcp_tools.policy` | `browser_patterns` | `credential_grants` |
| Lifetimes | once, 1 hour, always; this session in a browser | once, always | once, always | until it stops, always |
| Scopes offered | sandbox, teammate, environment | the server's tool, everywhere | teammate and origin | sandbox or teammate |
| List and revoke | Settings → Network | the server's page | the teammate's browser settings | none |

Before stage 2 the core's `integrations.Decision` also carried fields of single kinds
(`PullRequest`, `Force`, `Review`, `Comment`, `Soul`, `MCPID`, `ArgsPatch`), "always" was
`remember` for three kinds and a rule for the network, and a rule's hour was a time each client
worked out. Network approvals still have a `Decision` type of their own in `internal/policy`,
which the API fills from the common one.

## Three classes in one table

The `approvals` table holds three different things. Naming them removes flags such as `NoWait` (gone since 2026-12-22: only what is held holds up a run).

- **Gates** hold an action until someone answers: `network`, `network.request`, `mcp.call`,
  `browser.action`, `browser.credential`, `browser.control`, `credential.issue`,
  `chat.permission`, `git.push`, `git.credential`. A gate's answer can leave a grant.
- **Proposals** are an agent asking for a change to configuration: `teammate.soul`,
  `task.schedule`, the rule and tool-policy suggestions of `studio suggest`, `mcp.connect`,
  `memory.share`. With configuration as a file they are one mechanism: a patch to a declared
  object, refused when its base changed, as `suggest` does now.
- **Notices** hold nothing up and ask nothing that an action waits on: `chat.reminder`,
  `git.sign`, `secret.rejected`. `studio.report` and `teammate.budget` are requests only the
  user acts on; they sit between the two and stay as they are for now.

## The model for gates

**Request.** Common: the kind, who asks (the sandbox, and through it the teammate and the
environment), how long the action waits, and what happens when nobody answers. The kind's own:
the payload, and what counts as the same request (`RequestApproval` merges repeats by subject,
`RequestExactApproval` replaces a card whose payload changed).

**Decision.** Common: allow, deny or dismiss; a lifetime; a scope (the sandbox, its teammate,
the environment); a note. The kind's own: its options as JSON that it checks itself, such as an
edited pull request title or the patch of a call's arguments.

**Grant.** What an answer leaves behind. Common: the effect, the scope, when it ends, where it
came from (`manifest`, `decision`, `reviewer`), how often it decided and when last. The kind's
own: the matcher. A host pattern with ports, a method and a path. An origin with an action. A
server with a tool and the hash of its definition. A secret.

### Lifetimes

One vocabulary, in `internal/approvals/lifetime.go`:

| Lifetime | Means | Kept |
|---|---|---|
| `once` | this request only | nowhere |
| a time, such as `1h` | until then; a minute at least, 30 days at most | as a grant with an expiry |
| `session` | until the run ends: the sandbox stops, or the browser's session | in memory |
| `always` | until someone removes it | as a grant |

The server works out the expiry: the web card, the TUI's `h` and `studio approve --for 1h` all
send `1h`. Before, the browser computed "1 hour" and sent a time, and the CLI had no way to
say it. A kind offers the lifetimes it can keep (`ApprovalKind.Lifetimes`, and `lifetimes` on
an approval's view). Since stage 3 a browser action, a credential and an MCP tool take a time
too: their grants carry an expiry.

### Who decides, in order

1. A grant that covers the request.
2. What the environment or the teammate allows without asking: the security level and the
   curated list for network, a tool's `readOnlyHint` for MCP.
3. An automatic decider, where one is set: the AI reviewer today, a content policy later
   ([network proposals](network-proposals.md), section 6).
4. A person, while the action is held.
5. Nobody answered: the action fails, and the request stays in the inbox.

With `unknown: deny` for an environment, step 4 is skipped: the request is recorded, the
action fails at once and says so. That is the unattended mode, the same for every kind.

The same happens for one computer while its teammate works on its own (level Acts): see
[working on its own](#working-on-its-own).

## Working on its own

*Built 2026-12-19 (migration 129).* How far a teammate goes without the user is one setting of
it, `teammates.on_its_own`, with three levels. It is a preset over the gates above, not another
mechanism: no level allows anything a rule, a tool's policy or a review doesn't.

| Level | `studio next "<what>"` | What no rule allows, while it works alone |
|---|---|---|
| Off (default) | refused: the user hasn't turned it on | asks and holds, as ever |
| Suggests | a card marked Proposed (`chat.next`); Apply starts the turn | asks and holds, as ever |
| Acts | starts the turn in the same chat once the running one ended | refused at once and recorded |

**A next step** (`internal/nextstep`, table `chat_next_steps`) is a title and a short brief. One waits
per chat; a newer one replaces it. A chat's agent sets five an hour at Suggests and 30 at Acts, then the call is refused. At
Acts it starts by itself up to `own_turns` a day (6 unless the user sets another number), each
also a [turn of the day](scheduled-tasks.md#turn-budget) of the kind `next`. It becomes a card
instead when the own turns are used up, the turn budget or the week's share is, it repeats the
step before it, or the turn that set it was stopped, failed or cut off by a restart of Studio. The
user's queued messages go first. The message in the chat has its own origin and is fenced as the
agent's words, never the user's.

**Is the user there?** `approvals.Asks` decides it in one place for every kind that holds an
action. At Acts, and only there, it looks at the computer's running turns (`approvals.Presence`,
`chat_turns.alone`):

- Every running turn was started without the user: the action is refused at once and recorded with
  `alone`.
- Any was started by them, or took a message of theirs while it ran: it asks. So it does while an
  agent or a program runs in a terminal of the computer, while the user has the browser in hand,
  while no turn runs, and whenever Studio can't tell.
- A call that names its chat (an MCP tool, the agent's own permission request) is judged by that
  chat's turn alone.

| Started by the user | Started without them |
|---|---|
| a message, also one sent into a running turn; a review or a note sent to the agent; Run now; a step or a plan of Lead's they applied | a scheduled run, a check-in, a reminder, a watch's or a job's news, Studio's word about a scan, a question from another teammate, Lead by itself, an own step, a turn the harness started |

The rule only ever makes Studio stricter than it was: the one thing it decides is whether to wait
for someone. Pushes, reviewed MCP drafts and proposals hold nothing and keep their cards. The
agent hears that the user isn't there, that the request is recorded, and to go on with what is
allowed or to end and say what it needs. Home has what was refused as one line per teammate
("Refused while Iris worked on its own: 3 requests"), which neither notifies nor counts; allowing
one there covers the next try. The same request made again with the user there turns the record
into an ordinary card.

**Who sets it.** The user, in the teammate's settings. Raising it from a paired device takes a
passkey check; switching it off doesn't, and drops the steps that wait. In a repository it is
`on-its-own` in teammate.yaml, a gated file, so a teammate can only propose it, and the change is
marked as letting more through. The number of own turns isn't in the file. A copy or an import of
a teammate at Acts starts at Suggests and says so.

**Not built: "acts, but changes nothing".** A level that lets a teammate work on its own without
changing anything was considered and left out. A teammate works on its real files, in its one
computer; Studio sees what leaves the computer, not each write inside it. The level's name would
promise what nothing enforces. It needs a copy of the disk for each such run, thrown away or
shown as a diff at the end; until a run can have that, Suggests is the level that changes nothing.

## Quirks the model must keep

These exist for good reasons. Each is a rule of its kind, on top of the common parts.

- **A card allows exactly what it shows.** `mcp.call`, `browser.action`, `browser.credential`
  and `git.push` replace a pending card when the payload changes (`RequestExactApproval`).
- **An allowed action can still be running.** A held MCP call waits for the call's result, not
  for the decision; the browser's `fill_credential` waits for the fill. `approvals.Await` takes
  the kind's own test for "settled".
- **Once is wider than one request in a browser.** Allow once on a page's card lets its other
  GETs through; a POST gets a card of its own (`onceCovers`). A preflight's once covers the
  request it asked about, for 30 seconds.
- **A session answer makes no rule.** A browser's approved sites live in the broker's memory
  and end with the browser session; a credential's "until it stops" holds for the run that
  asked (`runKey`: the sandbox and its start).
- **A grant can be pinned to what was seen.** "Always allow" for an MCP tool holds for the
  definition the card showed (`AllowMCPToolAsSeen`); a changed tool asks again.
- **Network connections wake on rules too.** A new rule settles every pending request it
  covers, so they wait on the environment's rules, not on one approval.
- **Some scopes are fixed.** An MCP broker's rule is always its own; a host port and a local
  network entry are never granted by an answer.

## Stages

1. **One wait.** *Built.* `approvals.Waiters` wakes whatever holds an action for an approval,
   and `approvals.Await` waits on it with the kind's hold and the kind's test. The API wakes
   the waits after any decision. MCP calls, connects and scripting, credentials and browser
   actions wait this way; the browser broker polled every 200 ms before. Every kind notes what
   it holds there (`Hold`, `HeldUntil`), the network engine and chat permissions too, so any
   pending approval says whether an action still waits on it (`held`, `heldUntil`). Two kinds
   keep their own way to wake, on purpose: the network engine its channel per environment, for
   the reason above, and a chat permission its hand-over in the chat's memory, since the
   answer carries the option the agent offered and must settle with the chat's item.
2. **One decision.** *Built.* The decide endpoint takes `lifetime`, `scope` and `options` for
   every kind ([approvals](../approvals.md#one-decision)). `integrations.Decision` has no
   per-kind fields: a kind declares its lifetimes and an options type, the API checks a
   decision against them, and the kind reads its options from JSON. The older bodies are
   still read. To do: the kinds' options are named in the API's description but have no
   schema of their own there, since the description is made without the integrations; the
   web therefore still sends the git, soul and MCP options in their older, typed spelling.
   Once modules declare themselves statically (the module interface), their option types can
   be listed in the description and the older fields dropped. `scope` is passed on but only
   the network engine reads it; the kinds with a fixed scope get theirs declared in stage 3.
3. **Grants behind one interface.** *Built.* `rules`, `browser_patterns`, `mcp_tools.policy`
   and `credential_grants`, and the answers kept in memory for a browser's session or a
   sandbox's run, each list and revoke through `approvals.Source`
   ([approvals](../approvals.md#standing-answers)). One API, one settings page and
   `studio answers` list what stays answered across kinds. Patterns, tool policies and
   credential grants got an expiry and an origin (migration 098), and with them a time as a
   lifetime. To do: `covers` stays each kind's own check, since the interface gained nothing
   from sharing it; hit counts exist for rules only; `session` for a browser action and an
   MCP call, which needs a place in memory keyed by the browser's or the sandbox's run, as
   credentials have; a denial kept for an MCP tool or a credential, which neither store can
   say today; and the kinds with a fixed scope still ignore `scope`.
4. **Unknown: ask or deny**, per environment, and `studio allow … --for 1h`. *Built.*
   `environments.unknown` is read by every kind that holds an action
   ([approvals](../approvals.md#nobody-to-ask)): with `deny` the request is recorded and the
   action fails at once, with one sentence for every kind. `studio allow <host>` makes a rule
   ahead, for good or for a time that Studio counts (`lifetime` on a new rule). To do: allowing
   an MCP tool, a browser action or credentials ahead from the CLI, which needs a way to
   create a grant through `approvals.Source` as it lists and revokes one; the setting in the
   environment file, with the manifest; a question an agent asks the user in a chat, which
   still waits for an answer. Per teammate it is [working on its own](#working-on-its-own).
5. **Proposals as patches.** *Built, ahead of the manifest.* A kind that proposes a change to
   configuration says so in one form (`integrations.ApprovalKind.Proposed`,
   `approvals.ProposedChange`): what it changes, where in the environment file, the change as
   lines of that file, and why it can't be applied once what it was proposed against changed
   ([approvals](../approvals.md#proposals)). Every proposal's card has one frame around the
   kind's own body: Proposed, the path, the lines, and Decline…, Edit first, Apply, which give
   way to See both and Ask again on a stale one. A soul proposal is now refused as the others
   are when the instructions changed under it, unless the user edits it; a suggested rule can
   be edited before it is applied. To do: the lines are written by `internal/manifest` for the
   objects proposals touch only, in the YAML the manifest will use; with the manifest a
   proposal becomes a patch that the file's own apply takes, the base becomes the object's
   hash in the file instead of each kind's own, and the path in a card can be followed into
   the file. `mcp.connect` keeps its own answers (which server, or setting one up) and
   `memory.share` has no path, since memory isn't in the file.
6. Merging the four tables, if the interface shows it is worth a migration.

Each stage keeps every card's body as it is. A push review needs its diff and a memory conflict
its two facts; a form made from a schema would be worse.
