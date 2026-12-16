# Chat mode (design)

Status: implemented and covered by local tests with fakes: the backend (ACP streams,
persisted turns, SSE, permissions and form answers), the chat UI (stage 3 and the UI half
of stage 4), the terminal handover and replay reconciliation (stage 5), turn snapshots with
undo, the changed files and the read-only file browser (stage 6), the embedded preview
(stage 7), and the stored Chat/Terminal choice. The chat view's side panel has the Changes,
Files and Preview tabs, and finished turns show "Changed N files" and Undo. Not built: the
"Preview ready" marker for a new port (the panel just shows the first listening port) and
"Attach to message" in the Files tab. Nothing has run in a VM or against a real LLM, so this
is not release-ready. Researched 2026-10-11.
Versions marked "verify" have not been run in a VM.

Chat mode puts each agent session in a chat view for people who don't use terminals. The
same harnesses run in the same sandboxes. Studio drives them headless over the Agent Client
Protocol (ACP) instead of showing their TUI in tmux. There's one protocol for all three
harnesses, and the TUI is one click away for every chat.

Decisions taken before this doc:

- **One protocol.** ACP: JSON-RPC 2.0 over stdio.
- **Studio's UI.** It's built from shadcn's chat components (June 2026: MessageScroller,
  Message, Bubble, Attachment, Marker), not AI Elements.
- **No view to choose.** A sandbox opens its latest chat, and every session can also open
  in the terminal. An earlier work mode setting (Chat or Terminal) was removed.
- **Permissions.** A permission request becomes a Studio approval.
- **No client capabilities.** The client advertises no `fs` or `terminal` capabilities. The
  agent works on the sandbox filesystem itself, and Studio never proxies its files or
  secrets.
- **Secrets.** They never enter sandboxes.

## 1. ACP status (verified 2026-10-11)

**The protocol.**

- Protocol version **1** is stable. On 2026-10-09 the schema reached `schema-v1.25.0` and
  the Rust library `v1.11.0`, and the TypeScript SDK `@agentclientprotocol/sdk` reached
  1.8.0.
- v2 is in alpha (`schema-v2.0.0-alpha.8`), so Studio speaks v1 only.
- Methods Studio uses:
  - Calls to the agent: `initialize`, `session/new`, `session/load`, `session/resume`,
    `session/prompt`, `session/close`.
  - Notifications to the agent: `session/cancel`.
  - Calls from the agent: `session/request_permission` and `elicitation/create`.
  - Updates from the agent: the `session/update` notification.
- Session update kinds:
  - Content: `user_message_chunk`, `agent_message_chunk`, `agent_thought_chunk`.
  - Tools and plans: `tool_call`, `tool_call_update`, `plan`.
  - Session state: `available_commands_update`, `current_mode_update`,
    `config_option_update`, `session_info_update`, `usage_update`.
  - Messages and compaction: `notice`, `compaction_update`, `compaction_summary_chunk`.
- Values Studio relies on:
  - Stop reasons: `end_turn`, `max_tokens`, `max_turn_requests`, `refusal`, `cancelled`.
  - Permission option kinds: `allow_once`, `allow_always`, `reject_once`, `reject_always`.
  - Permission outcomes: `selected` or `cancelled`.
  - Plan entries: `pending`, `in_progress` or `completed`, with a `high`, `medium` or `low`
    priority.

**What each harness supports.** All three advertise `loadSession` plus session `resume`,
`list`, `close` and `fork`, accept images and embedded context, and take MCP servers over
stdio and HTTP.

| Harness | ACP agent | Pin | Released |
|---|---|---|---|
| OpenCode | native `opencode acp` (since 0.15.9, 2025-10-20) | `opencode-ai@1.18.35` (already pinned) | 2026-10-06 |
| Claude Code | `@agentclientprotocol/claude-agent-acp` | **0.87.0** | 2026-10-07 |
| Codex | `@agentclientprotocol/codex-acp` | **2.1.1** | 2026-10-01 |

These pins all follow the "older than one day" rule. Newer versions exist but were too new
on 2026-10-11:

- claude-agent-acp: 0.88.0 (2026-10-08) and 0.89.x (2026-10-09 and 10).
- codex-acp: 2.2.x (2026-10-10).

On 2026-11-25 Claude Code moved to 2.1.325 (the stable tag; the API refuses Fable 5.2 to
anything older than 2.1.290) and claude-agent-acp to 0.107.3, whose Agent SDK 0.3.325 is built
for it, installed with `--before=2026-11-17`. That version serves ACP v2 to clients that ask
for it and v1 to the others, Studio among them; steering, `-32002` and `/compact` are as below.
Its idle compaction (54 minutes after a turn) never fires here: Studio stops an idle agent
after 30.

**Claude Code:**

- **The package was renamed twice.**
  - `@zed-industries/claude-code-acp` ended at 0.16.2 (2026-02).
  - `@zed-industries/claude-agent-acp` ended at 0.23.1 (2026-03).
  - It's now `@agentclientprotocol/claude-agent-acp`.
- **How it runs.**
  - It's built on the Claude Agent SDK and runs the Claude Code binary.
  - 0.87.0 depends on `@anthropic-ai/claude-agent-sdk@0.3.287`, which is built for Claude
    Code **2.1.287**, exactly our TUI pin. That's why we pin 0.87.0, not 0.88.0, whose SDK
    is built for 2.1.293.
  - Install it with `--omit=optional` and set `CLAUDE_CODE_EXECUTABLE=/usr/local/bin/claude`.
    That skips the SDK's 241 MiB per-architecture copy of the binary, and chat and TUI run
    the same binary.
- **Settings and permissions.**
  - It reads the user settings (`settingSources: user, project, local`), so Studio's
    `~/.claude/settings.json` applies. That covers the model, `bypassPermissions` and the
    memory hooks.
  - The Studio MCP server, which the TUI gets via `--mcp-config`, is passed in
    `session/new.mcpServers` instead.
  - Bypass mode is refused for root, which doesn't matter here: the agent user is UID 1000.
- **Login: API keys only.**
  - Auth is whatever the Claude Code binary has. `ANTHROPIC_API_KEY` set to the
    placeholder works exactly as in the TUI.
  - Anthropic's Agent SDK terms say: "Unless previously approved, Anthropic does not allow
    third party developers to offer claude.ai login or rate limits for their products,
    including agents built on the Claude Agent SDK."
  - So chat mode supports **API-key Claude providers only**. `claude_subscription` teammates
    stay terminal-only, which also keeps S8 out of chat's critical path.
  - Superseded: a Claude subscription's chats run `studio-agent claude-acp`, which runs
    `claude -p` itself, and API-key chats keep `claude-agent-acp`. See
    [harnesses](../harnesses.md#claude-subscription-chats).
  - The UI calls this agent "Claude" or "Claude Agent", never "Claude Code", per the same
    page's branding rules.

**Codex:**

- **The package moved.** `@zed-industries/codex-acp` was a Rust binary with
  per-architecture npm packages. It's deprecated, its repo is archived, and its last
  version was 0.16.0 (2026-06).
- **What it is now.**
  - `@agentclientprotocol/codex-acp` 2.x (since 2026-09-28) is a **Node package with no
    per-architecture binaries**. The release assets are empty, and the bun-compiled
    binaries are a local build target only.
  - It starts `codex app-server` and translates. ACP session IDs are Codex thread IDs.
- **Install.**
  - It depends on `@openai/codex@^0.159.1`.
  - Install it with `--omit=optional` and set `CODEX_PATH=/usr/local/bin/codex`. That uses
    the pinned 0.162.1 (released 2026-10-09) and skips a second 431 MiB Codex binary.
- **Environment.**
  - `NO_BROWSER=1` hides ChatGPT browser login.
  - `INITIAL_AGENT_MODE=agent-full-access` matches the TUI's `approval_policy = "never"`.
  - `MODEL_PROVIDER=studio` is set for OpenAI-compatible providers.
  - Auth uses `OPENAI_API_KEY`, set to the placeholder.

**No fallback is needed.** codex-acp 2.x already *is* the app-server bridge. If it lags
behind Codex, the fallback is to speak `codex app-server`'s JSON-RPC directly behind the
same Go interface. That would be a second protocol, so we don't build it unless forced.

**OpenCode:**

- **What works.** `opencode acp` works as in the TUI (docs updated 2026-10-10):
  - `session/load` replays saved messages; `resume` and `fork` don't.
  - The `cwd` must be the session's own directory.
  - Only one prompt runs per session at a time.
  - Questions are sent as `elicitation/create` forms when the client supports
    `elicitation.form`. Otherwise they're cancelled and the model continues. OpenCode 2
    writes the options as `oneOf` (one) and `items.anyOf` (several) of `{const, title,
    description}`, with an optional `<key> (other)` text field, and offers the tool to ACP
    clients without `OPENCODE_ENABLE_QUESTION_TOOL`, which 1.x needed (checked against
    2.4.5's source, 2026-12-11). Studio's validator accepts that form
    (`chat.validateQuestionSchema`); one it refuses leaves an error marker in the chat.
- **What doesn't.** `/undo` and `/redo` are unsupported over ACP, which doesn't matter:
  Studio has its own undo (section 5).

**Installing the adapters.** One extra `RUN` in `images/base/Dockerfile` adds them as
exact versions:

```dockerfile
ARG CLAUDE_AGENT_ACP_VERSION=0.87.0
ARG CODEX_ACP_VERSION=2.1.1
RUN npm install -g --no-fund --no-audit --no-update-notifier --omit=optional \
        --before=2026-10-08T00:00:00Z \
        "@agentclientprotocol/claude-agent-acp@${CLAUDE_AGENT_ACP_VERSION}" \
        "@agentclientprotocol/codex-acp@${CODEX_ACP_VERSION}" \
    && npm cache clean --force && rm -rf /root/.npm
```

`--before` makes their caret-range dependencies resolve the same way on every build. The
first-party binaries come from the existing pins.

**Studio's client.**

- **Its own package.** The Go client is our own package `internal/acp`, like the
  hand-rolled MCP server in `internal/agentcall/mcp.go`.
- **Why not `coder/acp-go-sdk`.** It's the only Go SDK, and it was last released at v0.13.5
  on 2026-06-02. Schema v1 has moved on since then.
- **Unknown fields.** The client ignores update kinds and `_meta` it doesn't know.

## 2. Mapping ACP to Studio and the UI

**One agent turn.** A chat is one ACP session. A turn is one `session/prompt`, from the
request to its `stopReason`. Updates are folded into **items**. An item is one row per
visible thing, updated in place, not one row per chunk.

| ACP | Studio item (`kind`) | UI |
|---|---|---|
| prompt we sent (plus attachments) | `user` | `Message` with `Bubble` (right), `Attachment` |
| `agent_message_chunk` | `agent`: text appended until another item starts | `Message` with `Bubble` (left), markdown |
| `agent_thought_chunk` | `thought`: appended | `Collapsible` "Thinking…" with the `shimmer` utility while live |
| `tool_call` / `tool_call_update` | `tool`, keyed by `toolCallId`; status `pending`, `in_progress`, `completed` or `failed`; content `content`, `diff` or `terminal` merged | `Card` with a kind icon (read, edit, execute, …), title and status `Badge`, collapsible body: diff, output, locations |
| `plan` | `plan`: one per turn, replaced whole | `Card` checklist (`Checkbox`, read-only), pinned above the composer while the turn runs |
| `session/request_permission` | `permission` item and a `chat.permission` approval | inline `Card` with the approval buttons; also in the approval stack and notifications |
| `elicitation/create` (form) | `question` | inline questionnaire `Card` (shadcn Questionnaire) |
| `usage_update` | on the turn: tokens and cost | turn footer, muted |
| `session_info_update` (title) | `chats.title` | chat list and header |
| `notice`, `compaction_*`, stop reasons other than `end_turn` | `marker` | `Marker` ("Context compacted", "Stopped", "Hit the token limit") |
| `available_commands_update`, `config_option_update`, `current_mode_update` | not stored | not shown. The model picker lists the teammate's models rather than the agent's options, and sets one with `session/set_config_option` ([harnesses](../harnesses.md#switching-a-chats-model)) |

**Sending prompts.**

- Content is text, plus `image` blocks for pasted images.
- Other attachments are sent as embedded `resource` blocks (text, or a base64 blob) with a
  `file:///attachments/<name>` URI, which needs the agent's `embeddedContext` prompt
  capability. Nothing is written into the workspace, so undo and the Changes panel never
  see them. At most 10 MiB per prompt.
- Mentions: `@path` in the text, `@path:20-28` for lines, with `mentions[]` in the body
  naming each file. Each becomes a `resource_link` to `file:///workspace/<path>` (with
  `?start=20&end=28#L20-L28`: OpenCode reads the lines from the query, editors from the
  fragment), which every ACP agent takes, so the agent reads the file itself as it is
  now; the Claude subscription shim names it in a text block. The user item keeps the
  mentions, and the bubble shows them as links to Files. The composer's picker lists
  `GET /sandboxes/{id}/files/index`: the guest's `files` stream with op `index`, which runs
  `git ls-files --cached --others --exclude-standard` in each repository and walks other
  folders past `node_modules` and the like, at most 20,000 paths, with `git status` for the
  changed ones. It ranks them (`rank` in `web/src/lib/mentions.ts`, also ⌘K's `/` and Files'
  Go to) as names that start with the query, names and then paths that contain it, then
  names and then paths with its letters in order ("chkcoup" for checkout/coupon.ts), the
  fuzzy ones only while the others leave room, so a vague query on a big index stays quick.
- Only one turn runs per chat. A prompt sent while it runs goes into it where the agent
  takes messages mid-turn (`queuePrompt`, `chat.Service.Steer`), and shows in the turn as a
  user item after what the agent wrote until then; undoing the turn undoes it too. ACP v1
  has no way into a running turn, so this rests on what each adapter does:
  - Claude's and Codex's adapters advertise the `_session/steering` extension in the
    initialize response (`_meta.steering.supported`). Studio sends it with
    `_meta.steering.idleBehavior: promptRequired`. Claude puts the message into the
    running turn at once, interrupting the model's generation or moving a running tool to
    the background, and with a question or approval open, once that is answered; Codex
    uses its app server's `turn/steer`, between steps. The turn's `session/prompt` is
    answered once the agent answered the steered message too. The agent's updates wait
    while the request is on its way, 30 s at most, so what it writes after taking the
    message comes after it.
  - With no turn running in the agent, which happens when its turn ended before Studio
    heard so, Claude answers `promptRequired` and the prompt waits in the queue below, to
    go as the next turn. Codex ignores `idleBehavior`: it starts a turn of its own and
    answers `startedNewTurn`, and ACP says nothing when that turn ends. The chat's turn then
    goes on until the agent has sent nothing for 30 s with no tool call or question open
    (6 s once stopped).
  - OpenCode doesn't advertise the extension, but its session loop reads the session's
    messages again at every step and ends only once the last user message is answered. A
    second `session/prompt` sent while a turn runs joins the running loop at its next step,
    and both prompts are answered when it is done (`harness.PromptJoiner`). Studio sends it
    as soon as the message comes; the turn ends once every prompt is answered, with the
    first stop other than `end_turn`, if any.
  - The Claude subscription shim (`studio-agent claude-acp`) advertises `_session/steering`
    since 2026-11-25 and writes the message to Claude Code's stdin at priority `now` (`later`
    while a permission request is open), as the Agent SDK does; the turn ends at the result
    that names every steered message's uuid (docs/harnesses.md).
  - Work an agent starts on its own, with no message, has a turn of its own once the agent
    reports it as an async task of the turn type (`async_task_spawned`), as the Claude
    subscription shim does for the follow-up Claude Code runs when a backgrounded command
    finishes (`chat.live.claim`). The turn waits for the running one to end, has no user
    item and no snapshot, and ends with the task's `async_task_state_update`: `completed`,
    `failed` (an error marker with the agent's summary) or `stopped` (Stop works on it).
    A message sent meanwhile waits in the queue. Other updates that come while no turn runs
    are still dropped.

  Otherwise, and with `after` (Alt+Enter in the composer), the prompt waits in the chat's
  queue (`chat.Service.Enqueue`): when the turn ends, however it ends (Stop included), the
  next waiting prompt starts the next turn, one turn each, in order. A stopped turn takes no
  more messages; they wait. The queue lives in memory, per chat: prompts still waiting when
  Studio stops, or when the chat goes to the terminal, are dropped. The chat's stream sends
  it whole as a `queue` event whenever it changes, and `getChat` has it as `queued`;
  `unqueuePrompt` takes one off. The composer shows the waiting prompts above the box: Edit
  takes one back into the draft, Remove drops it, and **Send now** (`steerQueuedPrompt`,
  `chat.Service.SteerQueued`) puts one into the running turn after all. Where the turn can't take
  it, it keeps its place; a scheduled run and a command such as `/compact` always go as turns of
  their own. A job's news waits here too, marked as the job's, and can't be edited.

**Cancelling.** Stop sends `session/cancel`. Studio settles every open `chat.permission`
approval of the chat as dismissed and answers its requests with `outcome: cancelled`. The
turn ends with `stopReason: cancelled`, and a "Stopped" `Marker` closes it. If the agent
hasn't answered within 10 s, Studio closes the ACP stream (killing the process) and marks
the turn `interrupted`.

**Background work.** Stop does nothing without a running turn, so an idle agent whose
harness runs background tasks can't be stopped with it. **End background work** above the
composer shuts it down then, ending the tasks; the agent's jobs run on
([agent-cli.md](../agent-cli.md#jobs)). A job's end, and a harness task's that ends between
turns, is a `marker` of the `job` kind on the chat's last turn, with what ended and how; a
job's news is a user item with `job` set (who sent it), as a watch's is.

**Resuming and reconnecting.**

- **When the ACP process starts.** It starts on demand: when the chat page opens or a
  prompt is sent.
- **Within a process:** `session/resume` (no replay) when the agent advertises it, which all
  three do.
- **After Studio restarts or the process dies:** the next prompt starts a new process and
  calls `session/resume`. A turn that was running is marked `interrupted`, with a marker.
- **`session/load` only for reconciling**, after the session was used in the terminal
  (section 4). Studio matches the replay's turns to its own in order, by their prompts.
  A message added to a running turn (steered in, or a prompt OpenCode joined) is a user
  message of its own in the replay: it belongs to its turn there too, unless that replay
  message is rather the next turn's prompt, which a short steer such as "ok" can look like.
  Matched turns keep the chat's own items, which also hold what the replay lacks
  (permissions, questions, markers). Every replay turn from the first unmatched one on is
  added with `origin = terminal`. Chat turns the replay no longer has (the TUI ran
  `/clear`, `/compact` or a rewind) stay, but lose undo. An agent without `session/load`
  gets a "Continued in the terminal" marker instead.

**Permission requests become approvals.**

- **Approval kind `chat.permission`.**
  - Its payload: chat ID and title, sandbox and teammate name, the tool call's title, kind
    and locations, a diff summary (paths and line counts, never file bodies), and the
    offered options (`optionId`, `name`, `kind`).
  - It also carries what the call would run, as `input` (`permissionInput`): its command
    when the raw input names one (a string, or argv joined by spaces), else the input as
    compact JSON, which a call with diffs leaves out. It's clipped to 4 KB, with
    `inputClipped` set. The title is the model's own words (Claude's Bash puts its
    description first), so both cards show the command in a wrapping code block, and an
    `execute` call without one says the agent didn't say. The chat's permission item keeps
    the same two fields; Studio keeps no raw input.
  - `approvalView` decodes it into `ApprovalView.ChatPermission`, and `approval-kinds.ts`
    gets `"chat.permission"`:
    - Title: "Agent permission".
    - Summary: the tool call's title.
    - Icon: `ChatCircleDotsIcon`.
    - Page: `/e/$env/chats`.
- **How the user's decision maps to an option.**

  | Decision | Remember off | Remember on |
  |---|---|---|
  | Allow | `allow_once` | `allow_always` |
  | Deny | `reject_once` | `reject_always` |
  | Dismiss | `cancelled` | `cancelled` |

  A remembered decision may fall back to its one-time option. A one-time decision never
  becomes persistent: if the agent offers no matching option, Studio refuses the decision
  and keeps the request pending. Unknown option kinds are rejected, and Ignore always
  sends `cancelled` without selecting a reject option.
- **No timeout.** The request waits until it's decided or the turn is cancelled. There's no
  30 s hold as in the browser broker, because the agent is blocked, not a network client.
- **Rarely seen.** The harness configs still auto-approve (docs/harnesses.md). The VM and
  the gateway are the boundary, and egress keeps its own network approvals. So
  `chat.permission` covers only what the agents still ask: Claude's plan exit, mode switches
  and anything a project's settings require.

## 3. Architecture

```text
browser ──SSE/HTTP──▶ internal/api (chats.go) ──▶ internal/chat (Service)
                                                    │  internal/acp (JSON-RPC client)
                                                    ▼
                         agentchan.Hub.OpenACP ──yamux stream "acp"──▶ studio-agent
                                                    │  stdin/stdout of the adapter
                                                    ▼
                              opencode acp | claude-agent-acp | codex-acp  (user agent, /workspace)
```

**Guest (`internal/guest/acp.go`, `internal/agentproto/acp.go`).**

- **A new stream kind, `KindACP`** (host → guest).
  - The header carries `Session` set to the chat ID.
  - The host writes one `StartACP` line: `{chat, harness, command, env}`, checked like
    `StartSession`.
  - After that, the stream is the adapter's raw stdin and stdout, newline-delimited JSON
    with no framing, as with `KindTCP`.
- **How the guest runs the adapter.** It runs the command as the agent user in `/workspace`,
  through `bash -lc 'exec env "$@"'` exactly like `startCommand`. Env holds the provider
  variable set to its placeholder, plus the harness's ACP variables (section 1).
- **Stderr** goes to a capped log, `/run/studio-agent/acp-<chat>.log`, 256 KiB.
- **Lifetime: the process lives exactly as long as the stream.**
  - When the stream closes, the guest closes stdin and sends SIGTERM, then SIGKILL after
    5 s.
  - When the process exits, the guest closes the stream.
  - There are no orphans to supervise, because Studio reattaches with `session/resume`. A
    Studio restart therefore ends running turns, which is acceptable for a local app.
- **Limits:** at most 4 ACP processes per sandbox, and one per chat. A start for a chat
  whose last process is still being stopped, as a restart is right after closing the
  stream, waits up to 8 s for it to be reaped; the guest then refuses a duplicate chat ID.
- **The harness interface.** `harness.Harness.ACPCommand()` returns these, with `Env`
  gaining the per-harness variables:
  - `["opencode", "acp"]`
  - `["claude-agent-acp"]`
  - `["codex-acp"]`
- **Turn snapshots** and **files** use their own new stream kinds, `KindSnapshot` and
  `KindFiles` (section 5).

**Host.**

- **`internal/acp`.**
  - A connection over any `io.ReadWriteCloser`: request IDs, a pending map, and the
    handlers for agent → client requests.
  - Typed v1 structs for the subset in section 2. Unknown variants are kept as raw JSON
    and dropped.
  - A write to the agent may take 2 s plus a second per MiB (a prompt with pictures and
    files runs to about 13 MB), counted from when the stream is free for it; one that takes
    longer ends the connection.
  - A message from the agent over 8 MiB is dropped, but nothing waits for it: the call it
    answers fails ("the agent sent a message over 8 MiB"), which ends a turn, a request
    from the agent is refused, and a notification is left out. One whose `id` and `method`
    aren't in its first 64 KiB could answer any call, so it ends the connection.
  - `initialize` sends `protocolVersion: 1` and
    `clientCapabilities: {elicitation: {form: {}}}`. It sends no `fs`, no `terminal` and no
    `auth.terminal`. A reply with `auth_required` fails the chat with "provider needs a
    login", and Studio never runs ACP auth.
- **`internal/chat`.** It holds one `Service` per Studio, with a live session map keyed by
  chat ID.
  - Starting a chat reuses `planSession`: same checks, same rendered files, written with
    `WriteHomeFiles`. Then come `OpenACP`, `initialize`, and `session/new` with
    `cwd: /workspace`. For Claude, `mcpServers` also gets
    `studio: /opt/studio/bin/studio-agent mcp`.
  - Updates are folded into items in memory and persisted. Item writes are coalesced
    (at most every 250 ms per item while streaming, always at item end and turn end) and
    published to the chat's SSE subscribers.
  - It implements `integrations.Integration`, with no routes and the `chat.permission`
    kind, so `decideApproval` settles permissions through the existing seam.
- **`agentchan.Hub.OpenACP(ctx, id, chat, StartACP) (net.Conn, error)`.**

**Persistence: migration `020_chats.sql`.** Every table also has a `rev` column: a per-chat
change counter. Each write to a chat, its turns or its items takes the chat's next rev, so
the stream resumes from the last rev a client saw without missing anything.

```sql
CREATE TABLE chats (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    sandbox_id     TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    teammate_id     TEXT NOT NULL,
    harness        TEXT NOT NULL,
    acp_session_id TEXT NOT NULL DEFAULT '',
    title          TEXT NOT NULL DEFAULT '',
    state          TEXT NOT NULL DEFAULT 'idle', -- idle | running | terminal | orphaned
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);
CREATE TABLE chat_turns (
    id          TEXT PRIMARY KEY,
    chat_id     TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    seq         INTEGER NOT NULL,
    snapshot    TEXT NOT NULL DEFAULT '',  -- turn snapshot taken before the prompt
    stop_reason TEXT NOT NULL DEFAULT '',  -- ACP stop reason, or interrupted
    usage       BLOB,                      -- JSON: tokens, cost
    changes     BLOB,                      -- JSON: files changed by the turn
    origin      TEXT NOT NULL DEFAULT 'chat', -- chat | terminal
    undone_at   INTEGER,
    started_at  INTEGER NOT NULL,
    ended_at    INTEGER,
    UNIQUE (chat_id, seq)
);
CREATE TABLE chat_items (
    id           TEXT PRIMARY KEY,
    chat_id      TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    turn_id      TEXT NOT NULL REFERENCES chat_turns(id) ON DELETE CASCADE,
    seq          INTEGER NOT NULL,          -- order within the chat
    kind         TEXT NOT NULL,             -- user | agent | thought | tool | plan | permission | question | marker
    tool_call_id TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT '',
    approval_id  TEXT NOT NULL DEFAULT '',
    body         BLOB NOT NULL,             -- JSON, kind-specific
    updated_at   INTEGER NOT NULL,
    UNIQUE (chat_id, seq)
);
```

Item bodies are capped at 256 KiB. Tool output beyond that is truncated, with a
"truncated" flag. The agent's own transcript stays in the guest, and Studio stores only
what it shows.

**API: `internal/api/chats.go`, huma style, tag `chats`.**

Paths under `/api/environments/{env}`:

| Method and path | Op | Notes |
|---|---|---|
| `GET /chats` | `listChats` | All chats of the environment, newest first |
| `GET /sandboxes/{id}/chats` | `listSandboxChats` | |
| `POST /sandboxes/{id}/chats` | `createChat` | Body `{prompt?}`. 409 for the same reasons as `startSession` |
| `GET /chats/{chat}` | `getChat` | The chat, its turns and items; with `?last=40`, every turn's header and the items of the last 40 turns (500 items at most, unless one turn has more), and `?before=<seq>` pages back from the log's `from` |
| `DELETE /chats/{chat}` | `deleteChat` | Also `session/delete` when live |
| `POST /chats/{chat}/prompt` | `sendPrompt` | Body `{text, attachments[]}` (base64, at most 10 MiB in total). 202 with the turn. 409 while running |
| `POST /chats/{chat}/queue` | `queuePrompt` | Body as `sendPrompt`, `?after=true` to wait for the running turn. 202 `{queued, steered?, prompt?}`: sent at once, into the running turn, or waiting for it. The UI sends with this |
| `DELETE /chats/{chat}/queue/{id}` | `unqueuePrompt` | 204, or 404 once the prompt went |
| `POST /chats/{chat}/queue/{id}/steer` | `steerQueuedPrompt` | Into the running turn now. 204, 409 when the turn can't take it, 404 once the prompt went |
| `POST /chats/{chat}/cancel` | `cancelChat` | |
| `POST /chats/{chat}/turns/{turn}/undo` | `undoTurn` | 204. 409 while running, or once the turn is undone or its snapshot is gone |
| `GET /chats/{chat}/turns/{turn}/changes` | `getTurnChanges` | `{files[], more}` with diffs. Without the snapshots, the stored list without diffs |
| `POST /chats/{chat}/terminal` | `openChatInTerminal` | `{session}`: the tmux session name |
| `POST /chats/{chat}/return` | `returnToChat` | 204. Ends the TUI and reconciles |
| `GET /sandboxes/{id}/files?path=` | `listFiles` | `{entries[], truncated}` |
| `GET /sandboxes/{id}/files/content?path=` | `readFile` | `{size, mimeType, data, tooLarge, binary, unreadable}`, `data` in base64 |
| `POST /sandboxes/{id}/previews/{port}/open?embed=true` | `openPreview` | The login URL for an iframe (section 5) |

Each turn in `getChat` carries `changes` (the stored list) and `undoable`.

**Streaming** is a plain handler like `streamEvents`:
`GET /api/environments/{env}/chats/{chat}/stream?after=<rev>` (or `Last-Event-ID`).

- SSE carries `item` events (a whole item's JSON), `turn` events and `chat` events, each
  with its rev as the event ID. `chat` comes after the first batch and whenever the
  state, title or session changes.
- It first sends everything changed after `after`, in rev order, then live changes. A
  reconnect resumes from the last event ID. The stream ends when the chat is deleted.
- The web UI follows its chats over its tab's one socket, `/api/live`, with the same events
  ([API](../api.md#http-api)); the terminal UI follows this stream.
- Streaming text is written at most every 250 ms per item, not once per chunk.
- Chat list changes go to the existing bus as topic `chats`, so other tabs refetch.

**UI** (`web/src/`):

- **Routes.**
  - `routes/e.$env.chats.index.tsx`: the list, across sandboxes, with "New chat", which opens
    `routes/e.$env.chats.new.tsx` to pick a sandbox that has an owner teammate.
  - `routes/e.$env.chats.$chat.tsx`: the chat itself.
  - "Chats" is the second navigation item in the sidebar, under "Home".
- **Chat page.**
  - **Left:** `MessageScroller` (from `@shadcn/react` 0.3.1, released 2026-08-31, React ≥ 19,
    no other dependencies) with `Message`, `Bubble`, `Attachment` and `Marker` from
    `pnpm dlx shadcn@latest add message-scroller message bubble attachment marker
    questionnaire`.
  - **The composer** is our own: `Textarea`, attach and send/stop buttons. shadcn ships
    none.
  - **Right:** a `Tabs` side panel with Preview, Files and Changes.
  - **Header:** teammate avatar, sandbox, state badge, and "Open in terminal".
- **Components** in `components/chat/`:
  - `chat-items.tsx`: one renderer per item kind.
  - `tool-call-card.tsx`, `plan-card.tsx`, `permission-card.tsx` (reuses
    `approval-decision.tsx`), `question-card.tsx`.
  - `composer.tsx`, `preview-panel.tsx`, `files-panel.tsx`, `changes-panel.tsx`.
- **Sandbox page:** "Start session" starts a terminal session. A chat-backed tmux session shows
  "Back to chat", and a chat shows "Open in terminal".
- **No preference.** The workspace opens a sandbox's latest chat when no tab is picked. Both
  views exist for every session. (A work mode setting, `ui.agent_view`, with a setup step
  and a Settings toggle, was removed.)

## 4. Open this chat in the terminal

Every harness keeps the ACP session in the same store as its TUI. Only one process may write
a session at a time, so Studio hands it over instead of sharing it.

1. **Chat to terminal** (chat must be idle).
   - Studio sends `session/close` and ends the ACP stream.
   - It starts a tmux session through `StartSession`, with the resume command below. The
     session is tagged `@studio_harness` plus a new option `@studio_chat=<chat>`.
   - The chat goes to state `terminal`, the composer is replaced by "Back to chat", and
     the UI opens the terminal tab.
2. **Terminal to chat.**
   - "Back to chat" ends the tmux session. Each harness saves after every message. The TUI
     exiting on its own doesn't return the chat; opening it in the terminal again restarts
     the TUI.
   - Studio starts the ACP process and calls `session/load`, then reconciles (section 2).
     Turns that exist only in the replay get `origin = terminal`, no snapshot, and a
     "Continued in the terminal" `Marker`.

| Harness | Resume in the TUI |
|---|---|
| OpenCode | `opencode --session <id>` |
| Claude Code | `claude --resume <id> --mcp-config ~/.claude/studio-mcp.json` |
| Codex | `codex resume <id> --dangerously-bypass-hook-trust` |

The ACP session ID is the harness's own ID. The Claude adapter passes it as the SDK's
`resume`, and codex-acp maps it to Codex thread IDs.

**Where it doesn't work:**

- **Both at once.** The chat is read-only while its TUI runs.
- **Subscription Claude teammates.** They have no chat at all (section 1).
  - Superseded: a Claude subscription's chats run `studio-agent claude-acp` (section 1, and
    [harnesses](../harnesses.md#claude-subscription-chats)).
- **A session the agent can't resume.** `live.open` resumes the ACP session with
  `session/resume` (or `session/load`). When the agent answers that it doesn't have the
  session (resource not found, or OpenCode's invalid params "session not found"), the chat
  becomes `orphaned`: read-only, with "Start a new chat". Other errors may pass and keep the
  chat for the next try ([harnesses](../harnesses.md)). The agent's session files live in
  the home, and rebase copies it onto a home disk, so chats resume after a rebase onto a
  current template. A fork copies the home too, but its chats stay with the source.
- **Subagent child sessions.** They show inside their parent's tool card only.
- **TUI-only history edits.** `/clear`, `/compact` or a rewind in the TUI change what
  `session/load` replays. The replay wins, and undo is unavailable for turns before the
  edit.
- **Terminal sessions started outside a chat.** They aren't imported. `session/list` would
  make that possible later, but it's not in scope.

## 5. Undo, preview and files

**Undo this change.**

- **The ask** was to build it on disk checkpoints. As of microsandbox 0.7.7 and 0.7.8, they
  can't do per-request undo:
  1. **Restore is gated off.** Upstream
     [#1736](https://github.com/superradcompany/microsandbox/issues/1736) is still open, and
     the restored VM would lose Studio's egress ([sandboxes](../sandboxes.md#checkpoints)).
  2. **A restore is too much.** It needs a stopped sandbox and a new generation, which
     kills the ACP process and dev servers. It would also roll back the root and Docker
     disks, not just the request's file changes.
  3. **A checkpoint costs a copy of the sandbox's disks.** Since 2026-10-15 older ones can be
     pruned first ([scheduled checkpoints](../sandboxes.md#scheduled-checkpoints)), but one
     per prompt would still cost gigabytes an hour.
- **What we build instead: turn snapshots** in the guest. They follow the same model as the
  workspace export (`internal/guest/workspace.go`): a content-addressed copy of
  `/workspace`.
  - **Taking one** (`KindSnapshot`, op `take`) happens before each prompt.
    - The guest walks `/workspace` and skips every `.git` directory.
    - Inside a git work tree it keeps exactly what `git ls-files -co --exclude-standard`
      lists, so ignored files like `node_modules` and build output are not snapshotted.
      Outside git work trees it keeps everything.
    - It skips files over 16 MiB.
    - It stores blobs by SHA-256 in `/home/agent/.local/state/studio/snapshots/` (home disk,
      so disk checkpoints capture it), plus one manifest per turn. The manifest records
      path, mode, size, mtime and hash.
    - Unchanged files are found by size and mtime and not reread, if their blob is still
      stored at that size. Typically this takes well under a second.
    - A crash mustn't leave a snapshot that names blobs it hasn't got. So once a snapshot wrote
      new blobs, the disk is synced (`syncfs`) before its manifest is written, and the
      manifest is fsynced before its rename. On a laptop NVMe disk this cost nothing
      measurable, even with 256 MiB unwritten on the disk; a VM's disk is untested. What a
      crash can still leave is caught on reading: a blob of the wrong size is written again,
      one whose hash no longer matches is never restored (Undo lists the file as failed and
      leaves it), and a manifest that doesn't parse is dropped, a base like that counting as
      none.
  - **After the turn** the guest takes a second snapshot, `<turn>-after`, based on the
    first, and Studio stores the difference in `chat_turns.changes`: added, modified and
    deleted paths with line counts. The next turn's snapshot reuses its hashes. The Changes
    tab and the turn footer ("Changed 3 files") show it. Op `changes` compares the two
    snapshots again for the diffs, so they show what the turn did even after later edits.
    Diffs cover text files up to 1 MiB that the agent user may read.
  - **Undo turn N** (op `restore`) puts the workspace back to the snapshot taken before
    turn N. That reverts turn N and every later turn, and the button says so: "Undo this and
    2 later changes".
    - It rewrites changed and deleted files and removes files created since, but never
      touches `.git` or ignored paths.
    - The turns get `undone_at` and render dimmed.
    - The next prompt starts with a text block: "[Studio] The user undid your changes from
      the last N requests; the files are back as they were before '<first prompt>'." The
      agent knows its earlier edits are gone.
  - **Limits.** The store is capped at 2 GiB per sandbox, and at a quarter of the home
    disk it lives on (`~/.local/state/studio/snapshots`). It also keeps an eighth of that
    disk, up to 512 MiB, free for the agent's own files: before the walk and after it, the
    oldest snapshots go, but the base, until there is room. A disk that fills during the
    walk costs the other snapshots and the walk runs once more. When the new snapshot alone
    leaves too little room, it goes too and the reply says `noRoom` (with `partial` when the
    walk stopped, so its changes are unknown); that turn can't be undone. Studio keeps
    snapshots for the newest 50 turns per chat and garbage-collects unreferenced blobs.
    Older turns lose their Undo button.
- **Disk checkpoints stay** the manual, whole-sandbox tool in the Checkpoints section of the sandbox dashboard.

**Preview panel.**

- It polls the existing `Ports` API every 5 s while the chat page is open. When a new port
  appears during a turn, it opens it and adds a `Marker`: "Preview ready on port 3000".
- It embeds `openPreview`'s URL in an `iframe`, and reloads it when a turn ends.
- **A cookie blocker.** The preview cookie is `SameSite=Lax`. The previews are cross-site
  to Studio (`<port>-<id>.localhost` vs `127.0.0.1`), so the cookie isn't sent inside an
  iframe.
  - The preview login gets an `embed=1` mode. It sets the preview cookie as
    `SameSite=None; Secure; Partitioned`, which browsers allow on `*.localhost` because
    it's a secure context.
  - If the frame still doesn't load (`X-Frame-Options` from the app, or a browser that
    blocks partitioned cookies), "Open in a new window" is always next to it.

**Files panel.**

- It's a read-only tree and viewer of `/workspace`.
- `KindFiles` ops:
  - `list`: one directory, at most 1,000 entries.
  - `read`: at most 1 MiB, text or image.
- Both use `openat2` with `RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS`, as `writeHomeFiles`
  does.
- Files changed by the selected turn are highlighted.
- Actions: Download, and "Attach to message", which inserts a `resource_link`.
- There's no editing. Changes go through the agent, so undo stays truthful.

### Pictures in messages

An agent shows the user a picture, such as a screenshot of a UI it changed, by writing a file
on its computer into its message as markdown: `![what it shows](/abs/path.png)`, or
`![…](<a path with spaces>)`, either with a `"title"`; `file://` is dropped, and a relative path
is in `/workspace`. The managed instructions ([harnesses](../harnesses.md)) and `studio browser
--help` say so. No ACP content block is involved: every harness writes text, and an agent's
`image` blocks are for its own reading.

- **Copy.** When an agent message ends, the chat service (`internal/chat/images.go`) copies each
  picture it shows, in the background, into `<data>/chat-images/<random>.<ext>` (0600) and
  records a `chat_images` row (`item_id`, `src` as written, the file, its type and size, or
  why it wasn't copied). The copy outlives the file, the computer being stopped or removed,
  and its later changes. Rows go with their item (`ON DELETE CASCADE`); files no row keeps are
  removed when Studio starts (`Recover`). One copy of an item's `src` runs at a time.
- **Reading.** `files` `read-range` with root `fs` reads the file as the agent user, beneath
  `/` without symlinks, in parts of at most 128 KiB (`agentproto.MaxRangeBytes`), each reply
  well within one stream window ([guest agent](../guest-agent.md#limits-of-the-channel-on-msbs-vsock)).
  A guest from before the op answers "unknown files op" (or, before roots, ignores `root`, which
  its reply doesn't echo); then a file up to 180 KB comes in one `read`, and a larger one says
  to restart the computer. Only PNG, JPEG, GIF and WebP, by their bytes
  (`http.DetectContentType`), up to 8 MiB.
- **Serving.** `GET /api/environments/{env}/chats/{chat}/items/{item}/image?src=` serves the
  copy, with its type, `nosniff`, `default-src 'none'` and a day's private caching. `src` must
  be a picture that agent message shows, so the endpoint reads nothing else. A picture without
  a copy is tried again first, as after the computer was started; one that still can't be
  shown is a 404 whose text says why, uncached.
- **Web.** `markdown.tsx` finds `![alt](src)` as the service does. Inside an agent message
  (the `Pictures` context) a file on the computer is fetched once the message is written
  (`chat-picture.tsx`): shown up to 320 px high with its alt text under it, larger in a dialog
  on a click, or the reason with **Try again**. A web address stays a link with the alt text,
  as loading it would tell its server who reads the chat; outside a message, pictures stay as
  written.
- **Attached pictures.** A PNG, JPEG, GIF or WebP up to 8 MiB attached to the user's message
  is written into the same folder before the message is stored, marked `picture` in its
  `attachments`, and recorded under `src` `attachment:<index>` right after the item is, before
  the thread hears of it. A message that doesn't go after all, as a steer that finds the
  agent's turn over and waits in the queue instead, removes its copies. The endpoint serves
  them for the user's item from the recorded copy alone. The composer shows a picture about
  to be sent from an object URL, and the thread from the endpoint (`attachments.tsx`): a
  small square thumbnail, larger in a dialog on a click; other files, and a picture that
  won't load, stay a chip with the name and size.
- **TUI.** `[picture: alt] (src)`, dim.

### Links into Studio

An agent points the user at a place in Studio with a Markdown link whose address starts with
`studio:`, such as `[the rule](studio:network/rule?host=github.com)`. `studio links` in the
computer lists the places (`internal/agentcall/links.go`), and the managed instructions name
the command.

- **Grammar.** `web/src/lib/studio-links.ts` reads a fixed set: the network rules (for a
  host), its requests and connections, the MCP servers or one by slug, secrets, memory, a
  computer and a tab of its screen, a teammate and a profile view, a review, a settings
  section, activity. Only those parts are read; the route's search is built from them, so the
  agent's own query never reaches a route that prefills a form from its search. Anything else
  stays the link's text.
- **Label.** The chip (`studio-link.tsx`) says where it goes, from the place and Studio's own
  name for it ("Network · github.com", "Atlas · Settings"); the agent's link text isn't shown,
  so it can't say a link goes somewhere it doesn't. A computer or teammate is found by its ID
  or by its name in lower case with spaces as dashes; one that isn't in the environment shows
  greyed, not as a link.
- **Where.** Only in an agent's own message (the `StudioLinks` context, which `AgentText`
  provides). Tool output, watch results, Lead's messages, memory and tasks show the text.
- A link opens a page and changes nothing; the TUI shows the text.

## 6. Stages

Each stage ends green on the rules' checks (`go vet`, `go test`, `make api`, `tsc`, lint,
prettier) using fakes. **VM** marks the checks that need a live VM, and **LLM** those that
need a real provider.

1. **ACP client and the guest bridge.**
   - Build:
     - `internal/acp` with a scripted fake agent.
     - `KindACP` in agentproto, the guest and the hub.
     - `ACPCommand` and `Env` for all three harnesses.
     - The Dockerfile pins.
   - Checks:
     - A fake-agent round trip covering initialize, new, prompt, updates, cancel and a
       permission request.
     - The guest kills the process when the stream closes, and refuses a fifth process or a
       duplicate chat.
     - Golden tests: the ACP env holds placeholders only.
   - VM: `initialize` against each pinned adapter in the built base image. Record the
     capabilities into `internal/harness/testdata/acp/`.
2. **Chats and persistence.**
   - Build: the migration, `internal/chat` (fold updates into items, coalesce, SSE), the
     chats API, and the `chats` topic.
   - Checks:
     - Recorded update streams per harness fold into the expected items (golden files).
     - A restart marks running turns `interrupted`.
     - Reconnecting to the SSE stream with `after` resumes without gaps.
   - VM and LLM: one prompt per harness ending in `end_turn`. Claude's memory hooks fire.
     Codex runs without `codex login` and with `agent-full-access` taking effect.
3. **Chat UI and the preference.**
   - Build: the shadcn chat components, `@shadcn/react@0.3.1`, the chat routes and item
     renderers, the composer with attachments, the guided setup's Work mode step, and the
     Settings toggle.
   - Checks: tsc, lint and prettier. Component tests with recorded items cover every item
     kind, and stop.
   - Manual: a non-developer walkthrough with the fake agent.
4. **Permissions and questions.**
   - Build: `chat.permission` through the integrations seam, the `approval-kinds.ts` entry,
     the permission card, and elicitation forms in the Questionnaire card.
   - Checks:
     - Every decision maps to the right option kind.
     - Cancel dismisses open approvals.
     - Unknown option kinds are rejected; one-time decisions never become persistent.
   - VM and LLM: Claude's plan exit asks and is answered from the approval stack. An
     OpenCode question renders as a form.
5. **The terminal bridge.**
   - Build: `openChatInTerminal`, `returnToChat`, the `@studio_chat` tag, and replay
     reconciliation.
   - Checks: the fake agent's replay is reconciled. Terminal-only turns get
     `origin = terminal`.
   - VM and LLM: for each harness, chat, then terminal, then back, and the TUI's turn
     appears in the chat. Verify the three resume flags at the pinned versions.
6. **Undo, Changes and Files.**
   - Build: `KindSnapshot` (take, changes, restore, gc), `KindFiles`, the undo endpoint,
     and the panels.
   - Checks: guest tests on a temp tree:
     - Restoring brings back modified, deleted and created files.
     - `.git` and ignored files are untouched.
     - The caps and GC work.
     - Symlinks never escape.
   - VM: snapshot time on a real repo with `node_modules`.
7. **The preview panel.**
   - Build: the embedded preview login and the panel.
   - Checks: `webauth` tests for the embed cookie attributes.
   - Manual: the iframe loads in Chrome, Firefox and Safari, and the fallback button works.

**Unverified:**

- **Claude adapter.**
  - That it runs with `CLAUDE_CODE_EXECUTABLE` set to the npm-installed 2.1.287 binary, and
    honours `bypassPermissions` from settings.
- **Codex adapter.**
  - That codex-acp 2.1.1 works against Codex 0.162.1's app-server. It was built for
    ^0.159.1.
  - That it needs no `authenticate` call with an API-key placeholder or a custom provider.
- **OpenCode.**
  - Its ACP behaviour at 1.18.35. Our source is the docs page dated 2026-10-10, which
    already advertises "OpenCode v2".
- **Previews.** That partitioned cookies work on `*.localhost` in every browser.
