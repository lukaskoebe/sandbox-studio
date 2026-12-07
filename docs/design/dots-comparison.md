# What OpenAI's dots does that Studio doesn't

Status: findings, nothing built (2026-12-07).

OpenAI's dots are always-on agents in ChatGPT. Each user has a primary dot with its own cloud
computer and browser, which the user reaches in ChatGPT, Slack, by text or by voice. It works
towards the user's goals around the clock, delegates to background agents, and acts within
rules the user writes. This compares it with Studio, capability by capability, and says what
Studio would need for each gap.

Sources, read on 2026-12-07: the announcement (introducing-dots, 2026-09-29, updated
2026-11-03), the safety write-up, "Bringing dots to more people" (2026-12-02), and the dots
docs at learn.chatgpt.com/codex/dots (tasks and memory, controls, channels, computers and
apps). Parts of two docs pages came through only as a summary; those points are marked (s).

## Summary

Studio already has most of what dots' agents do: computers that keep their state, a browser
with live view, takeover, comments and credential fills the model never sees, memory, MCP
connectors, schedules, check-ins, an activity view, approvals and a phone client. What it lacks
is mostly around the agent, not in it:

1. **One agent that delegates on its own.** Lead plans, but every plan waits for approval as
   it stands, and Lead can't do work itself.
2. **Rules in the user's words, checked by a reviewer, for every kind of action.** Studio's
   rules are patterns per kind (network, browser, MCP tools), and the AI reviewer only judges
   network requests.
3. **Starting work from events, and agents proposing their own wake-ups.**
4. **Reaching the user when no Studio page is open:** phone notifications, a messaging channel,
   voice.
5. **Running while the user's computer is off.** Studio runs on the user's own machine.

1–3 fit Studio's principles and are worth building. 4 and 5 run into two of Studio's declared
non-goals (messaging channels, cloud hosting) and need your decision first.

## Capability by capability

| dots | Studio today | Gap |
|---|---|---|
| A primary dot that takes a project and splits it among background agents, which report back | Lead writes the day, answers questions and drafts plans (messages to teammates) that Studio sends once you approve them; teammates each have computers, and tasks fork per task | Lead can't dispatch on its own within rules, can't do work itself, and doesn't watch the delegated work through to a result beyond follow-ups |
| Its own cloud computer and browser, state kept between uses, open it to watch, **Take over** / **Return control** | Computers (microVMs) with persistent disks; the browser VM with live view and takeover | None |
| Annotations: select part of a page or file, comment, send it to the dot | Browser comments ("left comments reach any agent"), diff comments, Send to | None |
| Website sign-in through a private form, saved logins reused after confirmation, values never in the model's context | `fill_credential` with an approval card, values scrubbed from what the agent reads; the vault's placeholders swapped at the gateway | None. Wallet-style checkout is out of scope |
| The user's laptop as a second computer, paired with **Allow**, revocable, subject to a local sandbox | Computers run on Studio's host only. Remote stage 3 lets a laptop's TUI and CLI use a remote Studio, not lend the laptop as a computer | A computer on another machine (see stage 3) |
| Runs while the user's computer is off | Runs while Studio's host is on | Only by putting Studio on an always-on machine; cloud hosting is a non-goal |
| Parallel threads, each visible, with follow-up instructions | Many teammates and computers in parallel, each chat visible | None |
| Saved schedules (action, timing, time zone, end date, which changes notify, where results go) under **Scheduled** (s) | Teammate task schedules with Run now, check-ins (heartbeats) within hours, Lead's standing orders | No end date or "notify only on change"; agents can't propose schedules (deliberately: each run costs a model call on your key) |
| "Decides when to pause and wake up to continue" without a fixed schedule (s) | A teammate can't schedule itself | Wake-ups an agent proposes, within a budget (stage 1) |
| Event monitoring: respond to events in a connected service, such as a new bug report (s) | `studio wait` and pushed checks and comments reach the agent that pushed; nothing starts work from an outside event | Event triggers (stage 1) |
| Proactive research in the background, read-only, enforced in code, private notes | Check-ins work on open tasks with full tools | A read-only run kind (stage 2) |
| Notes about preferences, decisions and ongoing work, separate from chat memory; resettable per dot; no described way to view or edit them, nor conflict handling | Memory with private and shared scopes, browsable and editable, consolidation, conflicts, suggestions; souls; export and import | None; Studio is ahead here |
| 4,000–10,000+ plugins, permissions per app, read without send | MCP servers from templates, the registry or JSON, brokers for local ones, companions, sign-ins, per-tool Allow / Review | The catalogue is the registry plus our templates; no gap in kind |
| Custom rules: a plain-language action plus one of **Take action without asking**, **Take action when you say so**, **Ask before taking action**, **Hand off to you**; can't lift built-in confirmations | Pattern rules per kind: network allow/deny and security levels, browser action patterns, MCP tool policies | Rules in plain language across kinds, and the two missing outcomes ("when you say so", "hand off to you") (stage 1) |
| Auto-review: a separate system checks each step that could affect accounts or share information against instructions, rules and safety requirements, and tells the dot why when it blocks | The AI reviewer in the `assisted` network level; every other decision is the user's | The reviewer for browser actions, MCP calls, messages and pushes (stage 1) |
| Sharing rules: health data only to a named recipient, other personal data to classes of recipient | Secrets go only to their hosts; nothing classifies what an agent sends | Part of the reviewer's prompt; no separate system |
| Monitoring that pauses work and shows a warning when the dot acts outside instructions | Approvals; the user stops a chat | A monitor, later: the reviewer covers the actions that matter |
| **Pause** / **Resume** the main task; stopping doesn't undo; activity per task | Stop a chat; Home, Activity, Lead's day | Pause and resume of a teammate's work as one action (small) |
| Reach it in ChatGPT (desktop, web, mobile app), Slack, Teams, iMessage/RCS texting, voice calls, CarPlay; its own email address coming | The web UI, the desktop app, the TUI, the phone over remote access | Channels are a non-goal (stage 4) |
| The dot messages you with progress, questions and decisions, wherever you are | System notifications in the desktop app; on a phone only while a Studio page is open (no web push, by design) | Notifications while closed (stage 4) |
| Data: business content not trained on; personal plans opt out | Everything stays on your machine; model calls go to the providers you set up | None; Studio is ahead here |

## What we'd build

### Stage 1: a primary agent within your rules

- **Rules in your words.** One rule list per environment (and per teammate). Each rule is a
  sentence ("never email customers", "pushes to main need me") with one of four outcomes:
  allow, allow when I asked for it in this task, ask me, hand it to me. Existing pattern rules
  stay as the fast path, and a rule in words never lifts Studio's own required approvals
  (credential fills, host-only actions, step-up).
- **The reviewer for every kind.** The network AI reviewer becomes one reviewer that sees an
  action (a browser click or fill, an MCP call, a message to a teammate, a push), the task's
  instructions and the rules in words. It allows, asks you, or blocks and tells the agent why.
  Its decisions keep **Revert**, as network ones have. "Allow when I asked for it" needs the
  task's own words, which Studio has for chats and tasks.
- **Lead dispatches.** Lead's plans go out without approval when the rules allow messages to
  those teammates; otherwise they wait as today. Lead follows each delegated task to a result,
  using the follow-ups it has, and reports in its day. Lead gets no computer of its own (decided
  2026-12-07, see below).
- **Wake-ups and events.** A teammate proposes a schedule or a one-off wake-up ("check the CI
  at 15:00"); you approve it on a card, once per task, and a budget per teammate caps the runs.
  Event triggers start a task run on things Studio already sees: a check finished, a comment on
  a pull request, a new issue on a forge Studio polls, an MCP server's notification. Schedules
  get an end date and "tell me only when something changed". The first piece is built: `studio
  mcp watch` ([mcp-scripting.md](mcp-scripting.md#watches)).

Effort: large, mostly the reviewer and the rule model. It touches the approvals,
network, browser and MCP gates, so it should be its own design first.

### Stage 2: background research that can't act

- **Read-only runs.** A run kind for check-ins and schedules in which Studio, not the prompt,
  holds the agent to reading. MCP tools without a read-only hint wait as reviews. Browser
  actions other than open, snapshot, scroll and read are denied, and pushes are refused.
  Network writes are a weak spot: Studio sees only the traffic it intercepts, so other HTTPS
  can't be told apart from reads. A read-only run would allow only intercepted hosts.
  It saves what it found as notes in the teammate's memory.

Effort: medium.

### Stage 3: your laptop as a computer

- A computer on another machine: the guest agent runs in a microVM on the laptop (msb runs on
  macOS and Linux), and the laptop pairs with Studio like a remote device, over the remote
  listener. Studio's gateway, approvals and secrets stay on the host; the laptop's VM reaches
  the network through Studio. "Use my laptop's files" is a folder the user shares into that VM.

Effort: large. It's worth it only if you work across two machines often.

### Stage 4: reaching you anywhere (needs your decision)

- **Phone notifications while no page is open.** Web Push needs the phone maker's push service
  (Google's or Apple's), an outside party. The payload can be encrypted end to end, so it
  sees only the timing and size of a notification, not its words. The alternative is a push
  server you run yourself (ntfy and the like), which needs its own app on the phone.
- **A messaging channel.** With companion programs, a WhatsApp, Signal or Telegram bridge can
  already run in a broker. A channel would let Lead message you there and take your answers,
  including approvals, as dots does with texting. That reverses the "messaging-channel
  integrations" non-goal, and an approval by message needs the same care as one from a phone
  without a passkey.
- **Voice.** Speech to text and back, on the host (Whisper-style models) or through the
  provider's voice API. Calls in the app first, a phone line much later, if ever.
- **Always on.** Studio on an always-on machine, such as a small home server, with remote
  access. That's docs and a check of the install on such a machine, not cloud hosting.

## Decisions for you

1. **Which stages to build?** My recommendation is stage 1, then stage 2. Stage 3 only if you
   often work on two machines.
2. **Lead with a computer?** Lead has none on purpose. Giving it one makes it a true primary
   agent, and turns every Lead plan into actions that need the rules of stage 1.
   **Decided (2026-12-07): Lead gets no computer.**
3. **Messaging channels and phone notifications:** keep the non-goal, use Web Push with
   encrypted payloads, or allow one messaging channel through a companion bridge?
4. **The reviewer's model and cost:** it calls a model on each reviewed action. The
   environment's utility model, as for network reviews, with a daily cap?

Also decided on 2026-12-07: MCP scripting and `studio mcp watch`
([mcp-scripting.md](mcp-scripting.md)) are the first piece of stage 1's wake-ups and events.
Studio calls a read tool on the host and wakes the chat that asked when its answer changes, as
Lead's plans send messages; the schedules, budgets and other event triggers come later.
