# Agents' own schedules, background work, readable reviews and suggestions (plan)

Status: plan, nothing built (2026-12-08). The small items of the same feedback round are being
fixed directly; this covers the larger ones, each as one general mechanism rather than a fix
per server, harness or page.

| # | Feedback | Section |
|---|----------|---------|
| 1 | Agents should be able to register recurring and long-running tasks | [Schedules agents propose](#1-schedules-agents-propose) |
| 2 | Show the long-running tasks agents start in their harness | [Background work in view](#2-background-work-in-view) |
| 3 | A nicer review of MCP call parameters; UI per tool kind; prefill with the user | [Readable MCP calls](#3-readable-mcp-calls) |
| 4 | Configuration changes through the agent, marked as suggestions; links into Studio | [Suggestions and links](#4-suggestions-and-links) |
| 5 | The Teammate desk is hard to read with a card per thread | [The desk as one list](#5-the-desk-as-one-list) |
| 6 | Expand the unchanged lines in a diff | [Unchanged lines](#6-unchanged-lines-in-diffs) |
| 7 | What's left for dots | [Dots, what's left](#7-dots-whats-left) |

## 1. Schedules agents propose

**What exists.** A task on a teammate's list can get a schedule from the user: once at a time,
on some weekdays at a time, or every few hours in a window. Each run works in a chat of its own
([scheduled-tasks.md](scheduled-tasks.md)). An agent can add tasks (`task_create`), but not
schedule them. Since v0.37.0 an agent can start `studio mcp watch`, which polls a read tool and
messages the chat when the answer changes. `studio wait` waits on checks and comments within a
turn.

**Proposal.** One schedule model, which agents can propose and the user approves:

- `task_create` and a new `task_schedule` take the same schedule the user sets today, plus an
  end (a date, or a number of runs) and "only tell me when something changed" (the run's chat
  is archived without a notification when the agent reports no news).
- A one-off **wake-up** of the same chat: "come back to this at 15:00" (`studio wake --at 15:00
  "check the CI run"`). It is a schedule with one run that continues the chat instead of
  starting a new one.
- A proposed schedule waits on a card ("Atlas wants to run *Check the nightly CI* every weekday
  at 09:00 until 2027-01-31"), once per task. Approving it is the same as setting it by hand.
- A budget per teammate caps what can be pending or active: 10 schedules and 24 runs a day by
  default. A per-teammate switch, **Schedule without asking**, lets proposals within the budget
  start at once; they still show on the card list, marked "set by Atlas", with Pause and Delete.
- Runs reuse task runs: the same chat-of-its-own, the waiting when the teammate is busy, the
  missed-run log and Run now.

**Long-running work** that isn't a schedule is covered by section 2 (work an agent starts in its
harness) and by watches (waiting on an outside service). A third kind, a **service** that
outlives the agent (a dev server, a queue worker), would be a process Studio starts in the
computer and keeps running, with logs, Restart and Stop on the computer page, like companions
in a broker. It's listed for completeness; I'd build it only if you miss it after 1 and 2.

**Effort:** medium. Store and runs exist; new are the proposal card, the budget, wake-ups that
continue a chat, the end conditions and the tools.

## 2. Background work in view

**What exists.** Claude Code reports the commands and sub-agents it runs in the background
(`background_tasks_changed`: an id, a type, a description). Studio keeps the agent running while
any of them runs, so they aren't cut off, but shows them nowhere. Other harnesses don't report
theirs through ACP yet.

**Proposal.**

- Studio keeps a chat's background tasks as a list: description, kind (command, agent, watch),
  started at, and when it ended and how. Each harness adapter fills it: Claude Code from
  `background_tasks_changed`; Codex and OpenCode from their own events where they have them
  (to be checked per harness), and Studio's own watches.
- **In the chat:** a strip above the composer, "2 running in the background", that opens the
  list. A task that ends leaves a small line in the chat ("`npm run dev` ended, exit 1").
- **On the desk and Home:** a thread with background work shows it in its row (a small badge),
  so "idle" no longer hides a running server.
- **On the computer:** the computer's Details list all background tasks of all its chats.
- **Stop** where the harness can stop one (Claude Code has a control request for it); otherwise
  only the chat's Stop, which ends the agent and with it its tasks.

**Effort:** small to medium; the data already reaches Studio for Claude Code.

## 3. Readable MCP calls

**What exists.** A call waiting on review shows the tool's name and its arguments as JSON. The
chat shows Claude's MCP calls as a generic tool and `studio mcp` as a command. A readable
argument list (key, value, nested lists, a Raw toggle) is being built now for the chat and the
review card; the stages below build on it.

**Stage A, forms from the schema.** Every tool comes with a JSON Schema of its input, which
Studio already stores (`mcp_tools.def`). From it Studio renders a form: a field per property
with its title and description, enums as choices, booleans as switches, dates, long text as a
text area, arrays as lists, objects as groups. A review card shows the call as that form, read
only, with **Edit**: the user can change values before allowing it ("Allow with changes"), and
the agent sees what changed in the result. No model is involved.

**Stage B, a view per tool.** A form still shows `chat_jid` and `reply_to_message_id`. A view
says what the call does in a sentence, with the values in it: "Send a WhatsApp message to
**Sam** (+1 555 0100): *See you at 6*". Studio has the environment's utility model write a view
once per tool definition, as declarative data, never as HTML or code:

- a sentence template with placeholders, labels for fields, which fields matter and which are
  technical, and formats (phone number, email, date, Markdown, a person).
- checked against a strict schema, rendered by Studio's own components. Every argument the
  sentence doesn't show is listed under "Other details", never hidden, so a view can't make a
  call look harmless. Raw stays one click away.
- written again when the tool's definition changes (its hash), and editable or resettable by
  the user. Tools of the same server share a style.

A view per call (written fresh for every review) would be slower, cost a model call per review,
and could differ between two calls of the same tool, so I'd not do that.

**Stage C, filling in a call together.** An agent can draft a call instead of making it:
`studio mcp jira create_issue --draft --args '{...}'`, or the same from its MCP client through
the gateway. The chat shows the form, prefilled and marked "Atlas's draft". The user fills in
or corrects fields and presses **Send** (the call runs, the result goes to the agent), or tells
the agent what to change. This suits calls where the user knows things the agent doesn't, and
non-technical users who'd rather fill in a form than read JSON.

**Effort:** A small to medium, B medium, C medium.

## 4. Suggestions and links

**Links into Studio.** Agents may write `studio:` links, such as
`[the rule for github.com](studio:network?q=github.com)` or `[Atlas's settings](studio:teammate/atlas/settings)`.
Studio's Markdown resolves them against a fixed list of places (network, MCP servers and their
tools, secrets by name, a computer and its tabs, a teammate and its tabs, settings sections, a
review) in the current environment, and renders anything else as plain text. Agents learn the
list from `studio links`. No outside addresses, no actions in a link: a link only opens a page.

**Suggested changes.** One mechanism for every change an agent may suggest:

- `studio suggest <kind> ...` (and an MCP tool of the same shape) records a suggestion: its
  kind, the change, the agent's reason, the chat it came from.
- Kinds are existing operations, added one by one: a network rule (add, change, delete), giving
  this computer an MCP server, an MCP tool's policy, a teammate's model or harness, a schedule
  (section 1). Asking for a secret and editing a soul already work this way and would move onto
  it.
- The card shows the change as before and after, marked as a suggestion (its own outline and the
  word **Suggested**), with the agent's reason. **Apply** runs the same API call as the settings
  page, with the user's session, so every existing check, tier and passkey step applies.
  **Decline** can carry a reason back to the agent.
- The settings page shows pending suggestions in place, too: a suggested rule appears in the
  Network list, marked, with Apply and Decline.
- Never: secret values, remote access, host folders and logins, commit signing, Studio's own
  updates. A suggestion is never applied without the user, whatever the agent's rules.

**Effort:** medium for the mechanism and the first kinds; small per kind after that.

## 5. The desk as one list

**Today** the desk without a thread open is a timeline where each thread is a card with its last
message, its state and what waits in it, between day dividers and smaller events. With many
threads the cards' borders, previews and spacing make it hard to scan. Three directions,
mocked up for you to pick from:

- **A, an inbox.** One row per thread: state dot, title, one line of the last message, time,
  unread mark. Grouped as *Needs you*, *Working*, *Earlier*. Approvals stay at the top as now.
- **B, a running log.** No cards: one column of lines in time order, like a chat channel, each
  line naming its thread. Good for following what happened; worse for finding a thread.
- **C, two panes.** The list of A on the left, the selected thread's summary and last turns on
  the right, without opening it.

My recommendation is A, with B's lines as the expanded view of a row.

## 6. Unchanged lines in diffs

The diff library can expand the lines between hunks when it has both versions of the file. Studio
sends only the patch today. Needed: an endpoint for a file at a revision (`git show <rev>:<path>`
in the computer, size-capped), the diff's loader asking for both sides on the first expansion,
and "Show 20 more lines" and "Show all" between hunks. Effort: small to medium; it waits for the
scroll-flicker fix in the same component.

## 7. Dots, what's left

Built: MCP scripting and watches (the first piece of stage 1), remote access with passkeys, the
phone. Left, from [dots-comparison.md](dots-comparison.md):

- **Stage 1, a primary agent within your rules:** rules in plain words with four outcomes, one
  reviewer for browser actions, MCP calls, messages and pushes, Lead dispatching within the
  rules, and wake-ups and event triggers. Section 1 above is its wake-up half; section 4's
  suggestions give the reviewer a place to send what it won't allow.
- **Stage 2:** read-only research runs.
- **Stage 3:** a laptop as a second computer.
- **Stage 4:** notifications while no page is open, a messaging channel, voice, always on.

Its open decisions are unchanged: which stages, notifications and channels, and the reviewer's
model and cost.

## Decisions for you

1. **Agents' schedules:** approval per schedule with a per-teammate "Schedule without asking"
   switch and a budget (recommended), or always without asking within the budget?
2. **Services in computers** (section 1): build now, or wait until you miss them (recommended)?
3. **Views per tool** (section 3, stage B): the utility model writes one per tool definition, a
   small paid call each time a tool is new or changed. OK, or forms from the schema only?
4. **First suggestion kinds** (section 4): network rules, MCP assignment and schedules first
   (recommended)?
5. **The desk:** A, B or C from the mockups?
6. **Order:** 2 and 3A first (small, visible), then 1 and 4, then 3B and 3C (recommended).
