# Design notes

Design notes written while building Studio. They record what was considered and decided, and
why, at the time they were written; most also say what was built and where the build differed.
They may be out of date: for how Studio works now, read the
[developer documentation](../README.md), and for how to use it, the
[user documentation](https://lukaskoebe.github.io/sandbox-studio/).

| Note | About |
|---|---|
| [agent-work-and-review.md](agent-work-and-review.md) | Agents' own schedules and reminders, background jobs in view, readable MCP calls, suggested changes, the teammate desk |
| [apps.md](apps.md) | Small tools a teammate writes, runs in its computer and keeps up to date, opened from Studio |
| [chat-mode.md](chat-mode.md) | Chats with an agent over ACP: turns, permissions, undo, the side panel, the terminal handover |
| [connected-studios.md](connected-studios.md) | Using the Studios on your other computers from the one in front of you: stage 1, over SSH, is built |
| [credentials.md](credentials.md) | Short-lived credentials issued through the tools' own credential helpers (AWS first) |
| [forge-reviews.md](forge-reviews.md) | A teammate drafting pull request reviews that post only after approval |
| [fork-merge.md](fork-merge.md) | Merging what changed in a fork back into the sandbox it came from |
| [gates-and-grants.md](gates-and-grants.md) | One wait and one decision for every kind of approval, kept answers, `unknown: ask \| deny` |
| [git-remotes.md](git-remotes.md) | GitHub, HTTPS and SSH git remotes behind git review |
| [mcp-research.md](mcp-research.md) | Research for MCP servers Studio owns: the protocol, the registry, harness locks, OAuth |
| [mcp-scripting.md](mcp-scripting.md) | `studio mcp` commands, rate limits and watches over MCP tools |
| [mcp-servers.md](mcp-servers.md) | MCP servers Studio owns: remote servers, broker VMs for stdio servers, the call gate |
| [memory-links.md](memory-links.md) | Memory pages that link to each other, backlinks, the index and the `~/memory` folder |
| [remote-access.md](remote-access.md) | Using Studio from a phone or another computer: TLS listener, pairing, passkeys |
| [scheduled-tasks.md](scheduled-tasks.md) | Tasks that run on a schedule, quiet runs, schedules agents propose |
| [session-lines.md](session-lines.md) | Home's chart of what each computer did over time |
| [studio-repository.md](studio-repository.md) | A teammate's durable state as a git repository: memory, notes, schedules, artifacts |
| [teammate-computer.md](teammate-computer.md) | A teammate's page as a conversation beside their computer |
| [tui-frame.md](tui-frame.md) | The terminal UI's frame: sidebar, thread and computer |
| [tui-home-panes.md](tui-home-panes.md) | The terminal UI's Home as a sidebar and a pane (replaced by tui-frame.md) |
| [tui-sessions.md](tui-sessions.md) | Sessions on the terminal UI's Home (replaced by tui-frame.md) |
| [tui-visual.md](tui-visual.md) | Colour, cards and pictures in the terminal UI |
| [ui-style.md](ui-style.md) | The web app's visual style: tokens, shared primitives, the Pixel and Quiet looks |
