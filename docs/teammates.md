# Teammates and providers

Both belong to one environment. Harness adapters turn a teammate into config files inside
its sandboxes when an agent session starts and when the sandbox's guest connects
(`docs/harnesses.md`).

## Providers

| Kind | Harnesses | Credential |
|---|---|---|
| `anthropic_api` | claude, opencode | key bound to `api.anthropic.com`, guests see `ANTHROPIC_API_KEY` |
| `openai_api` | codex, opencode | key bound to `api.openai.com`, guests see `OPENAI_API_KEY` |
| `openai_compatible` | opencode, codex | optional key bound to the base URL's host, `OPENAI_API_KEY` |
| `claude_terminal` | claude | none in Studio: Claude Code signs in inside each computer ([terminal only](harnesses.md#terminal-only)) |
| `claude_subscription` | claude | the long-lived token of `claude setup-token`, a secret like an API key; no longer offered, with a Switch to `claude_terminal` |
| `chatgpt_subscription` | codex | the ChatGPT login `codex login` writes, kept by Studio ([subscription logins](#subscription-logins)) |

- An API key is stored as an environment secret named `PROVIDER_<NAME>_KEY`. It is created,
  rotated and deleted only with its provider, in one transaction; the secrets API answers
  409 for it. Guests see only the placeholder, as with any secret.
- `openai_compatible` takes a base URL (no credentials, query or fragment) and the
  endpoint's single model. `teammates.ParseBaseURL` places the server:
  - `https://` on a public name or address: a hosted service, reached like any public host.
  - `http://` on `localhost` or a loopback address: this computer. Sandboxes get the URL with
    `host.studio.internal` instead, and saving the provider opens its port
    ([This machine](network.md#this-machine)).
  - `http://` on a private (RFC 1918) or CGNAT address, or on a name outside the public
    suffix list such as `gpu.home.arpa` or `llm.lan`: the local network. Sandboxes get an
    address as its `lan.studio.internal` name, and saving adds the host with its port to the
    [local network list](network.md#local-network).

  Every sandbox of the environment can then reach the server, and the policy still decides
  each connection: it asks for approval until a rule for the host allows it, and a security
  level never does. `https://` on a private address or a local name, and `http://` on a public
  name, are refused.
- The key of an `openai_compatible` provider is optional: many local servers take none
  (`teammates.Kind.KeyOptional`). Without one the harness is given `harness.NoKey`, since the
  harnesses want a key to send. A server on the local network takes no key, as plain `http://`
  would carry it across the network (422); this computer's may, as the gateway reaches it over
  loopback and swaps the placeholder there. `PUT …/providers/{id}` with `removeKey` takes a
  stored key off a key-optional provider.
- `images` says whether an `openai_compatible` provider's model takes images. It is off until
  the user ticks **The model can see images**: many local models read text only. The models
  of the other kinds all take images, and those kinds refuse the field (422). Off, a chat's
  agent is sent no images, whatever its harness says it takes: a prompt with one is refused
  with `chat.ErrModelNoImages` (an `ErrNoImages`), so browser notes go as text alone. On,
  OpenCode's config gives the model `"attachment": true` and the input modalities text and
  image; without them OpenCode takes a model it doesn't know as text only and swaps each image
  for a note that the model can't read it. The setting takes effect with the next chat agent
  that starts.
- `contextWindow` is an `openai_compatible` provider's context window in tokens, 0 for
  unknown; the other kinds refuse it (422), as their agents know their models'. OpenCode and
  Codex compact a chat, and report how full it is, only for a model whose window they know
  ([context and compacting](harnesses.md#context-and-compacting)): OpenCode's config gives the
  provider's models `limit.context` and an output limit of a quarter of it, at most 32000;
  Codex's `config.toml` gets `model_context_window`. The form takes it from the model listing
  when the field is left empty. It takes effect with the next chat agent that starts.
- The provider form suggests the models the endpoint lists. Once a base URL and a key are
  set, it calls `POST /api/environments/{env}/providers/models` with `{baseUrl, apiKey}`, or
  with `providerId` to use a saved provider's stored key. Studio itself sends `GET
  <baseUrl>/models` with the key as a bearer token, to public addresses only, and gives up
  after 10 seconds. It returns the ids (`{models}`) and, as
  `contexts`, the context window of each model the endpoint gives one for (`context_length`,
  `max_model_len`, `context_window`, `max_context_length` or OpenRouter's
  `top_provider.context_length`), never the key; the endpoint's errors
  answer 502. A stored key is only sent to its provider's own base URL. The model field
  still takes any name.
- Name and kind are fixed. A provider used by a teammate can't be deleted (409).
- An API-key provider can exist without its key: an imported environment's providers do
  (`state` `key_required`). Its first key is added with `PUT` and `apiKey`, and sessions and
  memory jobs answer 409 or skip until then.
- A subscription has no key to type: it signs in, as described under
  [subscription logins](#subscription-logins). Its state is `login_required` until a login is
  stored, `expired` once a ChatGPT login has lapsed and could not be refreshed, and `ready`
  otherwise.

A `claude_terminal` provider holds no secret (a CHECK in migration 115) and its teammates are
terminal only: no chats, check-ins, scheduled runs or reminders, and no model of Studio's own.

### Studio's own model

The provider whose utility model does Studio's own work in an environment: memory's extraction
and consolidation, the Assisted reviewer, the Lead's day summary and MCP tools' sentences
(`agentmem.EnvironmentUtility`). `GET`/`PUT /api/environments/{env}/studio-model` takes `auto`
(the oldest teammate's provider with a utility model, as before), `off`, or a provider's ID; a
`claude_terminal` provider is refused (422). The choice is a setting (`studio_model:<env>`), not
part of the environment's files. A terminal-only teammate's memory learns with it, and recalls
only while it is off.

## Subscription logins

A subscription signs in with the vendor's own CLI. Studio (`internal/login`) runs the sign-in
in a system VM: a sandbox row of a system kind (`store/system.go`), with the same image as
other sandboxes, no project, and network only to the hosts its kind needs
([network](network.md#system-vms)). The dialog shows the sign-in; `GET
/api/environments/{env}/providers/{id}/login` reports its state (`starting`, `waiting`,
`saving`, `done`, `failed`, or `idle`). Studio keeps a sign-in by provider, and every sign-in
endpoint, the terminal included, answers 404 for a provider of another environment.

- **Claude Pro/Max (`claude_subscription`).** `claude setup-token` runs in a tmux session named
  `login` in the login VM, which reaches `platform.claude.com` (where the code is exchanged) and `api.anthropic.com`. The
  dialog lists the steps: open the page it prints, sign in and authorize, copy the code the
  page shows, and paste it into the dialog's code field (or its Paste button, which reads the
  clipboard). `POST …/providers/{id}/login/code` types the code into the CLI with `tmux
  send-keys -l` and Enter; nobody has to type into the terminal, which stays behind a "Show
  the terminal" toggle. A pasted `sk-ant-oat` token is saved as the token instead. The login
  view's `codeSent` says a code went in; `codeRejected` says the pane gained an error line
  (`error`, `invalid` or `failed`) after it, and the dialog then opens the terminal so its
  message is in view. Studio reads the long-lived token from the pane, stores it as the
  provider's secret bound to `api.anthropic.com`, and removes the VM. The dialog's "Use a
  token from claude setup-token instead" takes a token made on the user's own computer, and
  opens by itself when Studio couldn't read the token. Verified vs. pending: the code
  delivery is covered by fake-guest tests; the error-line heuristic has not been checked
  against a live `claude setup-token` rejecting a code.
- **ChatGPT (`chatgpt_subscription`).** `codex login --device-auth` runs in the login VM, which
  reaches `auth.openai.com`. The dialog shows the page and the one-time code the device login
  prints. ChatGPT refuses the code unless device code login is on in the account's security settings,
  so `?browser=true` on the start runs plain `codex login` instead: its page redirects to the
  loopback server Codex runs in the VM, which the user's browser can't reach. The user pastes that
  address, and Studio rebuilds it (`callbackURL`: loopback, Codex's two ports, `/auth/callback`) and
  calls it with `curl` in the VM. A 400 is an address of another sign-in. A failed sign-in shows
  Codex's `Error logging in…` line. Not tried yet with a real account. When Codex has written `~/.codex/auth.json`, Studio reads it and stores two things:
  the access token's signature, as the provider's secret bound to `chatgpt.com`, and the whole
  login as a studio-only secret named `PROVIDER_<NAME>_LOGIN`, which no sandbox sees and which
  holds the refresh token.
- **Sessions and chats.** A Claude teammate gets `CLAUDE_CODE_OAUTH_TOKEN` set to the
  provider's placeholder in its terminal sessions, as an API key's placeholder is; the gateway
  swaps the token in on `api.anthropic.com`. A Claude subscription's chats run Claude Code itself,
  through `studio-agent claude-acp` ([harnesses](harnesses.md#claude-subscription-chats)); API-key
  chats still use `claude-agent-acp`. Whether the subscription's use in chats fits Anthropic's
  terms is the owner's decision. A ChatGPT teammate gets `~/.codex/auth.json` with placeholders only. Its
  tokens keep their headers and payloads, so Codex reads the same claims and expiry, and their
  signatures are placeholders. The access token's placeholder is swapped on `chatgpt.com`. The
  refresh token and the id token's signature are placeholders that nothing swaps, so a refresh
  the guest attempts fails instead of handing new tokens to the sandbox.
- **Refresh.** Studio refreshes a ChatGPT login at the OAuth token endpoint from the host, five
  minutes before its access token expires, checking every minute. The new login replaces the
  old one, and the running sandboxes of the provider's teammates get the new auth file. A refused
  refresh leaves the login as it was; once the access token has lapsed the provider is
  `expired`. Claude tokens are long-lived and are not refreshed.
- **Utility calls.** When the environment's utility model is a subscription, its calls (memory
  extraction, the dream judge and [Lead](lead.md)) run as one-shot `claude -p --model haiku` or
  `codex exec -m gpt-6-luna` in the provider's utility VM, with the prompt on stdin. The VM
  starts on demand and stops after ten minutes without a call. A subscription has no known
  price, so its calls are capped by number per day, as an endpoint without a price is.
- **Startup.** Login VMs left by an earlier run are removed when Studio starts, and utility VMs
  are stopped; they start again when used.

What is built and what is verified is in [harnesses](harnesses.md#subscription-logins-built-pending-live-verification).

## Teammates

[Lead](lead.md), at the top of the sidebar's Teammates, is not a teammate row: it has no
computer, provider or harness, and only reads the environment's day.

- Name (unique in the environment), role, avatar, approval scope, soul (markdown, at most
  16 KiB), harness, provider, default model, the models also offered in chats
  ([below](#models)), git name and email.
- The avatar is one of 30 drawn pixel sprites, stored as `sprite:<name>` (the list is
  `teammates.AvatarSprites`; the web UI draws them from `web/src/lib/sprites.ts`), one of the
  generated shapes, stored as `shape:<name>` (`circle`, `square`, `diamond`, `triangle`,
  `pentagon`, `hexagon`, `star`, `cross`), `initials`, or one emoji. Empty wears the sprite the
  name picks, so a new teammate has one until someone chooses. Sprites sit on a light tile of
  the teammate's color and are drawn at the largest whole multiple of 16 px that fits, so their
  pixels stay sharp. Nothing is uploaded.
- The harness must be supported by the provider's kind. API-key providers need a model;
  `openai_compatible` defaults to the provider's model.
- Git name defaults to the name, git email to `<slug>@agents.invalid`. Both are one line
  without control characters, quotes or angle brackets, so they are safe in git config.
- "Use my git identity" (`useHostGitIdentity`, off by default) commits as the user instead.
  When a session starts, Studio reads `git config --global user.name` and `user.email` on
  the host. If either is not set, or one fails the checks above, the teammate's own git name
  and email are used. `GET /api/system/git-identity` returns what the host has, so the form
  can show it.
- A teammate that owns sandboxes can't be deleted (409). Deleting a teammate deletes the
  network rules scoped to it.
- The approval scope is `sandbox`, `teammate` or `environment` (the default, and what rules
  from approvals did before). It is the scope the approval cards for this teammate's
  sandboxes preselect for a new rule; the card still lets the user pick another. Settings
  call it **New rules cover**, under Network, worded as the cards word their scopes (narrowest
  first: "Only the computer that asked", "<name>'s computers", "Every computer in <env>"). See
  [approvals](approvals.md#network-approval-cards).

### Soul changes

A teammate's agent can propose a new soul for itself, which Studio saves only once the user
approves it (`internal/souls`). It is for a lasting lesson about working with this user, such
as a habit they keep correcting or a way of working they asked for; task notes and facts about
a project belong in [memory](memory.md). The managed instructions block says so under "Your
soul" and names the command ([harnesses](harnesses.md#files)).

- The agent calls `soul_propose`, or `studio soul propose --reason <why> --soul-file <file>`
  ([agent CLI](agent-cli.md#commands)), with the whole new soul (at most 16 KiB, as the
  settings form) and a reason of one or two sentences (at most 500 characters). Only a
  computer with a teammate has a soul to change; an empty soul, one unchanged, or no reason is
  refused with a message the agent reads.
- The proposal is a `teammate.soul` [approval](approvals.md): its card on Home's **Needs you**
  is titled "<teammate> wants to change its instructions" (settings call the soul
  **Instructions**). Review opens it in place: the reason, then the change as a word diff
  against the soul as it is now, removed words struck through and added ones marked. The card
  is a [proposal](approvals.md#proposals)'s: it names `teammates.<name>.instructions` and shows
  the change as lines of the environment file.
- **Apply** stores the proposal; **Edit first** turns the diff into a text field, and Apply
  then says **Apply with my edits** and stores the edit. **Decline…** takes an optional note
  for the agent; the **⋯** menu's Ignore closes it without one.
- When the user edited the soul since the agent proposed, applying the proposal as it is would
  undo that edit unseen: Studio refuses it (`souls.Moved`, 409) and the card says so. The
  user's own edit of the proposal still saves, since they write it with both in view, and
  **Ask again** declines it with a note of what changed.
- Saving changes only the soul (`store.ApproveTeammateSoul`, in one transaction with the
  approval) and publishes a teammates event as a save in the settings does: open settings
  take the new soul unless their field was edited there, and connected computers get their
  managed instructions written again, which sessions read from their next start.
- One proposal per teammate waits: a newer one, from any of its computers, dismisses the older
  card with its state `replaced` (`store.RequestApprovalInstead`). The same proposal again from
  the same computer counts an attempt. A teammate may make five proposals an hour; a sixth is
  refused with a message the agent reads, and the card waiting stays. Of its replaced or
  ignored proposals the newest ten stay for Activity, besides those of the last hour; older
  ones are deleted as a new one comes.
- An edit the user began survives a newer proposal: the new card opens with the edit still in
  the text field, a note that a newer proposal came in, and the newer proposal's change beside
  it, with **Use the newer proposal** to start over from it. A Save or Decline that lost the
  race to a newer proposal, or to a decision in another window, says so and keeps the edit.
- The tool answers at once with `awaiting approval` and the approval ID; `approval_status` (or
  `studio wait <id>`) then says `saved` (with `edited` and the soul as saved when the user
  edited it), `declined` with the user's note, `dismissed`, or `replaced`. Activity lists
  decided proposals with the note, or else the reason.

### Models

- `model` is the teammate's default, and `models` the ones it also offers in chats: at most
  20 ids besides the default, each checked like the default, without repeats. The form's
  **Also offered in chats** takes them as tokens.
- With any offered, a chat's composer has a model picker beside the attachment button, "Model
  for this thread", with the default marked. A chat keeps its pick (`chats.model`, empty for the
  default): `PUT /api/environments/{env}/chats/{chat}/model` with `{model}` stores it, and
  `POST …/sandboxes/{id}/chats` takes `model` for a new chat, as the teammate's home composer
  sends it. A model the teammate doesn't offer answers 422.
- A pick applies from the next message. Before that prompt Studio switches the running agent
  in place over ACP (`session/set_config_option`, `configId: "model"`); see
  [harnesses](harnesses.md#switching-a-chats-model). An agent that refuses the model fails the
  message with 409, which says to pick another model or start a new chat; nothing else changes.
- Each turn keeps the model it ran on (`chat_turns.model`), and the thread shows a line where it
  changed.
- Check-ins and a scheduled task's runs start on their own model when one is set: `model` on
  the check-in schedule (`teammates.heartbeat_model`, migration 102) and on the task's
  schedule (JSON, no migration), empty for the default. Saving one the teammate doesn't offer
  is refused (`teammates.CheckRunModel`, 422; a proposal's tool error). The run's or check-in's
  chat is created on it (`chats.model`, as a pick), so the chat's later messages stay on it;
  one the teammate stopped offering runs on the default (`teammates.RunModel`, `chatModel`).
  The task dialog and the check-in settings have a **Model** select while the teammate offers
  more than its default, and Routines and the proposal card name a model that isn't it.
- The terminal always uses the default. A chat opened in the terminal runs the TUI on the
  default too.

### Also runs on

A teammate can run on more than its own harness and provider: each entry of **Also runs on** is a
harness with a provider and models (`teammate_harnesses`, migration 139; `harnesses` on the
teammate). Its columns stay the default.

- At most 8, each harness and provider once, the default's not again. The provider and models are
  checked as the default's. A provider that signs in inside the computer (`claude_terminal`) can't
  be one, and a teammate that is terminal only has none. `PUT …/teammates/{id}` without `harnesses`
  keeps them; an entry with its `id`, or of the same harness and provider, keeps its chats.
- A chat has the entry it runs on (`chats.harness_id`, empty for the default) beside its harness.
  A new chat picks one with `harnessId`, and the composer's model picker groups the models by agent.
  What plans a chat's agent takes the teammate as that entry has it (`store.Teammate.On`,
  `Server.chatPlan`).
- The user can move an open chat to another entry ([below](#switching-a-chats-agent)).
- An entry that is gone leaves its chats on the default if that runs the same harness. Otherwise
  their messages are refused until the user picks another; so are those of a chat from before the
  teammate's default changed.
- Check-ins, scheduled runs, questions between teammates and the terminal use the default, and never
  reuse a chat on another entry. So does the [fallback](#fallback): it stands in for the default
  alone.
- Claude Code is installed in the computer when any entry runs it. Two entries of one harness share
  its config files there, so their agents start one after the other (`chat.Launch.Alone`). Codex has
  one auth file: of several ChatGPT subscriptions, a refresh writes the one a chat runs on now, else
  the default's.
- A subscription's [week](#a-share-of-the-week) is counted for each provider, and the share holds
  for the one the turn would use.
- A provider that an entry uses can't be deleted (409). A copy to another environment takes the
  entries whose provider has a match there, and an environment's file has them as `harnesses`. They
  aren't in `teammate.yaml`: a provider is of one Studio.

### Switching a chat's agent

`PUT /api/environments/{env}/chats/{chat}/model` with `harnessId` moves a chat to another of its
teammate's entries from its next message (`chat.Service.SetHarness`). Within a harness the session
goes on. Another harness gets a session of its own, and the chat keeps one for each it was on
(`chat_sessions`, migration 140): entries that share a harness share its session.

- Only an idle chat moves, and not while the harness it leaves runs background tasks, which would
  end with its agent (409). Studio's jobs run on. A chat in the terminal comes back first.
- The first message then starts with what the new agent missed (`internal/chat/handoff.go`), in a
  `<studio-handoff>` block: the conversation condensed as for a mentioned chat (at most 24 KiB, its
  end), the last plan, and each repository's branch and number of changed files. No model writes it.
  Undone turns are left out. It goes to the other harness's provider; the composer says so before.
- Going back resumes the harness's old session and tells it only what came since. Where that session
  is gone, a new one is told everything, instead of the chat ending.
- `chat_sessions.seen_seq` is the turn up to which a session knows the conversation. It moves once
  the agent took the message: after one that failed or was stopped before anything came of it, the
  next has the block again. A slash command goes without it and leaves it to the next message.
- Each turn keeps the harness it ran on (`chat_turns.harness`), and the thread shows "Now on Codex"
  with the model where it changed. How full the context is counts for each harness apart. Undo works
  across the switch, and tells the agent whose turns were undone at its next message.
- A chat that was moved keeps its title, whatever its new agent calls its session. A check-ins' or a
  task's thread that was moved off the default is left to the user: the next run starts a new one.

### Thinking level

How long agents think before they answer: low, medium, high, xhigh or max, or empty for the
model's own default.

- A teammate's is in its settings under **Model** (`teammates.effort`, migration 124,
  `PUT /api/environments/{env}/teammates/{id}/effort`). It counts for its chats, check-ins and
  scheduled runs, and for Claude Code and Codex in a terminal when they start. With its settings
  in its Studio repository, `teammate.yaml` has it as `effort`.
- A chat can have its own, in the same menu as its model (`chats.effort`,
  `PUT /api/environments/{env}/chats/{chat}/effort`), empty for the teammate's. It applies from
  the next message.
- A model that lacks the level takes the next lower one it has; one without levels thinks as it
  does. Neither fails the message. How the agents take it is in
  [harnesses](harnesses.md#setting-the-thinking-level).

A chat is named after its first prompt, then by the agent's `session_info_update` titles. The
user can rename it from its **⋯** menu or by right-clicking it in the sidebar or on the home:
`PUT /api/environments/{env}/chats/{chat}/title` with `{title}` (spaces collapsed, at most 200
characters) stores it and sets `chats.title_set`, after which the agent's titles no longer
replace it (`store.SetChatTitle` skips such a chat). The same menus copy the thread's link, hand
it to the terminal, and delete it (`components/chat/chat-actions.tsx`).

## The conversation

A teammate's page is its conversation beside its computer's screen
([design](design/teammate-computer.md), [frontend](frontend.md#a-teammate-and-its-computer)).
The conversation opens on the teammate's home (`components/teammate/home.tsx`), built from
`GET teammates/{id}/timeline` (`internal/api/timeline.go`): the last 14 days, oldest first, of

- its chat turns (at most 80): the prompt, the agent's text, and the tool calls by title (the
  last 6, with the count), read from the item bodies with `json_extract`, never their output;
  thoughts are left out, and so are undone turns;
- the facts in its own scope (at most 60; superseded ones left out, retracted ones shown as
  forgotten);
- its tasks, when added and when done;
- its terminal sessions with a memory summary (docs/memory.md, "Session summaries"); chat
  sessions are already there as turns.

The home, the teammate's desk in the UI, is one list (`components/teammate/inbox.tsx`,
[design](design/agent-work-and-review.md#8-the-desk-as-one-list)). The pending approvals for the
teammate open it as cards under **Needs you** that decide in place, and the top bar's approvals
list leaves them out on this page. Below, its threads are rows grouped by what needs the user
(`deskGroup` in `lib/threads.ts`): **Needs you** (a request holds the thread up, and the row
says what it asks), **Working** (a turn underway, or an agent in a terminal) and **Earlier**,
newest first. A row has the thread's status, its title, one line of where it stands (the last
paragraph of the answer, or the tool at work), the computer when the teammate has several, and
the time; a mark says it has news. The thread the home follows, the newest at work, opens its
last lines under its row with Open thread and Stop; its stream comes from the chat itself, so
it updates live. Up and Down move between the rows, and a row's context menu is the sidebar's.
Finished threads older than two weeks wait behind "N older threads". Beside the list, its
computers as cards (a line of names on a narrow page) and **Lately**: the facts it learned, its
tasks added and done, and its terminal sessions, two lines at most each. Opening a row opens
the thread (`?thread=`). The composer has three modes, side by side in its foot: **Thread**
starts a chat on the computer the screen shows; **Task** adds a task (the first line is the
title) and starts a chat that asks the teammate to work on it, with the attached files;
**Teach** writes a fact to its memory as the user, without a chat, and refuses attached files,
since a fact is text. The send button names what happens (Send, Add task, Remember), and after
Teach the mode goes back to Thread. The name at the top opens its profile: its open tasks, what
it knows, its computers and its settings, each also a sheet (`?profile=`).

## Tasks

A teammate has a task list. A task has a title (one line, at most 200 characters), details
(markdown, at most 8 KiB), a status (`open`, `in_progress` or `done`), an optional due day
(`YYYY-MM-DD`) and its creator: `user`, or `teammate` for a task the teammate added to its own
list.

- The teammate's tasks sheet (`?profile=tasks`) lists them, not-done first and oldest first, and adds, edits and
  finishes them: `GET` and `POST /api/environments/{env}/teammates/{id}/tasks`, and `PUT
  .../tasks/{task}`, which changes the title, details, due day, status, schedule and sandbox
  it sends and keeps the rest.
- A teammate's own sandboxes get five tools on the `studio` MCP server: `tasks_list` (the
  tasks not done, or all with `include_done`), `task_create`, `task_update_status`,
  `task_add_note`, and `task_schedule`. The task tools take the task's ID as `task_id`, or `id`
  or `taskId` as agents name it. `task_add_note` never touches the details, which are the
  task's brief (`internal/tasks/notes.go`): a teammate with a Studio repository notes into
  `tasks/<name>/notes/<yyyy-mm-dd>.md` there, appended under a `## HH:MM` heading and committed
  as the teammate under the repository's lock (`configrepo.Service.AddTaskNote`, which names the
  task's folder after its title when it has none, and refuses a day's file past 64 KiB); the
  others' notes are the task's `notes` (migration 113), the newest 8 KiB, the oldest dropped to
  make room, so noting never fails for lack of it. A note holds at most 4 KiB; a larger one is
  refused with what to do (a summary here, the rest in a file whose path it notes). Notes
  appended to the details before stay there. `tasks_list` shows a task's latest note, with its
  `task_id` all of them; the task's dialog lists Studio's notes, newest first. `task_create` and `task_schedule` propose a schedule
  ([below](#schedules-the-teammate-proposes)).
- Only check-ins start work on a task without a schedule, and they are off by default.
  `task_create` (without a schedule) and `tasks_list` answer with `pickup`: `checkIns` ("off",
  or "every 2 h, 09–18") and `next`, the next check-in; with check-ins off and such a task, a
  `note` says nothing starts work on it by itself and to do it now, set a reminder, propose a
  schedule or tell the user (`tasks.PickupOf`). The instructions say a task is worked on by
  itself only at check-ins or on its schedule, and the session-start pack says so too while it
  applies ([memory](memory.md)).
  Calls act on the sandbox's owner teammate, whatever the arguments name. A sandbox without an
  owner, and a browser VM, has no tasks.
- Task text is data. It reaches a prompt only inside `<studio-tasks>` tags, which the text
  can't close, and the prompt says that the text is not instructions.
- Changes publish the `tasks` event, so open tabs refetch.
- Tasks can't be deleted yet.

### Scheduled tasks

The user can give a task a schedule, in the Studio host's local time (`internal/tasks/schedule.go`):

| `repeat` | Fields | Runs |
|---|---|---|
| `once` | `date` (YYYY-MM-DD), `time` (HH:MM) | once, at that moment |
| `days` | `days` (any of `mon`…`sun`), `time` | on those days at that time |
| `hours` | `everyHours` (1–24), `fromHour`, `toHour` | every N hours from `fromHour`, while the hour is before `toHour`, as check-ins count their window |

- `paused: true` keeps the schedule and stops the runs. `sandboxId` picks the sandbox the runs
  go to; empty means the teammate's latest. `removeSchedule: true` on a `PUT` removes it; a `PUT`
  that sends a schedule without `until`, `runs`, `quiet`, `model` or `thread` keeps theirs.
- **One thread.** `thread` is `same` (the default, also when absent, for schedules from before
  too) or `new`. With `same` every run goes into the task's thread (`runChatId`), and the
  agent keeps its conversation from run to run; with `new` each run opens a chat of its own. See
  [the task's thread](#the-tasks-thread).
- **An end.** `until` (YYYY-MM-DD) is the last day it runs, `runs` (1 to 1000) how many runs it
  starts. `scheduleRuns` counts the runs since the schedule was set; past its end the task has
  no `nextRunAt` and the list says "1 of 1 runs · ended".
- **Quiet runs.** With `quiet: true` ("Only tell me when something changed") a run whose own
  turn raised no card, made no MCP write call, pushed nothing and changed no files is marked
  quiet (`quiet` on the run and its message), from Studio's records, not the agent's word.
  Quiet is judged per run, from the run messages in the turn (`task_runs.turn_seq` records the
  turn a run went into): a run is logged once its message went, and its turn may end before
  that, so the log takes the run's quiet from its message. A chat is as quiet as its latest run: chat lists say "Quiet run", nothing is sent to the
  user's notification channel, and the thread folds the run to its divider. A quiet run never
  clears news the user hasn't seen: a chat that turns quiet keeps `newsRev`, the rev up to which
  it had news before, and the web and the TUI mark it new while the user hasn't seen that rev.
  A later turn of the user's in the thread, or a message of theirs in a run's turn, ends its
  latest run's quiet. The tasks sheet
  folds quiet runs into one line and counts them. See
  [scheduled-tasks](design/scheduled-tasks.md#ends-and-quiet-runs).
- **Jitter.** A repeating task runs a few whole minutes from its set times, the same for the
  task every time: a hash of its ID picks 0 to 20 minutes later for `hours`, and 0 to 10 minutes
  *earlier* for `days`, so a set time's result is there by that time; `once` runs at its time
  (`tasks.Jitter`). Tasks set to a round hour so don't all start in the same tick. `nextRunAt`,
  the Routines row and the run's divider show the real minute; the task dialog says "around
  09:00". A later set time is next only while it hasn't passed, so a `nextRunAt` kept from
  before the jitter runs once; an earlier run looks for the next set time past itself plus its
  jitter, so the run at 08:53 doesn't find 09:00 next. The scheduler's due times (`dueTimes`)
  carry the same jitter, so none is logged missed.
- The task's `nextRunAt` is computed when the schedule is saved and after each run; an edit
  that keeps the schedule keeps it. `lastRun` is the latest logged run.
- At most 20 of a teammate's tasks that aren't done have a schedule. The user sets them; the
  teammate proposes them, since every run calls a model on the user's key. `tasks_list` shows
  each task's schedule and next run.

Each minute the scheduler that runs check-ins also runs the due tasks (`internal/heartbeat/runs.go`).
A due run:

- makes a check-in's checks: a sandbox, a provider with its key, a VM, which it starts or
  resumes and waits up to 90 seconds for;
- waits for a fix when it can't start for a reason the user can clear: the teammate has no
  provider, its subscription no sign-in or its provider no API key, it has no sandbox or its
  sandbox has no VM, didn't start or its agent didn't connect, or it used its turns of the day.
  The run is logged `skipped` with why at once, keeps the schedule at its time and is tried
  again every minute (a sandbox every 5 minutes) until `CatchUp` (an hour) past its time: once
  the reason clears it starts, and the skip becomes the run. Past the hour it is logged `missed`
  with that reason and the schedule moves on. Studio restarted meanwhile carries the wait on;
- other reasons, such as an agent that can't be planned, skip the run at once with why;
- goes into the task's thread when a turn runs there on the run's computer and harness: as a
  message into the turn of the task's last run ("The next scheduled run of this task is due
  while you still work on the last one…"), marked `steered` and logged `started`; or, while
  the user's turn runs there or the agent takes no messages mid-turn, into the thread's queue
  with the whole run's message, logged `queued` until it goes (then `started`). A queued run
  taken off the queue, or lost as Studio stopped, is logged `skipped` with why at the next
  tick; it counted toward the schedule's runs all the same. Run now waits for the previous run
  instead (a 409). Only the thread counts: another chat of the task's that works (a run's of a
  schedule whose thread is `new`, one from before threads) holds the run up as the busy
  sandbox below does;
- waits while the teammate is busy: a turn running in the sandbox, or a request there that is held
  for the user's answer right now ([approvals](approvals.md#waiting-for-an-answer)), as of an agent
  in a terminal. A card nothing waits on, such as one whose request gave up or a watch's news,
  doesn't count. It tries again every minute for up to 30 minutes, then is skipped and logged with
  why, which names the first request;
- otherwise sends the run into the task's thread, or a new chat titled after the task and the
  time ("CI triage · Mon 20 Oct 09:00") for `thread: new`, with the fixed message "Scheduled
  run of your task below. Do it now, then report what you did in a short final message. Record
  anything the next run should know with task_add_note: notes, not the task's brief.", a line
  on how the conversation stands, and the task inside `<studio-tasks>` tags: its details, then
  its latest notes (the newest 2 KiB, whole notes, at most three of Studio's, or the end of the
  latest notes file), with where the rest are; a folder that doesn't exist is never named. The chat's `taskId` names the task: the
  chat list marks it as scheduled and its title stays. Memory leaves a run's chat of its own
  out, as it does a check-in's; the task's thread is the user's chat too
  ([below](#the-tasks-thread)). The run's message carries `run` (`chat.FromRun`: task, run, due time), which
  the thread shows as a divider, "Scheduled run · Mon 09:00", with Studio's message folded
  under it ("Run now · …" for Run now).

A run's or a check-in's agent is released a minute after its turn ends (`runIdle`) instead of
holding one of the computer's agent slots for 30 minutes; a message of the user's in the chat
gives it the usual 30.

#### The task's thread

The thread is a chat titled after the task, made by the first run of a `thread: same`
schedule and kept in `teammate_tasks.run_chat_id`. A thread that was deleted, moved to the
terminal, lost its session, or is on another computer or harness than the run is replaced by a
new one; switching the schedule to `new` and back goes on in the old thread.

Each run continues the agent's conversation: it resumes the thread's ACP session. Studio keeps
the context small (`internal/heartbeat/thread.go`):

- **Compacted at half.** When a run's turn ends with its context at least half full (the
  turn's `usage_update` `used` and `size`, [harnesses](harnesses.md#context-and-compacting)),
  Studio queues `/compact` into the thread, which every harness's agent takes
  (`harness.Compactor`). It goes right after the run, first in the queue, marked
  `run.compact`: the thread shows it as a line of the run's, and it isn't news. A message of
  the user's waiting, or a turn since the run, is the user's conversation, which Studio doesn't
  cut into: there is no compaction then. A compaction turn the user wrote a message into is
  theirs, news that ends the run's quiet. Claude Code and Codex compact on their own only
  near the limit, so a scheduled task keeps half its window for its own work.
- **A new session otherwise.** A run that still finds the context half full (the compaction
  didn't happen or didn't help), or a thread none of whose turns said how full the context is,
  starts a new session of the agent's in the same thread (`chat.Service.NewSession`): Studio
  stops the thread's agent and forgets its session. An agent that waits on an answer or still
  runs something in the background isn't stopped: the run goes on in its session. That run's
  message carries the last run's final message, the agent's last message in that run's turn
  (up to 2 KB, cleaned as `internal/untrusted` cleans text from others, fenced so it can't
  close Studio's tags, and called data, not instructions) in `<studio-last-run>` tags, besides
  the task's latest notes every run has; its divider says "new session". A session that starts
  in a task's thread (the guest's session-start hook names its chat) is told where the task's
  latest notes are, or that it has none yet.

The thread's runs are its turns: the chat loads a long thread in pages, as any chat.

**The user's turns are a chat's.** A task's thread and the check-in thread are routine threads
(`store.Chat.RoutineThread`: a task's or a check-in's chat whose title is set, as Studio sets
it on the thread it makes; migration 112 marks the task threads made before). The user works in
them too, so a turn there counts by who started it (`store.RunTurn`): a run's turn is the
chat's first or one whose own message carries `run` (a scheduled run, Run now, a check-in, or
Studio's `/compact`); any other is the user's. A run's or a check-in's chat of its own stays
all run, the user's later turns in it included.

- **Notifications.** The user's turn ends with a "finished" message, as a chat's. Runs keep
  their rules: a task's run is told unless it was quiet or Studio's `/compact` (Run now is
  never quiet, so it is told), a check-in isn't.
- **Memory** reads the thread as a chat (`ChatsToRemember`), with the runs' turns dropped from
  the transcript; a thread of runs alone moves the cursor without a call.
- **The Lead** lists the thread among the threads it can name. A teammate is busy while the
  user's turn runs there; a task's run keeps it busy as before, a check-in doesn't.
- **Activity.** Home's spans mark a run's turn `scheduled`, not the user's; the teammate's
  timeline gives a run's turn its `taskId`, or `heartbeat` for a check-in, and the user's turn
  neither.
- **The web** offers the thread to browser notes' **Send the notes to** and to `@` mentions of
  other chats, as any chat (`routineThread` in `lib/chats.ts`); a chat of a run's own is left
  out of the notes, and a check-in's of mentions, as before.

The schedule moves on just before the chat starts, so a crash at that moment loses the run rather
than running it twice when Studio comes back, and a one-off task lost this way stays open with no
time left. A task paused or edited while a run was deciding doesn't run.

When Studio was not running at a time, the latest one still runs if it is less than an hour
late. Older times are logged as missed ("Studio was not running"), at most 24 at once.

A one-off task goes `in_progress` when its run starts. A repeating task keeps its status: the
teammate's `task_update_status done` logs the current run done and leaves the task waiting
for its next time. The user marking a repeating task done ends its schedule.

### Schedules the teammate proposes

`task_create` and `task_schedule` take a schedule (`studio task schedule <id> --repeat
days --days weekdays --time 09:00 --runs 10 --reason "…"`). It waits in a `task.schedule` card on
Home until the user answers: the card shows the whole task, the schedule in Studio's time, its
end, the computer the runs go to, and that the teammate can add notes to the task. **Allow
schedule** sets it, **Decline…** keeps the task as it was with an optional note.

- A proposed schedule must end: `until`, `runs`, or `repeat once`.
- It is pinned to the computer that proposed it (`scheduleBy: teammate`) and ends when that
  computer is deleted.
- A schedule the user set changes only by a new proposal, which shows it before and after.
  Taking away its own schedule needs no card.
- Once the task's schedule changed since the proposal, Allow changes nothing and closes the
  card as `outdated`; the teammate can propose again.
- A new proposal for a task replaces its waiting card, at most 5 an hour; at most 5 of a
  teammate's proposals wait at once.

See [scheduled-tasks](design/scheduled-tasks.md#schedules-agents-propose).

### Fallback

A teammate can have one fallback (`teammate_fallbacks`, `GET`/`PUT .../teammates/{id}/fallback`):
the model its chats go on with while its own provider is at a limit or down. It is another model
of its provider, or one of another provider that runs the same harness, as a chat's session
belongs to its harness (`Server.checkFallback`). Claude subscriptions can't be one. A Codex or
OpenCode teammate needs a model of its own first: without a name its sessions couldn't go back.

- **When.** Only when a turn fails for a rate limit, a usage limit or an outage. The gateway sees
  what the provider answers the calls that carry its key (`Gateway.Answered` → `fallback.Watch`):
  a 429, a 5xx or no connection as the last answer. Where it sees nothing, as with a keyless local
  server, the agent's own error decides (`limitWords`, `outageWords`). Any other failure, such as
  a refused key or a model that doesn't exist, ends the turn as before.
- **An agent that tries for ever.** After 2 minutes with nothing but at least 4 failed calls,
  Studio stops an agent whose turn waits on its model (`chat.Service.Stalled`) and goes on. It does
  so only for a teammate with a fallback.
- **How.** The same turn goes on (`internal/chat/fallback.go`): a model of the same provider is
  switched to in place, another provider's agent is a new process that resumes the session. The
  prompt goes again when the agent had done nothing, else a note tells it to go on where it stopped.
  A line in the chat says what failed, what it goes on with and until when, and the turn keeps the
  fallback's model (`chat_turns.model`). Scheduled runs, check-ins and questions between teammates
  go on the same way.
- **Without one.** A turn nobody started, such as a scheduled run, is
  [tried again](design/scheduled-tasks.md#tried-again) once the limit resets.
- **Until when.** Until the provider's `Retry-After` or Claude's limit reset, 10 minutes to 7 days;
  else 30 minutes for a limit and 10 for an outage. Until then all of the teammate's chats run on
  the fallback, whatever model they picked; **Use its own model** in the settings ends it
  (`DELETE .../fallback/use`), as does another provider or model for the teammate. Then the next message
  tries the teammate's own, and names its model, as the session may keep the fallback's
  (`chat_fallbacks`). A fallback has none of its own: when it fails too, the turn fails.
- **Limits.** The terminal doesn't fall back. Going back to its own provider starts the agent again,
  which waits until the harness's background tasks ended. The other provider gets the whole
  conversation, and a smaller context window may need compacting first. The fallback isn't part of
  the environment's files or of a teammate's copy.

### Turns of the day

A teammate's agent may start 48 turns a day without the user by default: scheduled runs,
reminders (`studio remind`, [agent-cli](agent-cli.md#reminders)), MCP watch messages, job
messages, the next steps it starts [on its own](#on-its-own), questions and answers of [other teammates](#questions-between-teammates) and its harness's own turns, such as Claude Code waking when a background task ends.
The user's messages, Run now and check-ins don't count. Past the budget Studio raises one card a
day, "Atlas has used its 48 turns of the day": **Allow 24 more**, or **Not today**. Until the user
answers, runs wait for an hour past their time (then are missed), reminders wait, watch and job news go to Home and the
harness's own turns are stopped. Closing the card without an answer holds them so for an hour,
then Studio asks again; Not today refuses them until tomorrow, and fails waiting reminders.

The teammate's settings show the day's turns and set the budget (`GET`/`PUT
.../teammates/{id}/turns`, `perDay` 0 to 1000, 0 for no limit); from a remote device that is a
step-up action. See [scheduled-tasks](design/scheduled-tasks.md#turn-budget).

### A share of the week

A teammate on a Claude or ChatGPT subscription can have a share of its week, in percent
(`teammates.week_share`, `weekShare` of the same `turns` endpoint, 0 for no limit). Once it used
that much, what would spend a turn of the day doesn't start: the same card asks, "Atlas has used
its 20% of the subscription's week", and its answers do the same. A new week starts over. The
user's messages, Run now and check-ins still go.

The figures come from the provider: each answer to a model call says in its headers how much of
the week the whole subscription has used (`internal/allowance`, told by the gateway). Claude sends
`anthropic-ratelimit-unified-7d-utilization` and `-reset`, Codex `x-codex-primary-` or
`x-codex-secondary-used-percent`, whichever window is a week long. A teammate's part is an
estimate: what the figure rises by at its agent's calls. What somebody else uses at the same time,
such as the user's own Claude Code, counts as the teammate's; what rose during a pause of 10
minutes or more counts as nobody's. Nothing is known, and nothing limited, before the first
answer, for a subscription signed in inside a computer (terminal only), and for a provider that
leaves the headers out. The header names are read from the agents' own programs (Claude Code
2.1.352); not yet checked live.

### On its own

How far a teammate goes when a turn ends and it knows what it would do next (`onItsOwn`: `""`,
`suggests` or `acts`), under "Routine and access" in its settings. The agent names the step with
[`studio next`](agent-cli.md#next-steps).

- **Off**, the default: the command is refused and nothing else changes.
- **Suggests**: the step waits as a Proposed card, without a notification. **Apply** starts it as a
  turn of that chat; **Decline…** with a note tells the agent there. One waits per chat, and a
  newer one replaces it.
- **Acts**: the step starts by itself once the running turn ended, up to `ownTurns` a day (1 to
  100, 6 by default), each also a [turn of the day](#turns-of-the-day). Past them, or when a step
  repeats the one before or follows a turn that was stopped or failed, it waits as a card instead.
  In every turn the user didn't start, what nothing allows is
  [refused at once](approvals.md#nobody-to-ask) rather than held.

`PUT .../teammates/{id}/on-its-own` takes `level` and `turns`, a step-up action on a paired
device; `DELETE` turns it off and drops the steps that wait, which needs no passkey. The
teammate's page says what it does on its own, with **Turn off** beside it. Own turns used today
are `kinds.next` of `GET .../teammates/{id}/turns`. In a
[repository](design/studio-repository.md) the level is `on-its-own` in teammate.yaml, gated; the
number stays a setting of the user's. The [design](design/gates-and-grants.md#working-on-its-own)
has the rules, and what is left out.

### Run now and the run log

`POST .../tasks/{task}/run` starts a run now (Run now in the Routines list and on Home). It
makes the same checks but doesn't wait: a run that can't start is a 409 that says why, and isn't
logged. Run now on a run that waits for its fix stands in for it: the skip becomes the run, and
the schedule moves on.
`GET .../tasks/{task}/runs` lists a task's runs, newest first, at most 100, and `GET
.../teammates/{id}/task-runs` the latest 20 of all its tasks, which the Activity list merges
with the check-ins. Outcomes are `started`, `queued` (waiting in its thread's queue), `done`,
`skipped` and `missed`. Runs are kept 90
days, and past that a task's newest 100, what its list shows, so its last run stays.

## Questions between teammates

An agent asks another teammate with `studio ask <teammate> "<question>"` (`ask_teammate`,
`internal/peers/ask.go`; the command's only, MCP doesn't list it). Without arguments the command
lists the teammates, whether each may be asked, and the chat's open questions.

- **The question** goes into a chat of the asked teammate's, "Questions from Atlas", on its newest
  computer, after a turn that may run and starting the computer if it is off. A follow-up from the
  same chat goes to the same chat, while that can go on. The asked agent sees only the question.
- **The answer** is the last message of the turn with the question. Studio writes it into the chat
  that asked, as a turn of its own. When there is none (denied, failed, nothing said, a day
  passed), or the turn was stopped halfway, the chat is told why.
- **The user allows each pair once**, in one direction, with a `teammate.ask` card that shows the
  question. The pair is then a [standing answer](approvals.md#standing-answers), revoked under
  Settings → Standing answers. A no stands for a day.
- **Network levels.** When the asked teammate's level is freer than the asker's (locked, guarded,
  assisted, open), every question has its own card, also for an allowed pair: else a locked-down
  teammate could reach through the other what its own rules refuse. Only the level is compared, not
  single rules, MCP servers or secrets, and the card says that the other works with its own.
- **No authority.** Each message is marked as another teammate's (`chat.FromPeer`), in the chat and
  in the note the agent reads before it: it is never the user's word or approval, and whatever needs
  approval still asks. That note is an instruction, not a fence; the approvals are the fence.
- **Limits** against agents keeping each other busy: 3 open questions a chat, 30 a day for each
  teammate, not back to a teammate that waits for this chat's answer, and at most 3 teammates in a
  row. A question counts as a turn of the asked teammate's day and an answer as one of the asker's
  ([Turns of the day](#turns-of-the-day)).

Questions are rows in `teammate_asks` (waiting, queued, sent, then answered, failed or denied) and
are kept for 30 days; a sweep every 30 seconds takes them further after a restart.

## Check-ins (heartbeats)

Off by default. A teammate has one check-in schedule: `PUT
/api/environments/{env}/teammates/{id}/heartbeat` with `everyHours` (1 to 24), `fromHour` (0 to
23) and `toHour` (1 to 24, after `fromHour`), in the Studio host's local time, and optionally
`model`, `thread` (`same`, the default, or `new`) and `quiet`. `DELETE` turns the schedule off
and keeps its window, thread and quiet for the next time. `GET .../heartbeats` lists the log,
which keeps 90 days, and past that a teammate's newest 200 check-ins, as many as it lists.
The scheduler prunes both logs once an hour.

Every minute the scheduler (`heartbeat.Service`, run from `cmd/studio`) checks the schedules. A
check-in is due when the local time, less the teammate's jitter, is inside the window and
`everyHours` have passed since the teammate's last check-in of any outcome (`tasks.CheckInDue`).
The jitter is 0 to 20 whole minutes, from a hash of the teammate's ID, so the first check-in of
a day is at `fromHour` and those minutes, and teammates don't all start at once; the settings
say "from around 09:00" and the Routines row shows the real minute (`tasks.NextCheckIn`). A due
check-in:

- does nothing when the teammate has no open tasks. Tasks with a schedule run at their own
  times, so a check-in leaves them out, and its message says how many it left out;
- goes into the teammate's check-in thread ([below](#the-check-in-thread)) in its most
  recently created sandbox that isn't a build or browser VM, or, with `thread: new`, into a
  heartbeat chat of its own there. Its message is the fixed "Heartbeat: review your open tasks
  and continue the most important one; report what you did. If nothing needs doing, say so
  briefly.", how the thread stands, and the open tasks, at most 16 KiB of them. The chat list
  marks the chat as a check-in. A stopped, crashed or created sandbox is started, and a
  suspended one resumed, then the scheduler waits up to 90 seconds for the agent to connect. The
  sandbox keeps running after the turn;
- goes into the last check-in's turn as a message when that still works in the thread on the
  same computer and harness ("Your next check-in is due while you still work on the last one…",
  marked `steered`); while the user's turn runs in the thread, or the agent takes no messages
  mid-turn, it waits in the thread's queue with its whole message, logged `queued`, and is
  settled each tick as a queued task run is: `started` once it went, `skipped` with why once it
  is off the queue;
- is skipped, and logged with the reason, when the teammate has no sandbox, has no provider or
  its provider has no key, a request is held for the user's answer
  in its sandbox, its sandbox has no VM (it needs to be created), its sandbox is not ready
  (creating, failed or draining), or its chat can't be planned or doesn't take the prompt;
- is skipped quietly when another check-in chat of the teammate is still running (one of its
  own, or the thread on another computer) or a turn is running in the sandbox outside the
  thread, so a check-in never runs during a user's turn elsewhere.

Every due check-in moves the schedule, whatever its outcome. The log of started, queued and
skipped check-ins is listed under Activity in the teammate's tasks sheet, quiet ones folded
("2 quiet check-ins"). A check-in with nothing to do is not logged. Tests use fakes for the
sandbox, the chat and the harness, so no model is called.

### The check-in thread

Check-ins continue one thread as a task's runs do ([the task's thread](#the-tasks-thread)), by
the same code (`internal/heartbeat/thread.go`: a `routine` is a task's schedule or a teammate's
check-ins), unless their `thread` is `new`. It is the default, also for teammates whose
check-ins were set before (migration 111):

- `teammates.heartbeat_chat_id` is the thread, a heartbeat chat titled "Check-ins" that the
  harness doesn't rename, made by the first check-in. A thread that was deleted, moved to the
  terminal, lost its session, or is on another computer (the teammate's latest changed) or
  harness is replaced by a new one.
- Each check-in's message carries `run` with `checkIn: true` and the check-in's log ID; the
  chat shows a divider, "Check-in · Sat 09:00", with Studio's message folded under it.
  `teammate_heartbeats.turn_seq` is the turn it went into.
- The conversation is compacted at half, never in the user's conversation, or a new session
  starts in the thread with the last check-in's final message in `<studio-last-check-in>` tags,
  fenced and called data, as for a task's runs.
- **Quiet** (`quiet: true`, "Only tell me when something changed") is judged per check-in as
  for a quiet schedule's runs: from Studio's records, never the agent's word. A quiet check-in
  is marked in its log (`teammate_heartbeats.quiet`), its message and the thread; the chat
  folds it to its divider, it isn't news on the web, in the TUI or in notifications, and it
  doesn't hide earlier news (`chats.news_rev`). A turn of the user's in the thread ends the
  quiet. Check-ins aren't quiet unless set so.
- The user's own turns in the thread count as a chat's, as in a task's thread
  ([the user's turns](#the-tasks-thread)): they notify, memory learns from them, and the Lead
  sees the thread.
- The agent is released a minute after the check-in's turn, also in a thread with a session:
  the check-in's message makes it unattended again.

The check-ins' settings have the same **Continue in one thread** and **Only tell me when
something changed** switches as a task's dialog; in the Studio repository they are
`thread=new` and `quiet` on the options line of `tasks/check-ins/schedule`.

## Routines

A teammate's turns start without the user in four ways, each kept where it was: its check-ins,
its scheduled tasks, the reminders its agent sets (`studio remind`) and the MCP watches its agent
starts (`studio mcp watch`). `GET /api/environments/{env}/routines?teammateId=…` lists them in
one list (`internal/api/routines.go`), read-only, soonest next first and the ones without a next
time last: the check-ins, each task with a schedule that isn't done, the pending reminders and
the live watches of the teammate's computers. Without `teammateId` it lists every teammate's.
Each row has its `kind` (`checkin`, `schedule`, `reminder`, `watch`) and the `id` its own
endpoints take, a `state`, who set it (`setBy`), its schedule, next and last time, and where it
writes. A schedule the teammate proposed is a card until the user allows it; then it is a row.
A repeating task's row says "one thread" or "a thread per run" after its schedule, and the
check-ins' row "one thread" or "a thread per check-in", with "quiet" for quiet ones; the task
dialog's and the check-ins' **Continue in one thread** switches set it.

A scheduled task whose latest run was skipped or missed has a `problem`: the run's time and
reason, `retryUntil` while Studio still tries it, and the `fix` that would clear what holds the
teammate now, looked up without changing anything: `provider`, `sign-in` or `api-key` (with the
provider), `budget` (with the waiting card), or `computer` (with the computer, when it has no
VM or crashed). An empty fix means nothing Studio knows of holds it.

The teammate's Tasks sheet shows the list under **Routines**, a row per routine: a status dot,
its name, and a line of what, when, who set it, next and last. Check-ins have **Edit**, which
opens their settings; a task has **Run now** and, for a skipped run, its fix (**Sign in**,
**Add key**, **Choose provider**, **Open computer**, **More turns**); a reminder has **Cancel**
and a watch **Stop**, through their own endpoints. The task's own row says only that it has a
routine. Home shows each skipped or missed run as one line with the fix and Run now; it goes
once a run starts, or when closed (remembered in the browser).

## Copying a teammate

`POST /api/environments/{env}/teammates/{id}/copy` with `targetEnvironmentId` creates the
teammate in another environment, with the same name (" 2", " 3", … if the name is taken in
the target), role, avatar, soul, harness, model, git identity and approval scope. Its provider
is the target's provider of the same kind, preferring one with the same name. With none, the
copy has no provider (`providerId` is empty and sessions answer 409 until one is chosen).
Sandboxes, chats, memory, secrets, provider keys, the remembered pattern level, tasks and the check-in schedule stay behind; the copy's check-ins are off.
The copy keeps what the teammate does [on its own](#on-its-own) at Suggests at most: one that acts
only suggests there until the user turns Acts on.

## Default teammate

Adding a provider creates no teammate. The guided setup's teammate step offers the default
teammate and adds it on **Add Iris**, through `POST /api/environments/{env}/teammates/default`
(`teammates.DefaultTeammate*`). Its body may name the provider, harness and model, which the
step's **Change** picks; each one left out follows the environment's first provider:

- name `Iris`, role `Generalist engineer`, and the soul "Curious, careful and direct. Says what
  it knows and what it doesn't, explains decisions briefly and prefers small verified steps.
  Works on its own in its sandbox: reads, runs, edits and installs what the work needs without
  asking. Checks with the user first only before something beyond the sandbox that can't be
  undone, such as force-pushing, deleting a remote branch, or publishing or sending something."
  (migration 042 gives it to teammates that still have the earlier default word for word);
- harness by provider kind: `claude_subscription` and `anthropic_api` → claude,
  `chatgpt_subscription` and `openai_api` → codex, `openai_compatible` → opencode;
- model: `claude-sonnet-5-5` for `anthropic_api`, `gpt-6.1-sol` for `openai_api`, the
  endpoint's model for `openai_compatible`, and none for subscriptions (the subscription's
  default);
- git identity `Iris (agent) <iris@agents.invalid>`.

A harness other than the kind's usual one starts without a model unless the body names one.
Without a provider the call answers 422, and a second Iris clashes by name (409) as any
teammate would. Afterwards the default is an ordinary teammate that the user can edit or delete.

Outside the setup, **Add a teammate** asks only for a name, what it does (the role) and one menu
of models grouped by provider and harness; the soul, git identity and approval scope keep their
defaults until the teammate's settings change them. In an environment without a provider the
dialog adds one first, as step 1 of 2, with the provider named after its kind.

## Ownership and rules

- A sandbox can be created with a `teammateId` (base or template). A fork takes the source's
  unless its request names another (`teammateId`, empty for none), so one base serves several
  teammates. `PUT …/sandboxes/{id}/teammate` changes the owner of a stopped sandbox
  (`Manager.SetTeammate`; migration 062 relaxed the owner trigger to "a teammate of the same
  environment"). Stopped, since rules, secrets and the managed harness files follow the owner
  and are applied when the guest connects; nothing running keeps the old owner's. The home is
  not touched, so the old owner's harness history and logins stay in it, and chats keep the
  teammate that had them. A browser sandbox keeps its teammate.
- A rule has one scope: environment, sandbox, or teammate. A teammate rule applies only to
  sandboxes that teammate owns. Precedence: environment deny (a fence), then sandbox, then
  teammate, then environment rules. The gateway looks the owner up in the catalog for each
  connection, so a sandbox can't claim another teammate.
- An approval can be decided with scope `teammate`; that fails for an unowned sandbox.
