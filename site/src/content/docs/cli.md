---
title: Command line
description: Drive computers, ask a teammate and answer approvals from a shell or a script.
---

`studio <command>` talks to the Studio that is already running on this machine. It covers the
daily loop for scripts and quick work: list and start computers, ask a teammate, answer
approvals, save checkpoints. For a keyboard UI, use the [terminal UI](../tui/); for everything
else, the browser.

```sh
studio ls
NAME          STATUS   TEAMMATE  TEMPLATE  UPTIME
api           running  Finn      go@2      2h 14m
docs-site     stopped  Iris      node@3    –

studio ask api "Why does the login test fail on CI?"
chat q3k9w1m2a7b4c
› Run pnpm exec playwright test e2e/login.spec.ts
The session cookie is set after the first navigation in fixtures.ts, so a fast page…
```

## Commands

| Command | Does |
|---|---|
| `studio ls` | Lists the computers. |
| `studio show <computer>` | Shows one computer: status, teammate, template, resources. |
| `studio start <computer>` | Starts a computer, or resumes it when it is suspended. |
| `studio stop <computer>` | Stops a computer. Its disks stay. |
| `studio suspend <computer>`, `studio resume <computer>` | Suspends a computer with its memory, and resumes it where it was. |
| `studio create <name>` | Creates a computer and waits until it runs. `--teammate Finn` gives it an owner, `--template node@3` starts from a template, `--cpus` and `--memory` (in GiB) size it, and `--no-wait` returns once Studio has accepted it. A template sets the resources, so `--cpus` and `--memory` don't go with `--template`. |
| `studio fork <computer> <name>` | Forks a computer into a new one with a copy of its disks, and waits until it runs, unless `--no-wait`. |
| `studio rm <computer>` | Deletes a computer and its disks. Asks for its name first. |
| `studio shell <computer> [terminal]` | Opens the computer's main terminal in yours, or the one you name, such as an agent's (`claude`). `Ctrl-]` detaches; the terminal keeps running. When an approval of the computer arrives, the title says so and the bell rings, and `Ctrl-]` asks about it instead: for a network request, `o` allows it once, `y` allows it and `n` denies it; other requests are answered in `studio tui` or the browser. `enter` returns to the terminal, and `q` detaches. |
| `studio ask <computer> <prompt>` | Asks the computer's teammate and prints the answer as it comes. `--quiet` prints only the answer, without the tool calls on standard error. |
| `studio approvals` | Lists what is waiting for you, in every environment. |
| `studio allow <host>` | Allows a host ahead of any request, with a rule: for good, or `--for 1h` for a time. `<host>:443,8443` names its ports. `--sandbox` or `--teammate` limits whom it covers; `--method`, `--path` and `--browser` limit what; `--note` keeps a note on the rule. |
| `studio unknown [ask\|deny]` | Shows or sets what happens to a request nothing has answered: `ask` holds it and asks you, `deny` fails it at once, for an environment nobody watches. |
| `studio answers` | Lists the standing answers of the environment: what is allowed or denied without asking, whom it covers and until when. |
| `studio revoke <id>` | Removes a standing answer, so what it covered asks again. |
| `studio approve <id>`, `studio deny <id>` | Decides an approval. `--once` answers a network request without a rule, `--for 1h` makes a rule that ends after that time, or allows a browser action, an MCP tool or credentials for that long, `--scope sandbox`, `teammate` or `environment` sets the rule's scope, and `--sandboxes` lets a browser request's rule cover the computers too. A computer's write to a host of the curated list gets a rule for writes like it, such as `POST /repos/*`, as on its card. A git push shows its branch, commits and file counts and asks before it pushes; `--yes` skips the question, and a push that rewrites its branch also needs `--force`. |
| `studio checkpoints <computer>` | Lists a computer's checkpoints. |
| `studio checkpoint <computer> [name]` | Saves a checkpoint. Without a name, it is named after the time. |
| `studio envs` | Lists the environments. |

`studio help` (or `studio -h`, `studio --help`) lists every command, Studio's own included,
and its flags. `studio help <command>` or `studio <command> -h` shows a command's arguments
and flags. `<computer>` is a computer's name or ID.

The CLI still says sandbox in places, where scripts depend on it: flags such as `--sandbox`, `--sandboxes` and `--scope sandbox`, and the JSON that `--json` prints. A sandbox there is a computer. `studio restore` is left out of the help until [restoring checkpoints](../checkpoints/#restore-is-currently-unavailable) comes, in a later release.

## Studio's own commands

Unlike the commands above, these work without a running Studio, except `login-url`, `tui` and `quit`.

| Command | Does |
|---|---|
| `studio` | Starts Studio, prints a one-time login link and, in a terminal, opens it in the browser; `-no-browser` leaves it printed. If Studio already runs with the same data directory, it opens that one instead and exits. |
| `studio doctor` | Checks that this machine can run Studio and says how to fix what can't: virtualization (KVM, Hypervisor.framework or Windows Hypervisor Platform), the microsandbox runtime, the base image, the data directory, free disk space on the disks of the data directory and microsandbox's home (a warning under 15 GB; under 5 GB Studio makes no new computers), the host's memory (a warning under 7 GiB, so a machine sold with 8 GB passes) and how much of it the running computers are given (a warning past 90%), the port, the SSH agent, the memory model, microsandbox's database, the computers' VMs, leftover VMs, the computers' storage, and on Linux an out-of-memory killer (earlyoom) that would end a computer first, with the `--ignore` pattern that spares it, swap that is mostly in use, and whether Studio crashed the last time it ran. It changes nothing. Exits 1 if a check fails. **Settings → Runtime** shows the same checks. |
| `studio diagnostics [-o file]` | Saves an archive to attach to a bug report: the versions, the host checks, your computers with their state, the database's schema version, and the end of Studio's logs and crash files, with names, hosts, paths, addresses and secrets replaced. Its `README.txt` says what was left out. It asks the Studio running on `-addr`, or reads the data directory when Studio isn't running. Look through it before you share it. |
| `studio login-url` | Prints a fresh one-time login link for the running Studio. |
| `studio tui` | Opens the [terminal UI](../tui/). |
| `studio pair [-name <name>] [<address>]` | Pairs this computer with another computer's Studio, so `studio -connect <name> tui` and the commands above reach it. Without an address it lists the pairings. See [Remote access](../remote-access/#from-another-computers-terminal). |
| `studio unpair <name>` | Ends a pairing: it removes this computer from that Studio's devices and forgets it here. |
| `studio app` | Opens Studio in [a window of its own](../getting-started/#studio-in-a-window-of-its-own), starting Studio if it isn't running. Without the app or a display it opens the browser. |
| `studio quit` | Stops the running Studio, as Ctrl-C in its window does, and waits until it has. The Studio app closes with it, and open pages say Studio quit. Computers keep running. **Quit Studio…** in the Studio menu, which the version line at the foot of the sidebar opens, or in the command palette (Ctrl+K), does the same from the browser. |
| `studio restart` | Stops the running Studio and starts this binary in its place. The installer runs it. Computers keep running. |
| `studio uninstall [-keep-data] [-keep-microsandbox] [-yes]` | Removes Studio, its data and its computers, and microsandbox unless that has sandboxes of its own. It lists what goes and asks you to type `uninstall`. It also removes the start-at-login entry, the line in your SSH config, Studio's own items in the OS keychain (the key of its secrets and the pairings of `studio pair`) and, on Linux, the launcher entry. `-keep-data` keeps the data and computers for installing again, `-keep-microsandbox` keeps microsandbox and its images but not Studio's VMs, and `-yes` doesn't ask, for scripts. |
| `studio autostart enable`, `disable`, `status` | Starts Studio when you log in, or stops doing so. It takes effect at the next login. |
| `studio ssh enable`, `disable`, `status` | Lets any SSH client reach the computers as `<name>.studio`, or stops doing so. See [Connect over SSH](../sandboxes/#connect-over-ssh). Studio's SSH config runs `studio ssh-proxy`, which needs Studio running; you don't run it yourself. |
| `studio restore-msb-db [-replace] [file]` | Rebuilds microsandbox's database from a copy: one of Studio's own, kept every few minutes while it changes, or one a repair moved aside. Without a file it lists what each copy knows and picks the one that knows the most of your computers. Quit Studio and stop any computer's VM still running first; if the database in place knows computers, it needs `-replace`. See [Troubleshooting](../troubleshooting/#a-computer-says-microsandbox-lost-its-vm). |
| `studio restore-data [copy]` | Puts Studio's database and git repositories back as one of its own copies has them: Studio makes one before an update that changes the database, before an update in the app, and before it first moves teammates into git. Without a copy it lists them. Quit Studio first. What was there is kept aside; computers aren't touched. See [Troubleshooting](../troubleshooting/#go-back-to-an-older-version-of-studio). |
| `studio version` | Prints Studio's version and its base image. |

## Asking a teammate

`studio ask` starts a chat with the teammate that owns the computer, the same chat you would
start in the browser: it shows up there with every tool call. The answer goes to standard
output as it streams in; the tool calls and anything the teammate waits for go to standard
error. So this keeps only the answer:

```sh
studio ask api "Summarize what changed on this branch" > summary.md
git diff | studio ask api -          # the prompt from standard input
studio ask api --chat q3k9w1m2a7b4c "And the tests?"   # continue the chat
```

When the teammate needs your approval mid-answer, `studio ask` names it with its ID; decide it
with `studio approve <id>` in another terminal, or in the browser. Ctrl-C stops following the
answer, not the teammate.

## Approvals

```sh
studio approvals
ID             KIND     FROM  REQUEST                 AGE
k2j4h6g8f0d1s  network  api   registry.npmjs.org:443  12s

studio approve k2j4h6g8f0d1s            # a rule, with the scope the teammate's cards preselect
studio approve k2j4h6g8f0d1s --once     # this connection only
studio approve k2j4h6g8f0d1s --for 1h   # a rule that ends in an hour
studio deny k2j4h6g8f0d1s --scope environment
studio approve k2j4h6g8f0d1s --sandboxes  # a browser request: the computers may connect too
```

A browser request's rule covers only the browsers, as on the web. `--sandboxes` makes it
cover the computers' own connections too.

`--for` takes a time from a minute to 30 days, such as `30m`, `1h` or `72h`. It also takes
`session`, which allows a browser's request until that browser stops, and `always`, which
keeps the answer for requests that otherwise ask each time: a browser action, an MCP tool,
or credentials.

## Inside a computer

On a computer, the `studio` command runs Studio's tools for its teammate. Agents use it, and you can too, in a terminal or over SSH:

| Command | What it does |
| --- | --- |
| `studio info` | Says which computer this is, its teammate, the ports it serves with their preview links, and its network level and rules. |
| `studio memory search`, `get`, `page`, `remember`, `share`, `correct`, `forget` | Searches and changes the teammate's [memory](../memory/); `~/memory` holds it as files. |
| `studio task list`, `create`, `status`, `note`, `schedule` | Reads and changes the teammate's tasks. `studio task list` shortens each task's details, and `studio task list <id>` shows one task whole. `studio task create` and `studio task schedule <id>` propose a schedule with `--repeat` and an end (`--until` or `--runs`), which waits for you to [apply it](../teammates-providers/#when-a-teammate-proposes-a-schedule). |
| `studio remind --in 20m "<note>"` | Has Studio write the note into the same chat once, at that time (`--in`, or `--at 14:30`), starting the computer if it is off. The agent reads it as Studio's message, not yours. A chat holds up to 20, each a minute to 7 days ahead; `studio remind` lists them, `--cancel <id>` (or `--cancel all`) cancels, `--replace <id>` swaps one for the new one. You see it above the chat's message box, on the computer's Details and in Activity, with **Cancel**. |
| `studio next "<what>"` | Names the next step of the chat: proposed to you, or started once the turn ended, as the teammate's [On its own](../teammates-providers/#on-its-own) setting says. Refused while that is off. |
| `studio chats`, `chats read <id>` | Lists the teammate's other chats, on all its computers: what each works on or did last, and its jobs, reminders and watches. `read` shows one's latest turns. |
| `studio ask <teammate> "<question>"` | Asks another teammate, whose answer comes into the chat that asked; without arguments, lists whom it can ask. You allow each pair once; see [Questions between teammates](../teammates-providers/#questions-between-teammates). |
| `studio git pushes`, `git repos` | Lists the computer's pushes and what became of them, and the forges' repositories. |
| `studio job start`, `list`, `logs`, `stop`, `restart` | Runs a dev server, a watcher or another long-running program as a job, apart from the agent: `studio job start --name dev --port 3000 -- npm run dev`. It keeps running after the turn, and you see it above the chat's message box and on the computer's Details; see [Background work](../chat/#background-work). With `--restart on-failure` or `always` it starts again when it ends, and with the computer. The computer's other chats see it in `job list` too, and stop or restart it only with `--force`. |
| `studio app propose`, `list`, `start`, `stop`, `remove` | The [apps](../apps/) the teammate keeps for you: proposes one, or a change to one, as a card you add or decline; lists them with how each stands; starts, stops and removes its own. |
| `studio pr list`, `read`, `status`, `create`, `review`, `review-status`, `checks`, `comment`, `resolve` | Works with pull requests; see [Git review](../git-review/#pull-requests-on-the-computer). `~/forge` holds them as files, and `studio forge sync` writes it again. |
| `studio browser …` | Drives the teammate's [browser](../browser/); `studio browser --help` lists its commands. |
| `studio mcp`, `mcp <server>`, `mcp <server> <tool>` | Lists the computer's [MCP servers](../mcp-servers/) and their tools, and calls a tool, with flags from its arguments (`--help` lists them), or `--args '{…}'` for nested ones. Calling needs the server's **Scripting** on; until then the command asks you once. `--draft` raises the call as a draft on Home for you to fill in or change, then send ([Drafts](../mcp-servers/#drafts)); if you edit a call before it runs, the command says what changed. A tool argument named like one of the command's own flags (`--json`, `--wait`, `--args`, `--draft`) wins after the tool; the command's flag then goes before the server: `studio mcp --json <server> <tool>`. |
| `studio mcp watch <server> <tool>`, `mcp watches`, `mcp watch stop <id>` | Has Studio call a read-only tool, or one you treat as a read, every `--every` (2 minutes; 30 seconds at the least) for `--for` (an hour; a day at the most) and tell the agent's chat when the answer changes, or when a jq condition `--until` holds; lists and stops the computer's watches. A watch started from a terminal reports on Home. At most 5 live watches per computer, 20 per environment and 30 started per computer an hour. A watch of a tool at Review waits for your one answer, and its time starts when you allow it. See [Scripting and watches](../mcp-servers/#scripting-and-watches). |
| `studio links` | Lists the `studio:` links an agent can write in a message to point you at a place in Studio, which the chat shows as buttons; see [Links to places in Studio](../chat/#links-to-places-in-studio). |
| `studio suggest rule-add`, `rule-change`, `rule-delete`, `tool-policy`, `tool-note`, `withdraw` | Suggests a change to a setting of the computer: a [network rule](../network/#rules-a-teammate-suggests) for it or its teammate, Allow or Review for a tool of one of its [MCP servers](../mcp-servers/#tools-and-what-agents-may-do), or a [note](../mcp-servers/#notes-on-tools) on such a tool, with `--reason`. It returns at once: you apply or decline the card marked **Proposed**, and a declined one's note comes to the agent's thread. `studio suggest withdraw <approval>` takes a suggestion back. |
| `studio soul propose` | Proposes new [instructions](../teammates-providers/#when-a-teammate-proposes-new-instructions) for the teammate, which you apply, edit first or decline. |
| `studio mcp put <server> <file>…` | Copies files to the machine a server on this computer runs on, for a tool that takes a file's path, such as an attachment, and prints the paths to give it ([Files](../mcp-servers/#files)). Up to 25 MiB a file, kept for 7 days. |
| `studio mcp request <name> --reason <why>` | Asks you for an MCP server the computer doesn't have; you give it one or set one up on its card ([When an agent asks for a server](../mcp-servers/#when-an-agent-asks-for-a-server)). |
| `studio mcp search <name or link>`, `studio mcp inspect <ref>` | Searches for an MCP server as **Add server** does, and shows what setting one up takes: its fields, which are secret, a package's exact command and version. |
| `studio mcp propose <ref> --note <why>` | Proposes setting up a server, with `--name`, `--value FIELD=value`, `--secret FIELD`, `--computers` and `--tool-policy`: a card opens **Add server** prefilled for you, secret fields empty ([Let a teammate set it up](../mcp-servers/#let-a-teammate-set-it-up)). |
| `studio report <title>` | Offers you a report for Studio's developers, with `--body-file`; nothing is sent unless you send it ([Reports](../chat/#reports-for-studios-developers)). |
| `studio wait <approval>` | Waits for your answer to something that needs it, and says what became of it. |
| `studio call <tool> '<json>'` | Calls any of Studio's tools by name. |

Flags come from each tool's arguments, and `--<flag>-file` reads one from a file. `--json` prints JSON, `--wait` waits for an approval instead of returning, and `-o` writes a screenshot or other output to a file. A pull request command takes the forge, repository and branch from the checkout it runs in, and `studio pr create`, `review` and `comment` take `--attach <file>` for a picture; see [Git review](../git-review/#push-and-review). The command exits 0 when done, 1 when refused or failed, 2 for a wrong command line, and 75 when it waits for your approval; `studio pr checks` exits 8 while a check runs. `studio mcp` exits 9 when a per-minute [limit](../mcp-servers/#limits) refused the call, and `studio mcp watch` when 30 watches started in the last hour; both say when to try again. `studio mcp watch --wait` exits 124 when the watch ran out of time without firing.

A watch ends when it fires; when its `--for` runs out; when the agent or you stop it; after three errors in a row; when you take the server from the computer, turn the server or its Scripting off, or delete the server or the computer; when the tool is turned Off or to Review, changes, goes, or no longer counts as a read; or, for a watch at Review, when you say Not now, close its card, or leave it a day.

## Environments

Commands work in the first environment, as the browser opens. Pick another with
`--env <name>`, or for a whole shell with `export STUDIO_ENV=<name>`.

## Scripts

Every command but `completion` takes `--json` and prints Studio's own objects. The exit status is 0 when the
command did what it says, 1 when it failed (an `ask` whose turn ended in an error included),
2 for a wrong command line, and 130 after Ctrl-C.

`studio rm` and `studio restore` ask for the computer's name in a terminal. In a script they
refuse unless you add `--yes`. `studio approve` on a git push asks too, and takes `--yes` the
same way.

## Completion

```sh
source <(studio completion bash)     # in ~/.bashrc
source <(studio completion zsh)      # in ~/.zshrc
studio completion fish | source      # in ~/.config/fish/config.fish
```

Completion offers commands, flags, computer names, teammate names after `--teammate`, environments and approval IDs. The names come
from the running Studio; without one, you get commands and flags.

## Another address

Like `studio tui`, the commands connect to `127.0.0.1:7878`. For a Studio on another port, put
the flag before the command: `studio -addr 127.0.0.1:9000 ls`. They connect to this machine
only and sign in as you, so run them as the user Studio runs as.

For another computer's Studio, put `-connect` before the command. One you added in **Settings →
Other Studios** goes by its name there, and may do everything: `studio -connect nas ls`. For any
other, pair this computer with it once:

```sh
studio pair https://my-pc.lan:7881
studio -connect my-pc ls
```

`STUDIO_CONNECT=my-pc` does the same for every command. A paired terminal can't check a
passkey, so `rm` and `restore` stay on that computer. See
[Remote access](../remote-access/#from-another-computers-terminal).
