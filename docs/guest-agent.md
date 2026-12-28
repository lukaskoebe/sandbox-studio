# Guest agent and channel

`studio-agent` is a static Linux Go binary (`cmd/studio-agent`, `internal/guest`, CGO off,
amd64 and arm64). Studio embeds it (`internal/agentbin`), installs it into
`<data>/guest/bin/` and mounts that directory read-only at `/opt/studio` in every sandbox,
so updating Studio updates every guest.

## Channel

- The agent dials the host over vsock port 5000. microsandbox routes that to a host socket
  per sandbox (`<data>/run/<id>.sock`). On Windows, where msb routes vsock only to named
  pipes, it is the pipe `\\.\pipe\sandbox-studio-<hash of the data directory>-<id>`, whose
  DACL admits only the user Studio runs as.
- One yamux session per guest; either side opens streams. Every stream starts with a JSON
  header line naming its kind (`internal/agentproto`).
- The host side is `internal/agentchan`. The identity of a guest is the socket its
  connection came in on, so requests never name a sandbox, teammate or environment.
- On connect the host sends the sandbox's config (CA and the placeholders of the secrets it
  sees), and sends it again when one of them changes.
- Concurrent requests per guest are bounded; lines and frames are capped at 1 MiB.

Stream kinds:

| Kind | Direction | Use |
|---|---|---|
| `hello` | guest → host | version, arch, hostname |
| `pty` | host → guest | a terminal attached to a tmux session |
| `tcp` | host → guest | raw bytes to a guest loopback port (previews) |
| `sessions`, `kill`, `title` | host → guest | list, end or name tmux sessions; a listing has each session's foreground command line from `/proc`, its directory and the guest's clock |
| `ports` | host → guest | listening TCP ports |
| `config` | host → guest | CA, placeholders and system files; acknowledged when applied |
| `home-files` | host → guest | harness config files into `/home/agent` (at most 16 files, 256 KiB each, no symlinks) |
| `start-session` | host → guest | a harness TUI in a detached tmux session |
| `run` | host → guest | one command as the agent user, from an allowlist (`claude`, `codex`, `tmux`, `cat`, `git`): CLI logins, review feedback typed into an agent's terminal, repositories cloned into `/workspace`. It runs in a session of its own; past its time limit the whole session's process group is killed, with what it started, such as git's ssh |
| `acp` | host → guest | stdin/stdout of an ACP agent process (chats) |
| `snapshot`, `files` | host → guest | chat turn snapshots, and the file browser's listings and reads of `/workspace`, `/tmp` or `/` (the request's `root`, `tmp` or `fs`, which the reply echoes; a folder the agent user can't read and search isn't listed, a file it can't read isn't shown, and neither is anything in a folder on the way it can't search) and parts of a file of `/` for the pictures in chat messages (`read-range`, at most 128 KiB from an offset, never through a symlink), and the workspace's index for mentions in a chat (`git ls-files` as the agent user in a repository), and the Changes tab's git: each repository's `git status --porcelain=v2 --branch` and `git diff --numstat`, and one change's `git diff --full-index` (`--cached` when staged, `--no-index` against `/dev/null` when untracked), without optional locks, and a version it names for the diff to expand (`git-blob`: `git cat-file` of a whole object ID, text up to 1 MiB, or the working tree's file while it still hashes to that ID) |
| `upload` | host → guest | a file streamed into a folder of `/workspace` (see [uploads](#uploads)) |
| `tools` | host → guest | the harnesses' versions, from their `package.json` in `/usr/local/lib/node_modules`, and `mise ls --json` with `MISE_OFFLINE=1`, for the Details tab's Tools card |
| `harness-update` | host → guest | installs one exact version of a harness: Codex with npm and a throwaway cache, OpenCode from its GitHub release, both as root, and Claude Code in the home; one at a time, at most 10 minutes. The downloads go through the computer's network rules, and the reply is a `tools` listing once the version is in place ([harnesses](harnesses.md#updating-a-harness-in-a-computer)). With `keep` the guest keeps the version it replaces, and `tools.broken` says when the new one doesn't run |
| `harness-kept` | host → guest | puts back the version of a harness that an update kept (`restore`), or forgets it; the reply is a `tools` listing ([harnesses](harnesses.md#updating-by-itself)) |
| `browser` | host → guest | agent-browser commands in a browser VM |
| `forwards` | host → guest | the loopback ports a browser VM forwards to its driving sandbox ([browser](browser.md#localhost)) |
| `forward` | guest → host | one connection to a forwarded port; after the host's `{}`, raw bytes |
| `mcp-install`, `mcp`, `mcp-log` | host → guest | in an MCP broker VM: install a package, run a process of it for one computer, read the processes' stderr (see [MCP broker streams](#mcp-broker-streams)) |
| `mcp-companions`, `mcp-companion-watch`, `mcp-companion-restart`, `mcp-companion-log`, `mcp-companion-term` | host → guest | in an MCP broker VM: run the server's companion programs, watch their states, restart one, read its output, and its terminal (see [MCP broker streams](#mcp-broker-streams)) |
| `call` | guest → host | hooks, the MCP tools and the `studio` command |

Bulk transfers (template layer export, workspace copies) don't use the channel: guest→host
bulk data over vsock stalls on msb 0.7.7/0.7.8, so they run over msb exec instead (see
[spikes](spikes.md#layer-transfer-and-capture-foundations)).

### Limits of the channel on msb's vsock

The guest's writes to the host are the weak direction. Two limits were measured on
2026-10-13 with a scratch Studio (msb 0.7.7, amd64), using file reads of the same reply
shape as a browser command's:

- **A single guest write over 32 KiB breaks the channel.** Reading a 24,500-byte file (a
  reply of about 32.7 KB) took 3 ms; a 24,540-byte file (about 32.8 KB) stalled until the
  host gave up after 24 to 40 s, and the host saw a yamux protocol error, a `\x00` in a JSON
  reply, or EOF. yamux writes a frame's body in one call, so the guest's `channelConn`
  (`internal/guest/agent.go`) splits every write into pieces of at most 16 KiB. With that,
  the same reads finish in milliseconds.
- **A reply longer than one stream window (256 KiB) waits for the host's window update,
  which takes seconds.** A 196,500-byte file (a reply of about 262 KB) took 9 ms; a
  196,700-byte file (about 262.3 KB) took 8 s; a 300 KB file (about 410 KB) ended with EOF
  after 15 to 21 s. yamux also gives each frame 10 s to be written, so a reply that waits
  this long can fail. Keep replies within one window. Browser screenshots are capped at
  180 KiB of JPEG for this (`agentproto.MaxBrowserScreenshot`), which keeps their reply near
  246 KB.

Other replies can exceed these limits too (file reads go up to 1 MiB), so keep new replies
small or move their bytes to msb exec. Pictures in chat messages and file downloads (`GET …/files/raw`) come by `read-range`, in
parts of at most 128 KiB (`agentproto.MaxRangeBytes`), each reply within one window; a download
writes each part to the response as it arrives, so Studio holds one part at a time.

### MCP broker streams

An MCP broker VM runs one local MCP server ([MCP servers](mcp.md#local-servers),
`internal/guest/mcp.go`). Only Studio opens these streams:

- `mcp-install` takes one package at an exact version (`agentproto.MCPInstall`). The guest empties
  `/opt/mcp/<slug>`, hands it to the agent user, and runs the steps of
  `agentproto.MCPInstallSteps` there as the agent user, one install at a time, for at most 10
  minutes. Then it gives the directory back to root, links included and never followed, and
  records the program and its pin in `.studio-install.json`. The reply has the program, the pin
  and the last 64 KiB of the output; a failure is its `failure`, never a broken stream.
- A [container image](mcp.md#container-images) (`registry: oci`, its digest as the version) is
  pulled into the VM's Docker instead. The guest waits for Docker, checks the disk has room,
  pulls by digest, records Docker's image ID, and removes the server's older images. A failed
  pull that left the old image says `kept`. `mcp` then starts one container of it, built from the
  checked options of `StartMCP.image` (`agentproto.MCPImageCommand`) and never from a command
  line, and removes the container when the stream closes. A guest from before this refuses the
  install by its registry's name.
- `mcp` starts a process for one computer (`agentproto.StartMCP`). The guest runs only the
  program its install recorded, which must still resolve below the server's directory to a
  regular, executable file. The process runs as the agent user in `~/mcp/<slug>/<computer>`,
  with the env added to its environment, never to its command line. After `{}` the stream carries
  its stdin and stdout, as `acp` does: its process group is killed when the stream closes. At most
  8 run at once (`CodeFull`). Its stderr goes to `/run/studio-agent/mcp/<slug>/<computer>.log`.
- `mcp-log` returns the last 16 KiB of each process's log of a server, by computer.
- An install with companions ([companion programs](mcp.md#companion-programs)) downloads them
  in its steps, then checks each download's SHA-256 and unpacks it into
  `/opt/mcp/<slug>/companions/<name>` itself, refusing entries and links that leave it.
  `.studio-install.json` records each companion's program.
- `mcp-companions` sets the companions that should run (`agentproto.MCPCompanions`): the guest
  starts new and changed ones, keeps the rest, and stops the others. Each must run the program
  the install recorded. It runs as the agent user in `~/companions/<name>`, on a PTY the guest
  agent holds, and starts again after an exit with a pause that doubles from 1 s to 60 s. An
  `mcp` start waits for each companion's ready port, or fails with why.
- `mcp-companion-watch` writes the states (`agentproto.MCPCompanionStates`) now and on each
  change, with the guest's clock so that Studio can move the times into its own.
- `mcp-companion-restart` starts one again at once; `mcp-companion-log` returns the last 32 KiB
  of its output.
- `mcp-companion-term` is framed as `pty` is: the last 64 KiB of the companion's output, then
  its output as it comes, and keys and resizes to it. When the program exits, the stream says so
  and stays; when the companion stops, the stream ends. There is never a shell.

## Subcommands

| Command | Run by | What |
|---|---|---|
| `connect` (default) | the supervisor | the channel loop |
| `boot`, `shutdown`, `supervise` | Studio via msb exec | see [sandboxes](sandboxes.md#boot-and-shutdown) |
| `hook <event> --harness <name>` | the harness | reads the hook JSON on stdin, calls Studio, prints the harness's response |
| `mcp` | the harness | stdio MCP server with the memory, task and git tools; the browser is `studio browser` |
| `studio …` (called as `studio`) | the agent, scripts, the user over SSH | the same tools as commands, through the link `/usr/local/bin/studio` that `boot` makes ([agent command](agent-cli.md)) |
| `claude-acp` | Studio's chat, for a Claude subscription | the chat's ACP agent: runs `claude -p` for its turns ([harnesses](harnesses.md#claude-subscription-chats)) |
| `claude-permission` | Claude Code, from the chat's plugin | the permission prompt tool of that agent, which asks the shim |
| `git-credential <action>` | git, as its credential helper | tells Studio about a host git has no credentials for and prints its hint; never answers with one ([git review](git-review.md#credential-hints)) |
| `credential <secret> <format>` | a tool's credential helper, such as AWS's `credential_process` | prints short-lived credentials Studio issues from the secret ([network](network.md#credentials)) |
| `oci-runtime` | Docker, as `runc` | CA trust for containers (below) |
| `export-layer`, `workspace-export`, `workspace-import`, `home-export`, `home-import`, `docker-export`, `docker-import` | Studio via msb exec | template builds, fork, rebase, disk resize, export, import; for a copy between VMs the exports upload their archive to `transfer.studio.internal` ([rebase](rebase.md#workspace-and-home-copy)) |
| `version` | | |

`hook`, `mcp` and `studio` reach the agent through `/run/studio-agent/call.sock`, which becomes a
`call` stream. See [harnesses](harnesses.md) and [memory](memory.md#in-agent-sessions).

### Which chat calls

The agent fills in a call's `chat` with the chat whose agent made it, replacing whatever the
caller sent (`guest.callerChat`). The caller's PID comes from the kernel (`SO_PEERCRED`).
Each chat's ACP agent is the leader of a session and process group of its own (`Setsid`),
and the agent walks from the caller up its parents to the first process that is an agent, or
is in an agent's session or process group. So a tool's call names its chat even after its
parent exited, and a process that started a session of its own is still placed through its
parents while they run. A terminal's processes, and a daemon whose session and parents are
no agent's, name none. Studio keeps the chat only if it is the calling sandbox's
(`callerChat` in `cmd/studio`) and passes it on as `agentproto.CallerChat`: the browser
broker gives a session the chat that opened it and shows the chat that drove the browser
last ([browser](browser.md#live-view-and-takeover)).

git doesn't go through the call socket, so a chat's agent gets `GIT_CONFIG_PARAMETERS`
instead, which has its git name the chat to Studio's git remote
([git review](git-review.md#which-chat-pushed)).

## Terminals and previews

- Terminals: xterm.js ↔ WebSocket (`internal/api/terminal.go`) ↔ Studio ↔ `pty` stream ↔
  tmux. Sessions are named and survive UI reloads and Studio restarts. tmux runs with
  `internal/guest/tmux.conf`: the mouse wheel scrolls its history in copy mode, where Ctrl-L
  leaves copy mode and reaches the shell. A mouse selection stays in copy mode so that it
  stays in view, and the agent sends a key tmux binds to leaving it ahead of the keys typed
  after a click (`internal/guest/clicks.go`), so typing reaches the shell. tmux sizes a session
  to the client used last, and even a focus event in another window counts as use: the UI sends
  its size when its socket opens and again when the user comes back to the terminal, and the
  agent has the tmux client report it also when it is the same (`resizeClient`). A finger's
  slide goes in as turns of the wheel (`web/src/lib/touch-scroll.ts`). A tmux server
  reads the config when it starts, so a running sandbox gets a change at its next start.
- Previews: `http://<port>-<sandbox-id>.localhost:<studio-port>/` is proxied to that guest
  loopback port over a `tcp` stream (`internal/preview`). The guest dials `127.0.0.1`,
  then `::1` (Vite and others bind only `::1` for "localhost"), and closes its side when
  the server does, so the host never reuses a dropped keep-alive connection. Each preview
  is its own origin.
  Opening one goes through a short-lived ticket (see [API](api.md#auth)). The UI lists the
  listening ports from the `ports` stream. The app's redirects to `localhost`, its loopback
  addresses or the computer's name land on the preview of their port, and its cookies for
  `localhost` become the preview's own ([API](api.md#auth), `internal/preview/redirect.go`).
- Service workers: when the browser fetches a preview's service worker script (header
  `Service-Worker: script`), Studio puts a small fetch handler on its first line that sends
  Studio's own paths (`/__studio/`) to the network before the app's handlers run. A worker
  that answers navigations from its cache can then still not keep the preview login from
  reaching Studio. Scripts over 16 MiB pass unchanged. "Open fresh" (`fresh=1` on the login
  link) answers the login with `Clear-Site-Data: "cache", "storage"`, which removes the
  preview's caches, storage and service workers but keeps its cookies, for an app that left a
  worker behind from whatever ran on that port before.
- Module service workers: Chromium fetches a module worker's script, its static imports and its
  update checks without cookies (`internal/webauth/worker.go`). So every HTML page a preview
  navigates to gets `<script src="/__studio/preview-sw.js">` after its `<head>` (else its
  `<html>`, else its doctype; a fragment gets nothing), which the gate serves to the preview's
  cookie holders. It appends a capability, an HMAC of the preview host that doesn't expire, as
  `__studio_sw` to the URL of a same-origin worker registered with `type: "module"`, and keeps
  it out of `scriptURL` as the page reads it. The gate takes the capability only on a `GET` with
  `Sec-Fetch-Dest: serviceworker` and `Sec-Fetch-Site: same-origin`, which only the browser
  sends, and removes it from the query, the rest of which stays as written. The proxy appends it
  to the static imports of a script that came in by it (paths and relative specifiers in
  `import … from`, `import "…"` and `export … from`), so a chain of imports carries it too.
  Pages and worker scripts are read decoded for that (Studio drops the browser's
  `Accept-Encoding`); a page the guest compresses anyway, or that answers anything but 200,
  passes unchanged.
- Files: the Files panel browses `/workspace` read-only. Listings and reads never follow
  symlinks, and only files the `agent` user may read are shown. The guest reads as root, so
  it checks each folder on the way as the kernel would for the `agent` user: a readable file
  in a folder it can't search (such as `/root`) shows as unreadable, without its size, and so
  does a picture an agent names in a chat message.

## Uploads

`POST /api/environments/{env}/sandboxes/{id}/files?path=&name=&conflict=` streams the body
(`application/octet-stream`, with a Content-Length) to the guest as a `upload` stream: a
request line `UploadRequest` with the folder, the name and the size, then exactly that many
bytes, then one reply line. A file has no bound but the free space on its folder's disk.

- Before a file over 100 MiB goes, the host asks the guest for that free space (the `space`
  files op, also `GET …/files/space`, which the Files panel asks before every batch) and
  answers 507 when the file doesn't fit, before reading the body. A guest from before the op
  answers "unknown files op" and takes at most 100 MiB, so that is a 409 that says to restart
  the sandbox. The guest checks the space again (`fstatfs` of the folder) before it writes,
  for what another writer took meanwhile.
- A cancelled upload (the page aborts its request) or a dropped connection closes the stream;
  the guest's copy fails and it removes the hidden `.studio-upload-*` file. The request may run
  for up to 12 hours.
- A file pasted into a terminal (`paste`) and a browser download copied into a sandbox stay
  bounded by `agentproto.MaxPasteBytes` (100 MiB).

- The folder is resolved beneath `/workspace` with `openat2` (`RESOLVE_BENEATH` and
  `RESOLVE_NO_SYMLINKS`), so no symlink on the way leads out of the workspace, and the folder
  must exist. The name is one file name: no separator, NUL, `.` or `..`, at most 255 bytes.
- The guest writes as root, but only where the `agent` user could: each folder on the way
  must be one it may search, and the folder one it may write (for a folder made on request,
  its parent). Otherwise the upload fails with "the sandbox's user can't write to this folder".
- The file is written under a hidden `.studio-upload-*` name in its folder, owned by the
  `agent` user with mode 0644, and synced. Only then is it linked or renamed to its name, so
  readers never see half a file and a failed upload leaves nothing behind.
- `conflict` decides a name already taken: `fail` (the default) answers 409 and writes
  nothing; `replace` renames over a regular file but never over a folder or a link; `keep`
  takes the next free `name (2).ext`. Links take a name atomically, so concurrent uploads
  can't both take one.
- The guest reads the whole body even when it refuses the upload, so the host's writes
  complete and the reply arrives on the same stream.
- Uploads never extract anything: a `.tar` is just a file.

## CA trust and placeholders in the guest

When the agent applies a config (`internal/guest/config.go`):

- it installs the CA with `update-ca-certificates`, which rebuilds the system bundle
  `/etc/ssl/certs/ca-certificates.crt`, and writes `ca.crt` and `ca-bundle.crt` (the system
  roots including the CA) to `/etc/sandbox-studio`;
- it writes the placeholders to a profile hook, `/etc/profile.d/sandbox-studio-env.sh`, so
  new login shells export `NAME=studio-…` for each secret, and `STUDIO_SANDBOX_ID` and
  `STUDIO_SANDBOX_NAME`.
- it writes the config's system files as root, mode 0644, atomically: the harnesses' MCP
  locks under `/etc` ([MCP servers](mcp.md#in-the-harnesses)). It writes only the paths in
  `agentproto.SystemPaths`, refuses the config if one names another, and removes those it
  wrote before that the config no longer carries (listed in `/etc/sandbox-studio/system-files`).

The base image points `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE` and
`GIT_SSL_CAINFO` at the system bundle, and sets `PIP_DEFAULT_TIMEOUT=60` and an apt
timeout of 60 s to match the gateway's hold time.

Containers: the image shadows `runc` with `/usr/local/bin/runc`, which calls
`studio-agent oci-runtime`. It bind-mounts `/etc/sandbox-studio` read-only at
`/dev/sandbox-studio` (containers have a tmpfs at `/dev`, so it never lands in an image)
and sets the CA variables plus `CURL_CA_BUNDLE`, unless the container already sets them. This covers `docker run`
and `docker build` steps without flags. Images that set their own (e.g. `curlimages/curl`)
need `-e CURL_CA_BUNDLE=/dev/sandbox-studio/ca-bundle.crt`.
