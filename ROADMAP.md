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
from the web UI, the desktop app, the terminal UI or the command line. Teammates build small
[apps](docs/design/apps.md) for you, and go on by themselves
[as far as you let them](docs/teammates.md#on-its-own). On a paired phone the web app also opens
without a connection. An environment's settings can live as files in a git repository. Sandboxes have disk
checkpoints, suspend and resume, forks, rebases onto a newer base image, and export and
import. The [documentation](https://lukaskoebe.github.io/sandbox-studio/) covers it all.

## Next

- **Checkpoint restore and copy-on-write forks.** Studio takes disk checkpoints, but restoring
  one, forking from a checkpoint and a full-snapshot suspend wait on one option in
  [microsandbox](https://github.com/superradcompany/microsandbox): a restored VM can have
  Studio's proxy since 0.8.3, but not yet its DNS server
  ([#2402](https://github.com/superradcompany/microsandbox/issues/2402); the change is proposed in
  [#2431](https://github.com/superradcompany/microsandbox/pull/2431)). The restore path is built
  and tested; it is turned on once the runtime supports it.
- **Signed macOS and Windows builds.** The release workflow can sign and notarize the macOS
  app and sign the Windows binaries; it needs the certificates and a first exercised release.
- **Checked against the real thing.** Some features are tested with fakes and wait for a live run:
  subscription logins, the browser's pending items, and what came last: apps, the web app offline
  on a phone, and teammates that go on by themselves.

## What stays the same

Studio has one opinionated way to do each thing ([principles](docs/architecture.md#principles)):
the host decides, secrets never enter a sandbox, and Studio asks instead of failing. It runs on
your own machines, with no accounts, relay service or telemetry.
