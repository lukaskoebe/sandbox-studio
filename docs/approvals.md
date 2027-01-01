# Approvals

Every action Studio holds for the user is a row in one `approvals` table: kind, subject,
typed payload, status (`pending`, `approved`, `denied`, `dismissed`), attempts and, for
network approvals, the rule it created. A repeated request with the same subject while one
is pending raises `attempts` instead of adding a row. Where the payload says what an Allow lets
run (browser actions and credentials, git pushes) that holds only for an identical request: one
with another payload dismisses the pending row and makes a new one, so a card always shows what
it allows, and an answer to the old card finds it gone (`Store.RequestExactApproval`).

## Kinds

| Kind | Raised by | Decided by |
|---|---|---|
| `network` | a held connection to a host no rule covers | `internal/policy` ([network](network.md#hold-and-ask)) |
| `network.request` | a request on a connection the gateway terminates (a browser VM's HTTPS, or a curated read-only host's) that no rule covers | `internal/policy` ([network](network.md#hold-and-ask)) |
| `git.push`, `git.pr` | a push to the virtual remote, which can open its PR; a PR proposal after a push approved by a client that doesn't offer that | `internal/gitreview` ([git review](git-review.md)) |
| `browser.action`, `browser.credential`, `browser.control` | broker tools that need a decision; `fill_credential`; `browser_request_control` while the user drives | `internal/browser` ([browser](browser.md)) |
| `memory.share`, `memory.conflict` | `share`, `remember` with scope `shared`, "promote to shared"; consolidation | `internal/agentmem` ([memory](memory.md)) |
| `git.sign` | a commit or tag Studio signed for a computer, recorded as decided for Activity | nobody: Studio's checks decide ([git review](git-review.md#commit-signing)) |
| `git.credential` | git asking credentials for a host no forge covers | `internal/gitreview` ([git review](git-review.md#credential-hints)) |
| `secret.rejected` | a host answering 401 three times in ten minutes to requests carrying a secret | `internal/secretcheck` ([network](network.md#refused-secrets)) |
| `credential.issue` | `studio-agent credential` asking for credentials from a secret with a kind | `internal/credentials` ([network](network.md#credentials)) |
| `studio.report` | an agent offering a report for Studio's developers (`report_issue`) | `internal/reports` ([reports](reports.md)) |
| `teammate.soul` | a teammate's agent proposing a new soul for itself (`soul_propose`); a newer proposal of the teammate replaces the card | `internal/souls` ([teammates](teammates.md#soul-changes)) |
| `app.publish` | a teammate's agent proposing an app it keeps for the user, or a change of what one is (`studio app propose`); a newer proposal of the app replaces the card. With the settings in the repository it is a `studio.proposal` instead | `internal/apps` ([design/apps.md](design/apps.md)) |
| `task.schedule` | a teammate's agent proposing a schedule for one of its tasks, or taking one away (`task_create`, `task_schedule`); a newer proposal for the task replaces the card | `internal/tasks` ([scheduled tasks](design/scheduled-tasks.md#schedules-agents-propose)) |
| `teammate.budget` | a teammate's agent past its turns of the day, once a day; Allow gives 24 more, Deny is Not today | `internal/budget` ([scheduled tasks](design/scheduled-tasks.md#turn-budget)) |
| `teammate.ask` | a teammate's agent asking another teammate a question (`studio ask`), the first time for the pair, or each time when the other's network level is freer | `internal/peers` ([teammates](teammates.md#questions-between-teammates)) |
| `chat.reminder` | a reminder an agent set (`studio remind`), and what became of it, recorded as decided for Activity | nobody: Studio records it ([scheduled tasks](design/scheduled-tasks.md#reminders)) |
| `mcp.call`, `mcp.tools` | a call to an MCP server's tool at review; tools a server added, changed or removed | `internal/mcp` ([MCP servers](mcp.md)) |
| `chat.permission` | a permission request from an ACP agent | `internal/chat` ([chat design](design/chat-mode.md)) |

Kinds other than `network` belong to an integration (`internal/integrations`): each declares
its approval kinds with a decide function, and the API hands the decision to the owner.

## One decision

Every kind is answered in the same form (`integrations.Decision`, and `DecideBody` on the
wire):

| Field | Means |
|---|---|
| `action` | `allow`, `deny`, or `dismiss`, which only closes the request |
| `lifetime` | how long the answer holds: `once`, `session`, `always`, or a time such as `1h` (a minute to 30 days), which Studio counts from the answer. Omitted is the kind's usual one |
| `scope` | whom a kept answer covers: `sandbox`, `teammate` or `environment`. Kinds whose scope is fixed ignore it |
| `note` | for the agent, or kept on a network rule |
| `options` | the kind's own, as an object |

A kind declares what it takes beside its decide function (`ApprovalKind.Lifetimes` and
`.Options`), and the API checks a decision against that before the kind sees it. A lifetime
that isn't the kind's is refused with the ones it takes. `options` are checked against the
kind's options type with the API's own tags (`maxLength`, `enum`), so an option the kind
doesn't have, or one too long, is a 422 that names it. An approval's view lists its
`lifetimes`, so a client offers the same choices without knowing the kind.

| Kind | Lifetimes | Options |
|---|---|---|
| `network`, `network.request` | `once`, a time, `always` (the usual one); `session` for a browser's request | `host`, `ports`, `method`, `pathPrefix`, `browserOnly`, `range` (`api.NetworkOptions`) |
| `browser.action` | `once`, a time, `always` | none |
| `credential.issue` | `session` (the usual one), a time, `always` | none |
| `mcp.call` | `once`, a time, `always` | `argsPatch` (`mcp.CallOptions`); an edited call or a draft runs once |
| `chat.permission` | `once`, `always`: the agent's own "always" option, or its one-time one when it offers no other | none |
| `git.push` | none | `pullRequest`, `force`, `updateCheckedOut` (`gitreview.PushOptions`) |
| `git.pr` | none | `pullRequest` |
| `git.review`, `git.comment` | none | `review`, `comment`: the draft as the user edited it |
| `teammate.soul` | none | `soul` |
| `mcp.connect` | none | `mcpId` |

For a network request the engine spells the lifetime out (`policy.Decision.lifetimed`): `once`
answers the held connections and makes no rule, a time makes a rule that expires then,
`session` allows a navigation's site, or the hosts a pattern covers, in that browser until it
stops, and `always` makes a rule. A denial can't hold for a session.

The other kinds keep a time the way they keep `always`, with an end: a browser action's
pattern, a credential's grant and an MCP tool's allow each carry when they stop, and read as
gone from then on. Their cards offer one hour under More decisions; the API and
`studio approve --for` take any time. A paired device needs a passkey check for an answer
that is kept for a time, as for one kept for good.

The older spelling is still read, so a script written against it keeps working: the options
as fields beside `action` (`host`, `force`, `soul` and the rest), `remember: true` for
`always`, `expiresAt` for a rule's time, and the actions `allow_once`, `deny_once`,
`allow_session` and `allow_site`. An option given both ways, or an older action with a
lifetime that says otherwise, is refused. The web UI, the TUI and the CLI send the new one.

## Waiting for an answer

An action held for an approval waits in one place (`internal/approvals`): `Waiters` wakes
whatever watches an approval when it changes, and `Await` waits on it for the kind's hold with
the kind's own test of "settled" (an MCP call waits for its result, not only the decision). The
API wakes the waits after any decision (`decideIntegration`), and a kind wakes them itself when
it settles an approval another way. A wait reads its approval again every second regardless, so
a path that forgets to wake costs a second, not an answer. MCP calls, connects and scripting
requests, credentials and browser actions wait this way. The network engine wakes its held
connections per environment, since a new rule settles every request it covers, and an agent's
permission request is answered in its chat's memory, where the answer and the chat's item
settle together.

What is held is noted in the same place, by every kind (`Waiters.Hold`, `Waiters.HeldUntil`):
the network engine's connections, a tool call, a command that asks for credentials, and an
agent's permission request, which waits for as long as it takes. A pending approval's view
says so: `held` is true while an action waits on the answer, and `heldUntil` is when the last
of them gives up, absent for one that waits without a limit. Without `held` nothing waits, as
after the hold ran out or a restart: an answer then helps the next attempt, or runs a queued
MCP call. A gate notes its hold and then announces the approval again, so a page that reads it
for the event sees the hold. A closed Needs you row shows it as "Held, 24 s left" for any kind
but a browser's request, whose card is as it was; only a
connection's row also says "No longer held", since the other kinds' cards say what an answer
does then.

<a id="how-the-agent-hears-of-an-answer"></a>
### Once nothing waits

An answer that comes after the agent stopped waiting is told with the chat's next prompt
(`internal/decisions`, migration 132), so it costs no turn: "[Studio] The user answered what you had
asked for", with a line for each `git.push`, `git.pr`, `git.comment`, `git.resolve`, `mcp.call` and
`mcp.connect` and what became of it. The chat that asked is told, or any chat of the computer's when
that one is gone or in a terminal. A call that was allowed and still runs is told once it ended.
Nothing is told twice: an answer that a held call, `studio wait` or `approval_status` gave, or that the
user sent from the review, is left out, and so is one older than a week.

A denial with a note is something to do, so it goes into the chat and starts a turn: for an MCP call
at once, for a comment and a resolve after 12 seconds, unless `studio wait` or `--wait`, which ask
every 5, read it by then. A review's comments go where the review sends them.

## Standing answers

An answer that is kept decides later requests without asking. Each kind keeps its own where
it always did, and all of them are listed and taken back in one place (`approvals.Grant`,
`approvals.Source`):

| Source | Kind | What it lists | Revoking it |
|---|---|---|---|
| `rule` | `network` | the rules that allow, deny or proxy and haven't expired (`policy.Engine`) | deletes the rule and settles what waits |
| `browser-pattern` | `browser.action` | a teammate's patterns that allow or deny an action on an origin | removes the pattern |
| `browser-session` | `network.request` | the sites and hosts allowed in a teammate's browser until it stops | forgets it for the session |
| `mcp-tool` | `mcp.call` | the tools someone allowed without review; a read-only tool pinned at allow is nobody's answer and isn't listed | puts the tool back at review |
| `mcp-rule` | `mcp.call` | the [rules](mcp.md#rules-by-argument) that allow or deny some of a tool's calls by their arguments; one that asks, or an allow that rests, isn't listed | removes the rule |
| `credential` | `credential.issue` | the grants for good or for a time, of a teammate or a sandbox | removes the grant |
| `credential-run` | `credential.issue` | the answers that hold until a sandbox stops | forgets it, so the next call asks |
| `teammate-ask` | `teammate.ask` | which teammate may ask which | the next question asks |
| `git-rule` | `git.push`, `git.pr`, `git.merge` | what agents may do on the forges without asking, or not at all ([rules](git-review.md#what-agents-may-do)) | takes the rule away, so the environment's holds, or it asks |

A grant says what it covers (`what`), whether it allows or denies (`effect`), whom it covers
(`scope`, with `teammate` or `sandbox`), how long it holds (`lifetime`: `always`, `session` or
`time`, with `expiresAt`), where it came from (`origin`: `manual`, `approval`, `reviewer` or
`curated`), and where the kind keeps it (`refs`). Rules also have `hits` and `lastHitAt`. Its
`id` is the source and the source's own ID, joined by a colon. The session sources live in
memory, so a restart of Studio ends them, as the stop of the browser or sandbox does.

An integration takes part by having a `GrantSources() []approvals.Source` method; the API
adds the network engine. Settings → Standing answers lists them with Revoke, and so do
`studio answers` and `studio revoke <id>`. Each kind's own page (the Rules tab, a teammate's
browser patterns, an MCP server's tools) still shows and edits its own in full.

Migration 098 gave browser patterns `source` and `expires_at`, MCP tools `policy_source`,
`policy_at` and `policy_until`, and credential grants `expires_at`. An expired answer isn't
read any more; patterns drop theirs on the next write, and a tool whose time is up reads as
at review. Answered again while an answer stands, the longer of the two holds: an hour
doesn't cut an answer for good short, and to shorten one it is revoked.

## Nobody to ask

An environment has one setting for what becomes of a request that nothing has answered: no
standing answer covers it, the security level doesn't allow it, no reviewer decided it
(`environments.unknown`, migration 099). `ask`, the default, holds the action and asks a
person, as described above. `deny` is for an environment nobody watches: the request is
recorded the same way, and the action fails at once instead of being held
(`approvals.Asks`). Every kind that holds an action reads it:

| Kind | With `deny` |
|---|---|
| `network`, `network.request` | the connection or request is refused at once (`policy.ErrNotAsked`), with a body that says so |
| `browser.action`, `browser.credential` | the tool is refused at once |
| `credential.issue` | the credential helper fails at once |
| `mcp.call`, `mcp.connect`, `mcp.scripting` | the agent hears that nobody is asked, with the approval's ID; allowed later, a call still runs as a queued one does, and `studio wait` has its result |
| `chat.permission` | the agent's request is answered with its own "no, this once" (or cancelled when it offers none) and recorded as denied, since an agent would wait for it without end |

`browser.control` keeps its hold: it asks the person who has the browser in hand. Kinds that
hold nothing (a push's review, a proposal, a notice) are as they were.

What the one who asked hears is the same sentence for every kind (`approvals.NotAsked`): what
wasn't allowed ahead, that this environment asks nobody, and that retrying won't help until
the user has allowed it. The recorded requests wait under Needs you and in `studio approvals`
as any others; answering one covers the next try. To allow ahead, make a
[standing answer](#standing-answers): `studio allow <host> --for 1h` makes a rule for a time.

**While a teammate works on its own.** A teammate at [Acts](teammates.md#on-its-own) gets the same
for one computer, in an environment that asks: while every turn that runs there was started
without the user, what would be held is refused at once (`approvals.Alone`) and recorded with
`alone`. As soon as the user is there, by a message or at a terminal, it asks again; an open
[app](design/apps.md) or preview doesn't count, as its tab may be left open. How Studio
tells is in [the design](design/gates-and-grants.md#working-on-its-own). These requests are left
out of Needs you, the counts, the notifications and Lead's day, and hold up no later scheduled run
or check-in; Home has them as one line per teammate, where
they can be allowed for the next time or dismissed. A chat permission refused this way is recorded
as denied, in Activity.

The setting is on Settings → Standing answers ("Requests nothing answers"), `studio unknown
[ask|deny]` and `PUT /api/environments/{env}/unknown`. It isn't in the environment file yet:
that file carries no environment-wide setting, and the manifest will.

## Proposals

A proposal is an agent asking for a change to configuration: `suggest.createRule`,
`suggest.updateRule`, `suggest.deleteRule`, `suggest.setMCPToolPolicy`, `suggest.setMCPToolNote`, `teammate.soul`,
`task.schedule`, `mcp.connect` and `memory.share`
([design](design/gates-and-grants.md#three-classes-in-one-table)). Each keeps its payload, its
decide and its card's body. What they share is one description, which a kind gives with
`integrations.ApprovalKind.Proposed` and the API puts on the approval as `proposed`
(`approvals.ProposedChange`):

| Field | |
|---|---|
| `what` | Network rule, Tool policy, Tool note, Instructions, Schedule, MCP server, Shared memory |
| `verb` | `adds`, `changes` or `removes` |
| `path` | the object in the environment file: `network.rules`, `mcp.servers.<slug>.tools`, `mcp.servers.<slug>.tools.<tool>.note`, `teammates.<name>.instructions`, `teammates.<name>.schedules`, `mcp.servers.<slug>.computers`, `mcp.servers`. Absent for shared memory, which the file doesn't carry |
| `by`, `on` | the teammate and the sandbox it came from |
| `patch` | while it waits: the change as lines of the file in YAML, under the keys of the path. Each line is `key`, `same`, `add`, `del` or `skip` (lines left out of a long object) |
| `stale`, `changedAt` | while it waits: why it can't be applied as it is, and when the object last changed where Studio recorded it |
| `editable`, `again` | while it waits: whether the user can change it before applying, and whether the agent can be asked to propose it again |

A decided proposal keeps `what`, `verb`, `path`, `by` and `on`, for Activity.

**The lines.** `internal/manifest` writes the objects proposals touch (a rule, a schedule, a
tool's policy or note, a server's computers, a teammate's instructions) in the YAML the environment
file will have, and `approvals.Patch` and `PatchText` set the object as it is now against the
object as the proposal leaves it. The lines are always against what is there now, not against
what the agent saw, so a stale proposal shows both. An object of more than 24 lines keeps
three lines around each change. Whole-file export, import and apply come with the manifest;
until then the path names where the object will be, and the JSON file of
`GET /api/environments/{env}/file` is unchanged.

**Stale.** Each kind compares what it was proposed against with what is there now, as its
decide does:

| Kind | Stale when | Allow then |
|---|---|---|
| `suggest.*` | the rules for the host that apply to the computer changed, or the tool's policy or definition (`suggest.Stale`) | 409 |
| `teammate.soul` | the teammate's instructions are no longer the ones in the proposal's `old` (`souls.Moved`) | 409, unless the decision carries the user's edit (`soul`), which saves: the user wrote it with both in view |
| `app.publish` | the app changed, other than its program, or its teammate is gone | 409, and the card says so |
| `task.schedule` | the task's schedule changed, the task is done, or it is gone | 409, and the card closes as `outdated` |
| `mcp.connect`, `memory.share` | never | |

Until this stage a soul proposal saved over instructions the user had changed since.

**Edit first.** `teammate.soul` takes the edited text (`soul`). A suggested rule, added or
changed, takes `options.rule` (`suggest.Options`): its ports, whom it is for (`computer` or
`teammate`), its method, path and note. The host and the action stay the agent's, the settings
page's own check runs on the edited rule, and a stale base refuses the edit as it refuses the
rule. The payload records `edited`, and `studio wait` tells the agent that the rule in Studio
is not the one it suggested.

**Ask again** is a decline with a note Studio writes: why it wasn't applied (the `stale`
sentence) and to propose the change again against what is there now. It reaches the agent as
any decline note does: in the chat for a suggestion, in `studio wait` for the others.

**The card** (`web/src/components/proposal.tsx`): `ProposedChip` on the row, `ProposalPath`
("Adds to `network.rules`"), the kind's own body, and `ProposalFoot`: the stale note, "As a
change to the environment file" with the lines, "Proposed against the file as of 14:02", and
Decline…, Edit first, Apply. On a stale proposal Apply gives way to See both, which opens the
lines (not on new instructions, whose word diff is already against the instructions now), and
Ask *name* again. `mcp.connect` has the path and the lines above its own answers.
`chat.next`, the [next step](teammates.md#on-its-own) an agent proposes with `studio next`, has the
same mark and answers but changes no setting: Apply starts it as a turn of its chat, and a decline
note goes there. It waits beside the suggestions.

Suggestions still wait in their own section without a notification, now headed **Proposed**;
the others wait under Needs you.

## API

- `GET /api/approvals?status=pending`: all environments, for the global stack.
- `GET /api/environments/{env}/approvals`
- `GET /api/environments/{env}/approvals/{id}`: one approval, pending or decided (the pages of
  a git push review and a memory conflict read it).
- `POST /api/environments/{env}/approvals/{id}/decide` with a decision as above. For
  `network`, allow and deny create a rule (`scope`, the options `host` and `ports`, and a
  `lifetime` such as `1h` for a rule that stops matching then), and dismiss only closes the
  request. The rule keeps `note` (at most 500 characters), written under the card's Options as
  "Why?"; without one it gets a note of what was asked, by which sandbox and when, such as
  "Allowed for blub on 22 Oct 2026 (GET pypi.org/simple/requests)". The rules table shows it in
  full on hover, offers Add note on a rule without one, and Activity shows the note of the rule
  a decision made. The lifetime `once` answers only the connections held for the
  request, with no rule (an allow once leaves a held non-GET request other than the one shown to
  ask for itself); the approval then has `once: true`. Git approvals take an optional `note`;
  `browser.action` takes the lifetime `always`, or a time, to allow or deny the action on that
  origin from now on or until then. `teammate.soul` takes the option `soul`, the soul as the user edited it, with allow (at
  most 16 KiB; without it the proposal is saved), and `note` for the agent with deny. `task.schedule`
  takes `note` with deny too.
- `POST /api/environments/{env}/approvals/{id}/revert` undoes a decision of the AI reviewer. Other
  decisions can't be reverted, and a reviewer's decision only once.
- `PUT /api/environments/{env}/unknown` with `{"unknown": "ask" | "deny"}`: see
  [nobody to ask](#nobody-to-ask). The environment list carries the setting.
- `POST /api/environments/{env}/rules` takes `lifetime` (`always`, or a time such as `1h`) in
  place of `expiresAt`: Studio counts the time, as for a decision.
- `GET /api/environments/{env}/grants`: the [standing answers](#standing-answers), optionally
  only those of a `kind` or a `source`.
- `DELETE /api/environments/{env}/grants?id=…` revokes one. The ID is a query parameter since
  a source's own ID can contain a slash, as an MCP tool's name can. From a paired device this
  takes a passkey check.

## Decided without asking

A network request that a security level or the curated list allowed, and the AI reviewer's
decisions, are decided approvals too, so Settings → Activity lists them. The `network.decided`
field of the payload says how: `open`, `curated` or `reviewer`. `network.reason` holds the curated entry's name or
the reviewer's reason. A reviewer's allow or deny has the `ruleId` of the rule it made. Revert deletes
that rule, sets `reverted`, and asks about the request from then on (see
[network](network.md#ai-reviewer-assisted)).

## Network approval cards

The card offers the host pattern (the name itself, or its registrable domain as a wildcard)
and the scope of the rule. Without an owner the scopes are the environment and the one
sandbox. For a sandbox a teammate owns, the card also offers the teammate's sandboxes, and
starts with the scope the teammate sets (`approvalScope`, [teammates](teammates.md)). The
response's `teammate` field carries the owner and that scope; the user can still pick another.
The scopes are listed narrowest first and worded as rules word who they cover ("Only
shop-v7u7lp", "Ada's computers", "Every computer in Default"; `scopeChoice` in
`components/approval-decision.tsx`).

A card for port 22 of a forge's host (`github.com`, `gitlab.com`, `codeberg.org`,
`bitbucket.org`, or the host of a forge in Studio) is git over SSH. It says so and points to
the repository's `https://` URL, which goes through Studio's git remote with the forge's token;
without a forge for the host it offers **Add forge for <host>**.

The pattern level is remembered per teammate: `exact` (the host itself) or `wildcard` (its
registrable domain), whichever the last allow or deny of one of its sandboxes used. Its next
card preselects that level (`teammate.patternLevel`). Other patterns, such as `*.org`, don't
change it.

## Realtime and UI

- `internal/events` publishes change notices as SSE at `/api/events`, with topics such as
  `approvals`, `rules`, `secrets`, `builds`, `teammates`, `chats` and `tasks`. Events say what
  changed; clients refetch. Slow subscribers are disconnected. The web UI gets them over its
  tab's socket, `/api/live` ([API](api.md#http-api)), with the chats it shows.
- Every place lists pending approvals as the same rows (`NeedsYouList` in
  `web/src/components/needs-you.tsx`): Home, a teammate's home, Network and the top bar. A
  folded row answers without more choices: Deny and Allow for a network request (as the opened
  row would decide untouched, `initialDecisionBody`; the arrow beside Allow overrides its
  lifetime, scope or reach), Allow all for a group (each host's own initial decision,
  `decideEach`), Deny and Allow once for an agent's permission ask, Review for git and memory
  conflicts, and the kind's own word for the browser's questions and shares. Anything else
  opens the row in place, which shows the old card's body (`ApprovalBody`,
  `NetworkGroupBody`) with every choice.
- The top bar's approvals button (`ApprovalsButton` in
  `web/src/components/approval-stack.tsx`) shows on every page and at every width, for every
  environment, with the environment's name on rows from other environments. Every place that
  shows an approval itself claims its ID while it is on screen (`useClaimApprovals` in
  `web/src/lib/approval-claims.ts`): Home, a teammate's home and conversation, a chat's
  permission card and the browser window's questions. Lead's day only counts them and links
  to Home, so it claims none. The list leaves claimed IDs out, so a request shows in one
  place; when every pending approval is claimed, the button is only a count. Nothing floats
  over a composer or the terminal's keys ([UI style](design/ui-style.md)). `ApprovalNotices`,
  mounted once by the root route, sends the notifications, puts the pending count into the
  page title and records arrivals (`web/src/lib/approval-arrivals.ts`): one that comes after
  the first load flashes the count, and its row slides into Home's list.
- A network approval's Options have two rows: who the decision covers and for how long. For a
  browser request, Who is "<teammate>'s browser", "All browsers" or "Browsers and computers"
  (only the last leaves out `browserOnly`), and For is "Always", "1 hour", "This session" or
  "Once". "This session" makes no rule (`allow_site` for a navigation, `allow_session` with the
  card's host pattern otherwise; see [network](network.md#hold-and-ask)) and so turns Who off.
  For a sandbox's connection, Who is the scope and Any port, and For has no session. The
  Allow and Deny buttons name the lifetime, such as "Allow for 1 hour"
  (`decisionLabel` in `web/src/components/approval-decision.tsx`).
- A browser request's approval also offers its method and first directory, such as "GET
  /repos/*". The decision then carries `method` and `pathPrefix`, and the rule covers only
  those requests ([network](network.md#request-rules)).
- Allowing a browser navigation, with or without a rule, also approves its site for the
  browser session, so the page's own requests don't each ask.
- An API error shows its validation details: a body the server rejects names the field, and
  an unexpected property suggests restarting a Studio older than the page (`errorMessage` in
  `web/src/lib/api/client.ts`).
- A network scan, many addresses or ports from one computer within seconds, is one row with
  Each, Allow range… (or Allow ports…) and Ignore all as the first choice; its pending approvals
  carry `scan` (`policy.ScanView`), and `options.range` on any of them makes one rule for the
  whole scan ([network](network.md#scans), `web/src/components/approval-scan.tsx`).
- Network requests from one sandbox that arrive within 3 seconds of each other are one card,
  "<sandbox> wants N hosts", with the hosts listed, Allow all, Deny all, and Review
  individually (which turns them into the per-host cards). A browser's requests group by the
  page they belong to instead: one sandbox's pending requests to one top-level site are one
  card, "<site> wants N hosts"; a navigation keeps its own card. The pill counts requests, not
  cards. Allow all and Deny all decide each host with a rule of its own, with the scope
  chosen under Options. The grouping is client-side (`web/src/lib/approval-groups.ts`), so
  the API has no group. The server records arrival to the second, so the window is
  approximate.
- New approvals raise a browser notification (Notification API) once the user allows it,
  whenever Studio's window is not in front, even while its tab is in view behind another app.
  Home asks once (dismissable), and Settings → Notifications has the button for later. The pending
  approvals keep polling in a background tab, and the tab's socket stays open there and opens
  again by itself after Studio restarts. A tab stops following its chats while it is hidden, and
  follows them again from their last revs when it is back.
- A sandbox's held connections gather into one notification, "<sandbox> is waiting on a
  connection", over 3 seconds, and one held again after it gave up notifies again. Settings →
  General turns these off for the browser. In the app, a notification that names all its hosts
  (3 at most) has Allow all, which makes a rule for that sandbox and for those hosts only: nobody
  saw Options, and what arrives after it asks as usual. The browser's Notification API has no
  buttons without a service worker, so there a click only brings the window to the front.
- The terminal UI ([terminal UI](tui.md)) lists the same approvals on its Home, one row each,
  and decides them through the same endpoint, with the same choices; keeping both facts of a
  memory conflict, or editing one, opens in the browser. It reviews git pushes and pull
  requests in its pager, with their commits and diff, and decides them there or from their
  row, where `y` asks once more because the diff wasn't read. A request a thread waits on is
  also a card in the thread, above its composer, and the computer's Terminal tab shows one as a
  banner over the terminal.
- Each kind has its own card: host and attempts with rule scope and pattern, commits and
  diff, browser action with its URL and an "always on this origin" choice, memory facts
  side by side, chat permission options. Every card names its kind in a chip and marks the
  kind's area with a colored left edge ([UI style](design/ui-style.md#primitives)).
