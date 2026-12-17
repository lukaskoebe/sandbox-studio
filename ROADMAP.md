# Roadmap

Sandbox Studio is an alpha. This page says what works today and where it is heading next. It
has no dates: things land when they are ready, and the [changelog](CHANGELOG.md) says what each
release brought. Ideas and requests are welcome as
[GitHub issues](https://github.com/lukaskoebe/sandbox-studio/issues).

## What works today

Coding agents (OpenCode, Claude Code and Codex) work as persistent teammates, each in its own
microVM with Docker inside, on Linux, macOS (Apple Silicon) and, as a preview, Windows. Every
network connection, git push, browser action and MCP call leaves the sandbox through Studio on
the host, which applies your rules, keeps secrets out of the VM and asks you about anything
new. You work with teammates in a chat or a terminal, review their pushes as diffs, watch
their browser live, and give them memory across sessions, scheduled tasks and MCP servers,
from the web UI, the desktop app, the terminal UI or the command line. Sandboxes have disk
checkpoints, suspend and resume, forks, rebases onto a newer base image, and export and
import. The [documentation](https://lukaskoebe.github.io/sandbox-studio/) covers it all.

## Next

- **Checkpoint restore and copy-on-write forks.** Studio takes disk checkpoints, but restoring
  one, forking from a checkpoint and a full-snapshot suspend wait on one option in
  [microsandbox](https://github.com/superradcompany/microsandbox): a restored VM can have
  Studio's proxy since 0.8.3, but not yet its DNS server
  ([#2402](https://github.com/superradcompany/microsandbox/issues/2402)). The restore path is
  built and tested; it is turned on once the runtime supports it.
- **Signed macOS and Windows builds.** The release workflow can sign and notarize the macOS
  app and sign the Windows binaries; it needs the certificates and a first exercised release.
- **The web app on a phone, offline.** The web app has a layout for phones; next it opens
  without a connection and shows the last state it saw, for use with
  [remote access](docs/design/remote-access.md).
- **OCI images for MCP servers.** Studio runs MCP servers from npm and PyPI packages in their
  own broker VMs; servers published only as container images come next.
- **Apps your agents build and maintain.** Small internal tools a teammate writes, runs in its
  sandbox and keeps up to date, reachable from Studio like a preview.
- **Settings as files.** An environment's rules, teammates and MCP servers as a file you can
  read, review and apply, and with it, running unattended within rules you wrote down
  ([gates and grants](docs/design/gates-and-grants.md),
  [the Studio repository](docs/design/studio-repository.md)).
- **Checked against the real thing.** Several features are tested with fakes and wait for a
  live run: SSH clients such as VS Code Remote-SSH and JetBrains Gateway, subscription logins,
  the browser's pending items, and pull request tools against live forges.

## What stays the same

Studio has one opinionated way to do each thing ([principles](docs/architecture.md#principles)):
the host decides, secrets never enter a sandbox, and Studio asks instead of failing. It runs on
your own machines, with no accounts, relay service or telemetry.
