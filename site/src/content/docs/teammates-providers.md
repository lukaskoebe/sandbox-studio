---
title: Teammates and providers
description: Configure an agent identity and connect it to an API key or a subscription.
---

A teammate is an agent identity in one environment. It has a name, role, avatar (a drawn pixel sprite, which a new teammate gets from its name until you pick another, or the initials, a shape or an emoji), optional Markdown **Instructions**, the agent it runs (Claude Code, Codex or OpenCode), provider, and a Git name and email under **Commits as**, or **Use my git identity** to commit as you do on the Studio machine. Its **Default model** is the one its terminal sessions use, and its check-ins and scheduled tasks unless you pick another for them; **Also offered in chats** lists other models of its provider that a chat, the check-ins or a task's schedule can pick instead. **Also runs on** adds [other agents](#several-agents) for its chats. **Thinking level** sets how long its agents think before they answer; a thread can have its own, in the same menu as its model. **New rules cover** sets the scope its approval cards preselect: only the computer that asked, all its computers, or every computer in the environment.

One teammate can own several computers. A computer's teammate is picked when it is created or forked, and changes later in the computer's **Details** tab: choose **Change…** in its **Teammate** row while the computer is stopped. The new teammate's rules, secrets and harness settings apply from its next start, while its home, with the harness history and logins in it, stays as it is.

![The Teammates page listing each teammate's name, agent, provider, model, state and the identity it commits as](../../assets/screenshots/teammates.jpg)

## A teammate's page

Each teammate is listed under **Teammates** in the sidebar, where a word says what it is doing or a number how much waits for you. Its threads are listed under its name; on hover, its row has a terminal button and **+** for a new thread. **All teammates**, at the end of the group, opens the list of all of them, [Lead](../lead/) first, with what each is doing or what keeps it from starting, and **Add a teammate**; **+** beside the **Teammates** heading adds one too.

The teammate's page starts on its desk. The bar at the top says what it does after its name, such as *working on 2 chats* or *idle since 10:42*, and what keeps it from working, such as **No provider**. Below:

- **Needs you**: what waits for you, as the same cards as on Home, each with its answer.
- **Proposed**: the changes it suggests to its settings, such as a network rule. It doesn't wait on them, and you get no notification.
- Its browser while it browses, with **Watch**.
- Its threads as one list, newest first, grouped by what needs you: **Needs you**, **Working** (its agents in terminals too) and **Earlier**. Each row has the thread's title, one line of where it stands and when; a thread that waits for you says for what, such as *Asks to run make test*, and a dot marks one with something you haven't seen. The thread at work shows its last lines under its row, with **Open thread** and **Stop**. Up and Down move between the rows, and right-click opens the thread's menu.
- Its computers, each with **Terminal**, **Browser** and **Files**, and **Another computer**. A computer that is off says **Off** and has **Start** (**Resume** for a suspended one); its **Terminal** and **Files** start it too and open once it is up. On a phone they are a line of names above the threads.
- **Lately**: what it learned, with **Forget**, its tasks added and done, and its work in terminals, each in a short row.

The box at the bottom sends a **Thread**, a message that starts a thread on the computer named under it; a **Task**, which goes on its task list and which it starts on right away; or **Teach**, a fact for its memory without a thread. The three sit side by side under the box, and the button says what happens: **Send**, **Add task** or **Remember**. After a Teach the box goes back to Thread. When the teammate offers more than one model, or runs on several agents, the box also picks what the thread runs on.

Open one of its computers and it shows beside the desk, with its terminal, its browser, a preview of what it serves, its files, its changes and its details (see [the computer's screen](../sandboxes/#the-computers-screen)). The layout switch at the right of the top bar gives the page to the desk (**Desk only**), to both, or to the computer (**Computer only**). Open a thread to go on with it; the chat takes the desk's place, and the teammate's name in the bar at the top, or Esc, returns to the desk. With the computer's screen folded to a strip, a computer that is off has a power button at the top of the strip that starts it without unfolding.

## A teammate's settings

Choose the caret beside the teammate's name in the bar at the top, then **Settings**, or search for *Iris's settings* with ⌘K. The settings are a list of rows, each saying what it is set to and opening to edit it:

- **Profile**: Identity, Model (the provider, agent and models), Commits as, and Instructions.
- **Knowledge**: [Memory](../memory/), with **Learn from its chats** and **Tidy every night**, Tasks, and the [Studio repository](#the-studio-repository).
- **Network**: New hosts (its [network level](../network/#security-levels)), **New rules cover** (whether a rule made on one of its requests starts with only the computer that asked, all its computers, or every computer in the environment), and Rules.
- **Routine and access**: Check-ins, [Turns of the day](#turns-of-the-day), [Browser](../browser/), Secrets, and Copy to another environment.

Changes save as you make them: a field saves once you pause typing, and when you close the settings. A change that can't be saved yet, such as an empty name, says so, and closing asks first. **Delete Iris** is at the bottom. **← Iris** above the title, Esc, or the browser's back button returns to where you opened the settings from, such as a thread. ⌘K also finds each row by what it holds, such as *stealth*, *soul* or *check-ins*.

![Ada's settings: Profile, Knowledge, Network, and Routine and access](../../assets/screenshots/teammate-settings.jpg)

### When a teammate proposes new instructions

A teammate can propose new **Instructions** for itself when it learns something lasting about how you like to work, such as a habit you keep correcting. Nothing changes until you agree: a card on Home under **Needs you** says *Iris wants to change its instructions*. **Review** opens it with Iris's reason and the change, word by word: removed words struck through, added ones marked. **Apply** keeps the change, **Edit first** lets you rewrite it (Apply then reads **Apply with my edits**), and **Decline…** takes an optional note that Iris reads. If you changed the instructions yourself after Iris proposed, applying the proposal would undo your change, so the card says it can't be applied as it is: its changes are then the ones against your instructions as they are now, **Edit first** lets you combine them, and **Ask Iris again** declines it with a note of what changed. **Ignore** under **⋯** closes it without a note. Iris has one proposal waiting at a time: a newer one replaces the card. Saved instructions take effect from Iris's next session, as an edit in its settings does, and Activity lists each proposal with what you decided.

Task notes and facts about a project don't go into the instructions: Iris keeps those in [memory](../memory/).

To use the same teammate in another environment, choose **Copy to another environment**. The copy keeps its name, role, avatar, instructions, agent, model, git identity and approval setting; its computers, chats, memory, secrets and keys stay behind.

### Several agents

A teammate can run on more than one agent at the same time, such as Claude Code with an Anthropic key and Codex with a ChatGPT subscription. In its settings, open **Model** and choose **Add another agent** under **Also runs on**: pick the agent and provider, its model, and other models to offer. The model menu under a thread's box then lists the models by agent, and two threads can work on the same computer with different agents.

An open thread can change its agent too: pick a model of another agent in the same menu, while the thread isn't working. A line above the box says where your next message goes. With that message the new agent gets the conversation so far, condensed, with the last plan and the state of your git repositories, so its AI provider sees them too. The thread marks where it changed, such as *Now on Codex*. When you go back, the first agent continues where it was and hears what happened since. While an agent still runs something in the background, end that first; jobs that Studio runs go on.

The agent at the top stays the default. The terminal, check-ins, scheduled tasks, questions from other teammates and the [fallback](#fallback) use only that one. A Claude subscription signs in inside the computer and runs no chats, so it can't be added here.

### The Studio repository

Each teammate has one, unless you untick **Keep a Studio repository** under **Knowledge → Studio repository**: a git repository the teammate's computers clone at `~/studio`, for its notes, projects and one-off reports. Studio checks every push and answers with what to fix, such as a file in the wrong folder, a broken link or a commit not made as the teammate. Two computers that push different files are merged by Studio. What a turn leaves unpushed is saved to a branch of its own, `wip/<chat>`, never to main.

**Open the files** shows the repository: its folders, a report rendered with its links and pictures working, a file's **Source** and **History**, and who made each commit (the teammate, Studio or you) with the chat it came from. The branch menu at the top opens a `wip/` branch.

The teammate is told that `~/studio` is its own place, beside the project in `/workspace`: lasting work of its own goes in `projects/<name>/`, a one-off report in `one-time/<date>/`, and its notes on a task in `tasks/<name>/notes/<date>.md`, one file a day, which Studio commits for it when it notes something on a task.

With the repository on, its memory can move there too: see [Memory in the repository](../memory/#memory-in-the-repository).

#### Settings in the repository

**Move settings into the repository**, under **Knowledge → Studio repository → Its settings**, writes the teammate's settings as files, and from then on the files decide:

| File | What it holds |
| --- | --- |
| `soul.md` | its instructions |
| `teammate.yaml` | role, models, network level, browser switches, memory switches, git identity |
| `tasks/<name>/task.md` | a task: title, status, due date, the model its runs use, and its details |
| `tasks/<name>/schedule` | when the task runs: a cron line such as `30 7 * * 1-5`, and options such as `until=2027-06-30 runs=20 jitter=5m`; `thread=new` gives every run a thread of its own |
| `tasks/check-ins/schedule` | its check-ins: a cron line such as `0 9-17/2 * * *` (every two hours from 9 to 17), and options `model=`, `quiet`, and `thread=new` to give every check-in a thread of its own |
| `network/rules.yaml` | its lasting allow and deny rules |
| `browser/rules.yaml` | what its browser may do on a site without asking or never, and which fields are sensitive; there is no file without a rule |

The settings pages still work: a change you make there is a commit by you, and Studio refuses one the checks would refuse, as it does a push. A file on main that Studio can't apply, such as a schedule past the limit of 20 scheduled tasks, is named under **Its settings** with why; Studio keeps what it ran before and tries again with every change. Name, picture, provider, approval setting and turns of the day stay in the settings only, and so do rules for one computer, rules that expire and the AI reviewer's. When you answer a teammate's network request with a lasting allow or deny **for the teammate**, the rule goes into `network/rules.yaml` as your commit, with the request's id in an `Approval:` line; if the file can't take it, the request keeps waiting and Studio says why. A lasting answer to a browser request goes into `browser/rules.yaml` the same way. Removing such a rule under **Standing answers** is a commit of yours too. Answers you gave before are moved into the file by Studio. A schedule only a cron line can say, such as *at 07:30 on weekdays*, shows in Routines and the task dialog in words, with the file to change it in.

The teammate may edit a task's `task.md` and push it, except the title and details of a task you made: those it proposes, as below, and the card shows the change. Its status and due date, and all of its own tasks, stay its to change. **Always approve** on such a card merges it and lets the teammate change your tasks without asking from then on; each change still shows in **Activity** as *Always approved*, with the change. Turn it off, or on, under **Tasks** in the teammate's settings; `teammate.yaml` keeps it, so the teammate can't turn it on itself. Everything else above is yours to approve: the teammate pushes its change to a branch `propose/<name>`, and a **Proposal** card on Home shows each file as what it means: a schedule as a sentence with its next runs, rules as a list, instructions word by word, `teammate.yaml` as the settings it changes, anything else as a diff. **Merge** checks the change again and merges it as you, and Studio applies it. **Decline…** takes a note; the branch stays. A proposal that a newer change to main has overtaken says so and can't be merged. On a paired phone, merging asks for your passkey first. `studio soul propose`, `studio task schedule` and `studio suggest` for its own lasting rules make these branches for it.

**Move back to the database…** makes the settings pages decide again, with the settings as the files last said; the files stay as notes.

#### What waits, and what was decided

In the checkout, `~/studio/live/approvals/<kind>/open.md` (`network`, `mcp`, `browser`, `git`, `proposals`, `other`) lists the teammate's requests that wait for you: what, since when, whether something is held for your answer and until when, and the file and command that would settle it for good. Studio keeps the files current while the computer runs; they are never committed, and a push that has them is refused.

`activity/<yyyy-mm>.csv` keeps one row per decision on the teammate's requests: when, what, which computer, the decision, how long and for whom it holds, who decided, your note, and the commit of a lasting answer. Studio commits the day's rows once a day, and the teammate can't change the file. **Download CSV** on the **Activity** page saves a month of it, including the rows not committed yet. Cells that a spreadsheet would take for a formula start with an apostrophe.

#### Artifacts

The pages, markdown, SVG, pictures, CSV tables and JSON the teammate writes under `one-time/`, `projects/` and its task notes are its **artifacts**. Ask for an artifact, a report or a chart, and the teammate writes it there and pushes it; a teammate without a Studio repository says it needs one. When a turn pushes one, a card with a live preview shows under the turn; **Open** shows it in the **Artifacts** tab beside the chat, which lists this chat's artifacts or all the teammate's. Every commit that changed one is a version: pick one, switch between **Rendered** and **Source**, and **Compare** two (pages side by side, markdown word by word, tables by row and cell). **Full view** adds the list of versions beside it. Versions only on a `wip/` branch are marked unpushed.

A page runs in a sandbox on an address of its own: its scripts run, but it has no cookies or storage, can't reach Studio or the internet, and only loads its own files and the stylesheets and libraries Studio offers (Chart.js, D3, Mermaid, Papa Parse). A link to another of its files opens that file after you click it; any other web or mail link asks you first and opens in a new tab. A page that tries to move to another address is stopped, and Studio says so. The line under it says when links don't resolve. **Download** in its menu saves a page as one HTML file, with its stylesheets, scripts and data written in; opened from your disk, it still reaches no network.

## Choose a provider

Studio supports these providers:

| Provider | Harnesses |
| --- | --- |
| Anthropic API key | Claude Code, OpenCode |
| OpenAI API key | Codex, OpenCode |
| OpenAI-compatible endpoint | Codex, OpenCode |
| Claude subscription (Pro, Max, Team) | Claude Code, in the terminal only |
| ChatGPT Plus/Pro subscription | Codex |

An OpenAI-compatible endpoint needs a base URL and a model; a key is optional. Use `https://` for a hosted service, or `http://` for a server on the Studio machine, such as `http://localhost:11434/v1`, or on your local network. Saving opens that port to the environment's computers, and each connection still asks until a rule allows it. Over plain `http://` on the local network no key is sent. The model field suggests the models the endpoint lists. If you choose Codex, the endpoint must support the OpenAI Responses API.

Tick **The model can see images** if the endpoint's model takes images. It starts off, because many local models read text only. While it is off, the teammate is sent no images: notes you pin on its browser go as text alone, and a chat refuses an attached image with a message that says why.

**Context window** is how many tokens the endpoint's model takes, filled in from what the endpoint lists where it can. With it, OpenCode and Codex compact a long chat on their own and the chat shows how full the [context](../chat/#context-and-compacting) is; without it they do neither.

### A Claude subscription: terminal only

A **Claude subscription** runs Claude Code in the computer's terminal, and you sign in there, in Claude Code itself. There is nothing to paste into Studio, and Studio never holds the sign-in: Claude Code keeps it on that computer ([the one exception](../secrets/#the-one-exception)).

- **Its teammates are terminal only.** Studio can't start a turn with a sign-in it doesn't hold, so they get no chats, check-ins, scheduled tasks or reminders. The teammate's page is its computer's terminal, which starts Claude Code. The button with the picture, at the right of the top bar, opens a panel beside it: what needs you, the pictures of the conversation, the computer's sign-in, and what Studio still does (network rules and approvals, git review, the browser, MCP servers and secrets; memory recalls, and learns once [Studio's own model](#studios-own-model) is set).
- **Names and pictures.** A session's tab has the title Claude Code gives the conversation; double-click it for a name of your own. Pictures you paste, and those Claude Code looks at or makes, are listed in the panel. In the terminal, a picture's file name or `[Image #1]` is a link that shows it.
- **New session**, beside the sessions, starts Claude Code once more, with a fresh context, in a terminal tab beside the one that runs, or a plain shell. The **+** at the teammate in the sidebar and on a phone do the same. To pick up an older conversation, type `/resume` in Claude Code.
- **Reaching Anthropic.** Adding the teammate offers, checked, to let its computers reach `api.anthropic.com` and `claude.ai`: Claude Code talks to Anthropic directly, and Studio can't look inside these connections. The two rules are on **Network**, to remove ([threat model](../threat-model/#anthropics-hosts-are-a-channel-studio-cant-watch)).
- **Signing in.** The first time, a strip above the terminal lists the steps: **Open sign-in page**, sign in and choose Authorize, then paste the code into the terminal. Studio doesn't see or keep the sign-in.
- **One sign-in per computer.** Each computer signs in once; a fork starts signed out. The teammate's settings list each computer's sign-in, with **Sign out on its computers**.
- **When it ends.** A card on Home says when a computer's sign-in ends within three days, or ended, with **Open terminal**.
- **Want chats too?** Choose an Anthropic API key, or another provider, under the teammate's **Model**. The sign-in on its computers stays until you sign out.

claude.ai's connectors are off in these computers; Claude Code's Remote Control is left as Claude Code has it.

A Claude subscription added before this, whose sign-in Studio holds, keeps working and is listed as **Claude subscription (held by Studio)**. A notice above the providers offers **Switch**: Studio deletes the sign-in it holds, and the provider's teammates become terminal only. This older way goes before 1.0.

### ChatGPT subscription

A ChatGPT Plus/Pro subscription signs in from the provider dialog: Studio runs Codex's own login in a short-lived VM and keeps the sign-in on the host; computers get placeholders only. Open the sign-in page, enter the code the dialog shows, and sign in. Studio notices when you're done; there is nothing to paste back.

ChatGPT takes that code only if device code login is on in its security settings; in a workspace, an admin allows it. If the page asks you to turn it on, or shows no field for the code, choose **Sign in without a code**. Sign in as usual. The browser then ends on a page that doesn't load, whose address starts with `127.0.0.1` or `localhost`: copy that address and paste it into the dialog.

A teammate whose provider still needs its sign-in or key can't start agents. Its **Sign-in needed** or **Key required** badge, next to its name, opens that provider's dialog; its settings offer **Sign in…** (or **Add key…**) under **Provider**; and a message it can't start a thread for says why, with **Fix it in AI providers**.

### Logins on this machine

If Claude Code, Codex or opencode is signed in on the machine Studio runs on, the setup and **Settings → AI providers** list it under **On this machine**:

- **Use Claude subscription** adds a Claude subscription; each computer signs in on its own. **Use ChatGPT subscription** opens the provider dialog with the kind chosen. Studio never copies the machine's login, because a copied login that refreshes first signs the machine out. For ChatGPT, the dialog names the account Codex is signed in with, so you can sign in with the same one.
- **Import keys…** lists the credentials opencode stores. Anthropic and OpenAI API keys can be imported one by one; they're sealed in Studio's vault like a typed key, and opencode keeps its own. opencode's subscription sign-ins can't be imported; **Sign in** adds the matching subscription instead.

Until you choose one of these, Studio only checks that the CLIs' files exist and reads nothing in them.

![Settings → AI providers showing configured API-key providers](../../assets/screenshots/providers.jpg)

Add or rotate provider keys under **Settings → AI providers**. The key remains in Studio's host-side vault; the guest receives a placeholder, which Studio substitutes only for the provider's bound API host. Provider keys are managed with the provider: the [Secrets](../secrets/) page lists them, marked as provider keys, but changes them only here.

### Studio's own model

**Settings → AI providers → Studio's own model** is the small model Studio calls for its own work: memory's learning and tidying, the Assisted network reviewer, the Lead's day summary and MCP tools' sentences ([what goes to your AI provider](../network-and-privacy/#what-goes-to-your-ai-provider)). **Automatic** takes the provider of your oldest teammate that has one; **Off** turns that work off, so memory only recalls and Assisted asks like Guarded; or choose a provider. A Claude subscription can't be it.

### Model prices

**Settings → AI providers → Model prices** sets what Studio's own model calls cost (memory, the network reviewer, Lead), in US dollars per million tokens. A model listed there takes that price instead of Studio's own; a model Studio knows no price for, such as an OpenAI-compatible endpoint's, is capped by a number of calls a day until it has one. Subscriptions stay capped by calls. A price is $0.01 to $1,000 per million tokens. A price for a model none of your providers calls is kept, and marked as changing nothing.

## Default teammate

Adding a provider adds no teammate. The guided setup's **Teammate** step offers one named Iris, a generalist engineer, and adds it when you choose **Add Iris**. Iris runs on your first provider: Claude Code with an Anthropic key or a Claude subscription, Codex with an OpenAI key or a ChatGPT subscription, or OpenCode with a custom endpoint. **Change** picks another provider or model first. Iris commits as `Iris (agent) <iris@agents.invalid>`, and is an ordinary teammate: you can rename, edit or delete it.

## Start a teammate session

1. Add a provider and enter its API key, or sign in with a subscription.
2. Choose **+** next to **Teammates**, give the teammate a name, optionally what it does, and pick its model: the menu lists each provider's models by agent. Its instructions, who it commits as and its approvals keep their defaults until you change them in its settings. In an environment without a provider, the dialog first asks which AI runs it and adds that provider, as step 1 of 2.
3. Choose **Give Iris a computer** on its page, or create a computer and pick that teammate.
4. Write to the teammate on its page: that starts a thread, a chat. See [Chat](../chat/).
5. To use the harness's own interface instead, choose **Continue in the terminal** in the menu of the thread's title in the top bar. Studio opens the harness in a new terminal session on the computer's **Terminal** tab.

The provider key must be bound to the correct API host, and the computer must be running. A computer without a teammate still has a terminal, but it cannot start an agent session or use a teammate's memory or browser. Git in it works through the configured forges, and commits use the name and email set in git on the computer running Studio, if it has them.

Studio sets up the harness inside the computer. The teammate's name, role, and instructions appear in its managed instruction file. The harness configuration uses the provider placeholder; it does not contain the real key. Changes to the teammate instructions take effect on the next session start.

## Tasks and check-ins

The teammate's tasks, under **Tasks** in its settings (or ⌘K, *Iris's tasks*), list the work it should do. A task has a title, optional details in Markdown, and an optional due day. You add, edit, and mark tasks done; the teammate can add tasks to its own list while it works.

Check-ins are off until you turn them on in the teammate's settings. With check-ins on, Studio gives the teammate a chat turn every few hours, during the hours you pick, whenever it has open tasks. The turn runs on the teammate's most recent computer, in its check-in thread, titled **Check-ins** and marked **Check-in**: every check-in continues that thread and the teammate's conversation in it, with a divider such as *Check-in · Sat 09:00*, so it knows what the last check-ins did. As with a task's runs, Studio compacts the conversation when it gets half full or starts a new session in the same thread with the last check-in's report, and a check-in due while the last one still works goes into it as a message. Turn off **Continue in one thread** in the check-ins' settings to give every check-in a thread of its own, and turn on **Only tell me when something changed** so a check-in that did nothing you need to see folds to its divider and isn't news, as a quiet run is; the thread is then labeled **Quiet check-in**. A deleted thread, one you continued in the terminal, or one on a computer that is no longer the teammate's latest is replaced by a new one at the next check-in. If that computer is stopped, Studio starts it for the check-in, and it keeps running afterwards. While check-ins are off, nothing starts work on a task without a schedule by itself, and the teammate is told so when it adds one, so it does the work at once, sets a reminder, proposes a schedule or tells you instead of leaving it there.

A check-in that can't run is listed under **Check-ins and runs** in the teammate's tasks with the reason: the teammate has no computer, its provider has no key, approvals are waiting on its computer (news, such as a watch's, doesn't count), or its computer isn't ready.

A task can also get a schedule of its own in its dialog: once at a day and time, on some weekdays at a time, or every few hours inside a window. At each time Studio sends the run into the task's thread on the teammate's latest computer, or the one you pick, and the chat list marks the thread as scheduled. If the teammate is busy then, the run waits up to 30 minutes; if the task's last run is still working in the thread, the new run goes into it as a message, or waits in the thread's queue, instead of waiting for the computer. If it can't start for a reason you can fix, such as a provider that needs a sign-in, a computer that didn't start or the turns of the day used up, Studio tries again every minute for an hour and starts it as soon as the reason is gone; after the hour it's marked missed. Every run continues the same thread and the teammate's conversation in it, so it knows what the last runs did. Each run starts with a divider, such as *Scheduled run · Mon 09:00*, with Studio's message to the teammate folded under it. When a run leaves the teammate's context half full, Studio compacts the conversation right after it, and if that doesn't make room, the next run starts a new session in the same thread with the last run's final message; the teammate keeps what later runs should know in the task's notes, and every run gets the latest of them. Notes stay apart from the task's details: with a Studio repository they are files there, otherwise the task's dialog lists them under **Notes**, newest first, and Studio keeps the newest 8 KiB. Turn off **Continue in one thread** in the task's dialog for a schedule whose runs should each start afresh in a thread of their own. A deleted thread, or one you continued in the terminal, is replaced by a new one at the next run. You can write in the thread too, and your own messages there count as in any chat: notifications of finished work include them, the teammate learns from what you said, Lead sees the thread, and browser notes and **@** mentions can reach it; the same goes for the check-in thread. Check-ins leave scheduled tasks to their own runs. When the teammate offers more models than its default, **Model** picks the one each run starts on, such as a smaller model for a routine sweep; the check-ins have the same choice in the teammate's settings. Its schedule, next run and **Run now** are in **Routines**, above the task list. Runs, including the skipped and missed ones, are listed under **Check-ins and runs**.

Repeating schedules and check-ins don't start exactly on the hour, so that teammates set to the same hour don't all start at once. A time on set days starts up to ten minutes *before* the time you set, so its result is there by then; every few hours and check-ins start up to twenty minutes after the hour. The minutes are the same every time for a task or teammate: the dialog says *around 09:00*, and **Routines** and the run's chat show the real time, such as *08:56*. A one-off schedule runs at its time.

A schedule can end: under **Ends**, pick **On a day** for its last day, or **After a number of runs**. The task list then says how far it got, such as *3 of 5 runs*, and *ended* once it is done; the task stays for you to schedule again.

Turn on **Only tell me when something changed** for a schedule whose runs are often uneventful, such as an inbox sweep. Studio marks a run quiet when it raised no card, made no change through an MCP server, pushed nothing and changed no files, judged from what Studio saw rather than from what the teammate says. In the task's thread a quiet run folds to its divider, which opens it. A quiet run doesn't mark the thread unread, nor hide what an earlier run brought that you haven't seen yet; the thread is labeled **Quiet run**, and the task list folds quiet runs into one line and counts them.

### Routines

**Routines**, at the top of a teammate's tasks, is one list of everything that starts its turns without you: its check-ins, its scheduled tasks, the reminders it set itself and the watches it started on an MCP server. Each row has a dot for its state, its name, and a line that says what it does, when, who set it, and when it runs next and last ran, such as *every 4 h, 09:00–18:00 · set by you · next 14:00 · last: started 10:00*; a repeating task's line also says whether its runs share *one thread* or get *a thread per run*, and the check-ins' line whether they share *one thread* or get *a thread per check-in*, and whether they are *quiet*. Each has its action: **Edit** for check-ins, **Run now** for a scheduled task, **Cancel** for a reminder and **Stop** for a watch. A schedule the teammate proposes shows here once you apply it.

A scheduled run that couldn't start says why in its row, with what fixes it: **Sign in**, **Add key**, **Choose provider**, **Open computer** or **More turns**. Home shows it too, as one line with the fix and **Run now**, until a run starts or you close the line.

A run that started and then failed because the AI provider was at a limit or down is tried again by itself: one to six minutes after the limit resets, or a few minutes after an outage, up to six times. Each chat picks its moment at random, so that they don't all start at once. A line in the thread says when. The same goes for check-ins, reminders and the news of background jobs. Write in the thread or pause the schedule to call it off; if the next scheduled run comes first, that one does the work. Your own messages and **Run now** aren't tried again.

### When a teammate proposes a schedule

A teammate can propose a schedule for one of its tasks, for example when you ask it to check something every morning. Nothing runs until you agree: a card on Home says *Iris wants to run “Triage the queue” on a schedule*. **Review** shows the whole task, the schedule in this Studio's time, when it ends, the computer it runs on, and that Iris can add notes to the task, which each run reads. **Apply** sets it; **Decline…** takes an optional note that Iris reads. A schedule Iris proposes always ends, by a day or a number of runs, and runs only on the computer that proposed it: deleting that computer ends it. Iris can't change a schedule you set; it can only propose a new one, and the card shows the schedule before and after. If you change or remove the task's schedule after Iris proposed, the card says it can't be applied as it is: **See both** shows the schedule now beside the proposed one, and **Ask Iris again** declines it with a note of what changed.

### Fallback

**Fallback** in a teammate's settings names the model its chats go on with while its own provider is at its rate or usage limit, or down: another model of that provider, or one of another provider that runs the same agent (Claude Code, Codex or OpenCode). The fallback never changes a chat's agent; you can, in [its model menu](#several-agents).

The turn that failed goes on by itself, and a line in the chat says why, with what and until when. Until then the teammate's other chats use the fallback too. **Use its own model** in the settings goes back at once. Other failures, such as a wrong key, don't switch.

The other provider gets the whole conversation and bills you for it. The terminal doesn't fall back.

### On its own

A turn often ends with your teammate knowing what it would do next. **On its own**, in its settings, says what becomes of that:

- **Off**, as every teammate starts: it starts nothing itself.
- **Suggests**: it may propose one next step per chat. The step waits on Home, marked **Proposed**, without a notification. **Apply** starts it in that chat; **Decline…** takes a note for your teammate. Nothing runs until you apply it.
- **Acts**: the next step starts by itself once the turn before it ended, up to a number of own turns a day that you set (6 by default). They also count toward its [turns of the day](#turns-of-the-day). Past them, or when a step repeats the one before, it is proposed to you instead.

At **Acts**, Studio doesn't wait for you while you aren't there. In every turn you didn't start, such as a scheduled run, a reminder or a step of its own, a request that nothing allows is refused at once and kept for you. Home shows them as one line, *Refused while Iris worked on its own: 3 requests*; open it to allow one for the next time. As soon as you write in the chat or work in the computer's terminal, requests wait for you as usual.

Acting on its own gives a teammate no new access: your rules, reviews and proposals stay as they are, and it can't change this setting itself. It does work on its real files, so look at its changes as you would after any turn. **Turn off**, on the teammate's page, ends it at once and drops the steps that wait. A copy or an import of a teammate that acts only suggests, until you turn **Acts** on there.

### Turns of the day

Scheduled runs, reminders the teammate sets itself, messages from its watches and background jobs, [next steps](#on-its-own) it starts itself, and turns its agent starts on its own all start work without you. A teammate may start 48 such turns a day; your own messages, **Run now** and check-ins don't count. Past that, a card says *Iris has used its 48 turns of the day*: **Allow 24 more** lets it go on, **Not today** holds the rest until tomorrow. Until you answer, its runs (for up to an hour) and reminders wait; closing the card keeps them waiting for an hour, then it asks again. **Turns of the day** in its settings shows today's count and changes the number; 0 means no limit.

For a teammate on a Claude or ChatGPT subscription the same setting takes a **share of the subscription's week**, in percent. Once the teammate has used about that much of the weekly allowance, its agent starts nothing more without you until the week ends, and a card asks whether it may go on. The provider says how much of the week the whole subscription has used; what it rises by while the teammate works counts as the teammate's, so the figure is an estimate and includes what you use at the same moment.

## Replace em dashes

If you don't like the em dashes (—) agents write, turn on **Replace em dashes in what teammates write** under **Settings → General**. It is off by default and applies to every teammate of this Studio. New text then gets a plain hyphen instead: "fast — and small" becomes "fast - and small", and "10—20" becomes "10-20".

It covers:

- files a teammate writes or edits with its own tools
- the message of a plain `git commit -m`, and the title and text of `gh pr` and `gh issue`
- pull requests, comments, reviews and tasks it makes through Studio, facts it remembers, and its questions to other teammates
- calls to [MCP servers](../mcp-servers/) that write something. If such a call waits for you, its card shows the changed text, so you approve what is sent.

Studio changes the call instead of refusing it, and tells the teammate when it changed a file or a command. Text that was there before stays as it is, and so do searches, web addresses, the names of the files it opens, and an em dash alone in quotes, such as `"—"` in code.

It doesn't cover:

- what a teammate says in a chat
- other shell commands, and files that commands or scripts write
- memory pages, and instructions a teammate proposes for itself
- MCP servers set up inside a computer rather than in Studio

It works with Claude Code, Codex and OpenCode. Claude Code takes a change of the setting while it runs. Codex and OpenCode take it when they next start; a new terminal session or a restart of the computer does that.

## Questions between teammates

A teammate can ask another one with `studio ask`: "Ask Nova whether staging is migrated." The
question goes into a chat of the other teammate's, called **Questions from Atlas**, and its answer
comes back into the chat that asked. Both show who wrote them, and neither counts as your word or
approval: whatever needs your approval still asks you.

The first time, a card on Home shows you the question. **Allow** lets that teammate ask that other
one from now on, in this direction only; **Deny** takes a note and stands for a day. Allowed pairs
are listed under **Settings → Standing answers**, where you can revoke them.

If the other teammate's [security level](../network/) is more open, each question asks you, as the
other can reach what the asking one may not. Studio compares only the level. The asked teammate
also works with its own MCP servers, secrets and memory, and what it knows can be in its answer, so
think about what it has before you allow a pair.

A chat can have 3 questions open, and a teammate can ask 30 a day. Questions and answers count
toward the [turns of the day](#turns-of-the-day) of the teammate that reads them.

## Ownership and deletion

Teammate rules apply only to the computers that teammate owns. A teammate with computers cannot be deleted until those computers are deleted or given another teammate on their **Details** tab. Deleting a teammate also removes its teammate-scoped network rules.
