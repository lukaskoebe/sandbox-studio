# A teammate and their computer (design)

Status: building (2026-10-24), on branch `h-teammate-computer`. Chosen from the hierarchy mockups
(round 3, mock H, `bin/hierarchy-ui/h-computer.html`; write-up in
`bin/hierarchy-ui/notes/round3-h.md`).

The teammate's page had five tabs (Conversation, Tasks, Memory, Browser, Settings) and a rail, and
each of the teammate's sandboxes had a page of its own with chats, terminals and reviews as tabs,
three side panels and a status bar. A chat had a third page. Three levels for one teammate, and the
sidebar mirrored them as a tree: teammate, sandbox, session.

H makes the sandbox a device instead of a level. A teammate's page has two parts: the
conversation with them on the left, and their computer on the right, drawn as one screen with a
bezel. Chats are threads inside the conversation. Tasks, memory and settings are in a profile
that opens from the name. A plain sandbox is the same screen at full width.

## Two levels

There are two: **teammate (or plain computer) → thread**. Everything else is a state of the same
page, kept in the URL as search params so Back, Forward and links work.

On a wide screen the page has three states (mocks J2 and J3 of the 2026-11-14 hierarchy round):

- **Home**: no thread and no tab. The home takes the page: the Now card on top (what waits for
  you, what it works on), then the threads, newest first, with the teammate's
  computers as stacked cards beside them; the screen is folded to a rail. A phone has no rail,
  and the cards come before the threads (mocks R1 and PA, 2026-11-15/16).
- **Desk**: no thread, a tab open. The computer takes most of the page and the home is a panel
  beside it, with the threads in brief and the computers. Expand goes
  back to the home, Fold leaves the computer the page.
- **Thread**: the conversation on the left, the screen on the right unless folded.

The rim of the rail, the desk's panel and the conversation is one drag: a little out of the rail
opens the desk, past the panel's minimum the screen takes the page, past its maximum it folds
again. The page has no header (Q3, 2026-11-16: the avatar and name twice, one under the other,
was one too many); the crumb's teammate menu has Profile, Threads and Settings.

The sidebar lists each teammate's live threads and the latest others under it, not its
computers; every computer is on Environment › Computers, and the breadcrumb names the computer
a thread or the desk shows as a chip after the crumbs.

| Param | Values | Default |
|---|---|---|
| `thread` | a chat ID | none: the teammate's home |
| `computer` | a sandbox ID of the teammate | the thread's sandbox, else the one worked in last, else the first |
| `tab` | `terminal`, `browser`, `preview`, `changes` | `terminal` (`browser` while the teammate drives it and nothing else was picked) |
| `term` | a terminal session name | `main` |
| `fold` | `1` | in a thread the screen is shown; with no thread and no tab it is folded (the home) |
| `full` | `1`: the screen takes the page, the conversation is a strip | side by side |
| `profile` | `settings`, or the `tasks` or `memory` sheet over them (`open=` a settings card); the old `card` opens `settings` | closed |
| `review` | an approval ID, on `changes` | the oldest waiting push of the computer |

Esc closes a sheet, the settings or a menu first, then leaves the thread.

A plain computer's page, `/sandboxes/$id`, takes the screen's params (`tab`, `term`, `review`),
and `from=setup` for the way back to the guided setup. Its terminal sessions are a panel beside
the screen, folded until opened. The address of a teammate's computer redirects to the
teammate's desk with `computer=` (and `tab=terminal` unless it names a tab or a chat), and the
old workspace address,
`/sandboxes/$id/work`, to the screen on the tab its link named.

## Where every piece goes

| Today | In H |
|---|---|
| Teammate header: avatar, name, role · harness · presence, Wake, Readiness, ⋯ | Gone since 2026-11-16: the presence word and what keeps it from working are the home's Now card, Settings is in the crumb's teammate menu (a Profile card was there too until 2026-11-17; its identity line now heads the settings). Readiness problems also show above the composer. Wake is the bezel's power button. Copy and Delete are at the settings' foot. |
| Tabs Conversation / Tasks / Memory / Browser / Settings | Conversation is the page. Browser is a screen tab. Tasks and Memory are rows of the settings, which open them as sheets. `/teammates/$id/{chats,tasks,memory,settings,browser}` redirect to the matching params. |
| The conversation's flat turn list | Home lists the chats as thread cards grouped by day (title, an "on docs-site" chip for another computer, the last answer, the number of turns and the state), with the small events between them: learned facts, tasks, terminal summaries, check-ins. Opening a card opens the thread. |
| Rail: Now, Computer card(s), Earlier chats, Knows, Check-ins | Now is the presence word and the working card. The computer *is* the screen. Earlier chats are the cards. Knows and Check-ins are in the settings. |
| Composer modes Message / Task / Teach, New chat, sandbox picker | One composer. At home it starts a new thread on the computer shown; in a thread it replies (or queues while a turn runs). Teach is the composer's; New task is also in the settings' Tasks row. |
| Waiting for you (approval cards) | A compact row each at the end of home: the kind's tile, what is asked, where and how long ago. Answer opens the card in place; Review opens a push on Changes and a memory conflict in its sheet. Inline in the thread that asked, too. |
| Sandbox page header: owner / name, state pill, Wake, Checkpoint, ⋯ | Bezel: the tabs, power and ⋯; the top bar's layout switch folds the screen or gives it the page (enlarge and fold were on the bezel until 2026-11-21). The computer's name, status dot and switcher (forks indented under their source) are in the breadcrumb row: the "on …" chip on a teammate's page, the computer crumb on a plain one. The bezel had a switcher too until 2026-11-15; two switchers for one computer were one too many, and the bezel's was cut to "sh…" on phones. |
| Sandbox ⋯ menu, details pill, Checkpoint button, status bar | The computer menu (⋯): name, template, size and uptime; CPU and memory meters; Checkpoint now; History and checkpoints; Fork; Merge into …; Rebase; Resources; Connections; Export; Another computer; Suspend or Resume; Delete. Ports are a chip on Preview; the ID and generation are in History. |
| Workspace tab strip (chat, terminal and review tabs) | Chats are threads. Terminal sessions sit behind a `main ▾` chip on the Terminal tab (new shell, close); a thread's Continue in the terminal opens the teammate's harness in one. Reviews are on Changes. |
| Side panels Browser / Connections / Files | Browser is a tab. Files and changes are on Changes, under any waiting push. Connections opens from ⋯ as a side sheet. |
| Previews dropdown | The Preview tab: the framed app with a port chip, Open in a new tab, Open fresh. Hidden while previews are off, unless a link asks for it (`?tab=preview`), when it says previews are off and offers to turn them on. |
| Chat page `/chats/$chat` | Redirects a teammate's chat to `?thread=`. Its header actions (open in terminal, delete) move to the thread header's ⋯. |
| Merge banner | Above the display, on the screen of the fork. |
| Sidebar tree: teammate → sandbox → sessions, New chat, All chats | Search; Home; Teammates (avatar, name, one status word or waiting count, and under each its live and latest threads; on hover `>_` and + for a new thread); Your computers (plain sandboxes with a status dot); Environment (Computers, Network, Secrets, Memory, Activity); footer Settings, version, theme. New chat becomes the home's composer; All chats stays reachable from Home. |

Iris without a computer gets a dashed screen, "Iris has no computer yet", with *Give Iris a
computer*. A stopped computer shows a dark glass screen with Start (and the checkpoint it keeps).
A computer that is creating shows its progress on the screen.

## Components

- `components/computer/screen.tsx`: the bezel, tabs and display; hosts `terminal.tsx`,
  `browser-window.tsx`, `chat/preview-panel.tsx`, `git-review.tsx` and the changes and files of
  `chat/workspace-panel.tsx`.
- `components/computer/computer-menu.tsx`: from `sandbox-options-menu.tsx`, `sandbox-details.tsx`
  and `sandbox-usage.tsx`.
- `components/computer/terminals.tsx`: the session state and the chip, from `sandbox-workspace.tsx`.
- `components/computer/changes.tsx`: the Files tab, and the Changes tab: waiting pushes, git's
  view of each repository (`git-changes.tsx`), and what the thread changed. Files was a chip of
  Changes until the feedback of 2026-11-12 split them. A file Files can't show has Download
  twice on purpose: in the header, where every file has it, and as a button in the body, which
  otherwise says only that the file can't be shown.
- `components/teammate/page.tsx`, `home.tsx` (Now card, cards, events, waiting, composer),
  `thread.tsx` and `profile.tsx` with its `tasks.tsx`, `memory.tsx` and `settings.tsx`.
  `header.tsx` went with Q3; its presence line is the Now card's.
- `components/column-page.tsx`: the title row and centred column of Home and every settings
  section, without a rule under the header, as here.
- `sandbox-workspace.tsx`, `sandbox-page.tsx`, `sandbox-usage.tsx`, `browser-panel.tsx`,
  `teammate-conversation.tsx` and the teammate subroutes are gone; `teammates/$id/$view`
  redirects the old tabs.

## Risks

- The terminal and the live browser sit in a column about 55 % wide that can fold or take the
  page: both must
  refit on resize (xterm's fit addon runs on a ResizeObserver; the browser view scales).
- Terminals stay mounted while another tab is shown, so switching keeps scrollback and the
  connection; switching computers remounts them.
- e2e specs that walk the old tabs and the sandbox page change with it.

## Phases

Phases 1 to 3 are done.

1. The screen, the computer menu and the teammate page with search params; redirects.
2. The plain sandbox page as a full-width screen; the sidebar.
3. Settings and Home brought to the same look.
4. e2e specs, `docs/frontend.md`, the user docs and the changelog.
