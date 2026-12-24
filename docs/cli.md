# Command line

`studio <command>` runs short commands against the running Studio: list and drive sandboxes, ask
a teammate, answer approvals, save and restore checkpoints. It is for scripts and for quick work
without a browser. `studio tui` is the interactive client; plain `studio` is the server. All
three are the same binary. The user page is [Command line](../site/src/content/docs/cli.md).

| Command | Does |
|---|---|
| `ls` | the sandboxes of the environment: name, status, teammate, template, uptime |
| `show <sandbox>` | one sandbox: status, error, teammate, template, resources, created |
| `start`, `stop`, `suspend`, `resume <sandbox>` | the lifecycle; `start` resumes a suspended sandbox. Studio answers once the VM is in its new state |
| `create <name>` | a new sandbox, with `--teammate`, `--template`, `--cpus`, `--memory` (GiB); waits until it runs, unless `--no-wait` |
| `fork <sandbox> <name>` | a fork with a copy of the disks; waits like `create` |
| `rm <sandbox>` | deletes the sandbox and its disks; asks first |
| `shell <sandbox> [terminal]` | the sandbox's main terminal, or the one named (such as an agent's, `claude`), in this one, as in the TUI; `Ctrl-]` detaches |
| `ask <sandbox> <prompt>` | a chat with the sandbox's teammate, the answer printed as it streams; `-` reads the prompt from stdin, `--chat <id>` continues a chat |
| `approvals` | the pending approvals of every environment |
| `allow <host>[:<port>,…]` | makes a rule that allows a host ahead of any request: for good, or with `--for 1h` for a time Studio counts. `--sandbox` or `--teammate` limits whom it covers, `--method` and `--path` which requests (where Studio reads them), `--browser` to the browsers, and `--note` says why. `answers` lists it as `rule:…` |
| `unknown [ask\|deny]` | shows or sets what becomes of a request [nothing has answered](approvals.md#nobody-to-ask): `ask` holds it and asks you, `deny` records it and fails the action at once |
| `answers` | the environment's [standing answers](approvals.md#standing-answers): what is allowed or denied without asking, of every kind, with whom each covers, until when and where it came from |
| `revoke <answer>` | removes a standing answer by the ID `answers` lists (`rule:…`, `mcp-tool:…`), so what it covered asks again |
| `approve`, `deny <approval>` | decides one; a network request gets a rule with the teammate's usual scope (`--scope` to choose), or `--once` for this connection only. `--for` says how long the answer holds, in the words the API takes: a time such as `1h` or `30m` for a rule that expires then, `session` for a browser's request, `always` for a kind that otherwise asks each time (a browser action, an MCP tool, credentials), which take a time too. The approval's `lifetimes` (`studio approvals --json`) are what its kind takes, and another is refused with them. A browser request's rule covers only the browsers, as on the web; `--sandboxes` lets it cover the sandboxes too. A sandbox's write to a host of the curated list gets a rule for the sandboxes and for writes like it (its method and path, such as `POST /repos/*`), as the web card starts, or for the host when its headers name another method. A network rule names the exact host, even for a teammate whose usual rule is a wildcard, as no card shows the wildcard here. Allowing a push first shows its branch, commits and file counts and asks; a script adds `--yes`. A push that rewrites its branch, dropping commits, asks to force-push; a script adds `--force` beside `--yes` |
| `checkpoints <sandbox>`, `checkpoint <sandbox> [name]` | lists or saves checkpoints; a checkpoint saved without a name is named `Checkpoint YYYY-MM-DD HH:MM:SS UTC`, as on the web |
| `restore <sandbox> <checkpoint>` | puts the sandbox back to a checkpoint, by name or ID; asks first. Hidden from the help (`hidden`) while the runtime can't restore, and refused by Studio |
| `envs` | the environments |
| `completion bash\|zsh\|fish` | the completion script |

Every command that talks to Studio takes `--env` (name or ID; default `$STUDIO_ENV`, else the
first environment, as the web UI and TUI open) and `--json`. Sandboxes are named by name or ID.
Flags go before or after the arguments; `--` ends them.

Main's own flags, `-addr` and `-connect`, go before the command: Go's flag package stops at the
first word that isn't a flag. A command that gets one after its name says so. `-connect <name>`
(or `$STUDIO_CONNECT`) sends the commands and `studio tui` to another computer's Studio, which
`studio pair <address>` paired this computer with. They sign in there as a paired device, at the
steer tier, so `rm` and `restore` fail with a message that says where to do them
([remote access, stage 3](design/remote-access.md#as-built-stage-3-clients)). A name that isn't
paired is looked up in this computer's Studio, which goes on over SSH with every right
([connected Studios](design/connected-studios.md#as-built-part-of-this-studios-lists)).

## Design

- **A client of the API, nothing more** (`internal/cli`). It signs in as the local owner the way
  the TUI does (docs/tui.md, "Sign-in"), uses the TUI's client (`tui.Client`, loopback only,
  no proxy, no redirects), and ends its session when it exits. It adds no endpoints, so it can
  do nothing the web UI can't, and it never reads the catalog beyond the install key.
- **Synchronous where Studio is.** v1's mutations returned job IDs and needed `--wait` and a
  `wait` command. v2's lifecycle calls answer once the VM is in its new state, so the commands
  just return. Only `create` and `fork` run in the background in Studio; they wait by default,
  polling the sandbox, and `--no-wait` returns at once. Ctrl-C stops the waiting, never the
  operation, and says so.
- **Teammates are first class.** `ask` is the v2 command v1 had no equivalent for: it starts
  (or continues) a real chat, which shows up in the web UI with its tool calls and approvals.
  The agent's text goes to stdout as it grows; tool calls (`› title`) and what the turn waits
  for go to stderr, so `studio ask api "…" > answer.md` keeps only the answer. Approvals the turn
  waits for are named with their `studio approve` ID. `--json` prints one object at the end:
  `chat`, `turn`, `answer`, `stopReason` and the end marker if any.
- **Exit statuses** follow v1: 0 done, 1 failed (including a turn that ended in error, was
  stopped or hit a limit, and a create that failed), 2 usage, 130 interrupted.
- **Output.** Tables for people, `--json` for scripts: the API's own objects, indented. Text
  from Studio or a sandbox has its control characters escaped (`\x1b`), so a sandbox can't
  drive the terminal; JSON keeps the strings and escapes them as JSON does.
- **Asking first.** `rm` and `restore` can't be undone. In a terminal they ask for the sandbox's
  name; without one they refuse unless `--yes`, so a script states it.
- **Completion** offers commands, flags, environment and teammate names for `--env` and
  `--teammate`, sandbox names and approval IDs. Names come from the running Studio through the
  hidden `studio __complete <words>` with a 1.5 s limit; without a Studio, completion offers
  commands and flags only and never starts one. New names (`create`, `fork`) get no
  suggestions.

## Stopping and removing Studio

These run without a Studio to talk to (`cmd/studio/quit.go`, `restart.go`, `uninstall.go`):

| Command | Does |
|---|---|
| `quit` | stops the running Studio and waits until it let go of its data directory; sandboxes keep running. Quit Studio… in the Studio menu (the version line at the foot of the sidebar) does the same (`POST /api/system/shutdown`) |
| `restart` | stops the running Studio and starts this binary in its place: through the login entry when that starts this binary, else detached, logging to `logs/studio.log`. It does nothing when Studio isn't running, and refuses, leaving that Studio running, when the database is from a newer Studio than this binary. Sandboxes keep running; chats in the middle of a turn stop. A Studio started detached that exits before it answers ends the wait at once. `install.sh` runs it, as a Studio keeps running its old binary until it stops. Restart Studio… in the Studio menu (`POST /api/system/restart`) restarts the running Studio from itself instead: its service manager starts it again, or the process becomes its binary again (`startAgain` in `update.go`) |
| `diagnostics [-o file]` | saves the diagnostics archive (`internal/diagnostics.Archive`, [diagnostics](diagnostics.md#the-archive)) to `studio-diagnostics-<time>.tar.gz` in the current directory. With a Studio holding the data directory it signs in as the local owner and asks it (`POST /api/system/diagnostics/archive`); without one it builds the archive itself from the data directory, opening the catalog read-only (`store.OpenReadOnly`) and running the host checks as `doctor` does |
| `uninstall` | removes the programs next to this binary, the launcher entry, the login entry, the SSH Include line, the data directory, Studio's own items in the OS keychain (the vault's key `master-key-<install id>` and each pairing's `remote-device <origin>`) with the pairings' `remotes.json`, this Studio's VMs and checkpoints, and `~/.microsandbox` unless it has other VMs |

`uninstall` lists what goes and asks for the word `uninstall`; without a terminal it needs `-yes`.
`-keep-data` keeps the data, the sandboxes (stopped) and microsandbox, for installing again;
`-keep-microsandbox` keeps microsandbox and its images.

A VM is this Studio's if its name, `ss-<sandbox>-g<generation>`, names a sandbox in this data
directory's catalog, or it only warms up a base image (`ss-prewarm-*`). Another Studio with another
data directory shares `~/.microsandbox` and names its VMs the same way, so `uninstall` leaves those,
their checkpoints and microsandbox itself alone, and refuses while such a Studio runs (it holds
`db/studio.lock`). If microsandbox's list or the catalog can't be read, nothing is removed, since
there is no telling whose the VMs are; `-keep-data` removes no VM, so it still goes on.

If Studio doesn't stop, nothing changes. After that the stages run in order: the login and launcher
entries, the VMs, microsandbox or the checkpoints, the data, the keychain items, the programs. A keychain item that can't be removed (a locked keychain) is named, to remove by hand, and holds up nothing: the other installations' items, under other install ids, stay. A failure among the VMs,
microsandbox or the data ends it there, as the catalog tells whose the VMs are and the program is
what runs it again. An entry that can't be removed keeps only the programs. A data or microsandbox directory that holds the home directory, or doesn't look like
Studio's, stays: those locations come from the environment. On Windows uninstall closes the tray
and the app with `taskkill` (by file name, so another installation's close too), and the running
`studio.exe` can't remove itself: everything else goes, and the last line names the file to delete
by hand.

## Not in the CLI

- **Running a command in a sandbox** (`exec`). The guest's run stream only runs an allowlist
  (`agentproto.RunCommands`); a general one would be a new guest capability, so for now
  `studio shell` is the way in.
- **Settings, rules, secrets, providers, memory, templates.** Those are configured in the web UI,
  where they are explained. The CLI covers the daily loop.
