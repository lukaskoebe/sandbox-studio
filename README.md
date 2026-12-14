# Sandbox Studio

![Status: alpha](https://img.shields.io/badge/status-alpha-orange)

[![Give your agent a computer of its own: Sandbox Studio runs each agent in a microVM on your machine](site/public/video/overview.jpg)](https://lukaskoebe.github.io/sandbox-studio/)

Sandbox Studio runs coding agents (OpenCode, Claude Code and Codex) as persistent teammates,
each on a computer of its own: a [microsandbox](https://docs.microsandbox.dev) microVM on
your machine. The agents have root on their computer, but everything that leaves it goes
through Studio on the host: network connections, git pushes, browser actions and credentials.
You review and approve those from a local web UI, a terminal UI or the command line.

**📖 Documentation: [lukaskoebe.github.io/sandbox-studio](https://lukaskoebe.github.io/sandbox-studio/)**

> **Status: alpha.** Studio works every day for its author, but you will find rough edges,
> and a 0.x release can change or break how things work.
> [Back up Studio](https://lukaskoebe.github.io/sandbox-studio/troubleshooting/#back-up-and-restore-studio)
> before you upgrade. Windows support is a preview. See
> [Status](https://lukaskoebe.github.io/sandbox-studio/getting-started/#status), and the
> [roadmap](ROADMAP.md) for what works today and what comes next.

## Quick start

```sh
curl -fsSL https://raw.githubusercontent.com/lukaskoebe/sandbox-studio/main/install.sh | sh
studio doctor   # check that this machine can run Studio
studio          # start Studio and open it
```

On Windows, see [Install](#install). [Getting started](https://lukaskoebe.github.io/sandbox-studio/getting-started/)
walks through the guided setup.

## Features

- **A computer per teammate.** Persistent Linux workspaces with Docker inside, terminals,
  port previews, disk checkpoints (saving now; restoring comes in a later release), suspend
  and resume, fork, and export/import. Templates are built from a short YAML spec.
- **Network rules and approvals.** Every TCP connection from a computer, Docker included,
  goes through Studio's gateway. Rules (`allow`, `proxy`, `caddy`, `deny`) apply per
  environment, teammate or computer; a connection to an unknown host waits for your answer.
- **Secrets never enter computers.** Keys stay encrypted on the host. Computers see
  placeholders, which the gateway swaps for the real value only for the hosts a secret is
  bound to.
- **Git review.** Computers hold no forge credentials. Each push waits as a diff until you
  approve it; Studio then pushes to GitHub, GitLab, Forgejo/Gitea/Codeberg, any HTTPS or SSH git
  host, or a folder on your machine.
- **Browser.** Agents drive a real Chromium in a separate microVM. Actions on new sites ask
  first, password fields are redacted, and you can watch live and take over.
- **Teammates and memory.** Named agents with a role, a harness, a provider and a git
  identity, with memory across sessions and a shared team memory. Providers are API keys,
  OpenAI-compatible endpoints, a ChatGPT subscription, or a Claude subscription that signs
  in on the computer and works in its terminal.
- **Chat or terminal.** Talk to a teammate in a chat and undo its changes per turn, or run
  the agent in a terminal.
- **Environments** such as "work" and "private" share no rules, secrets, providers,
  teammates or memory.

## Install

Studio needs hardware virtualization: Linux on amd64 or arm64 with KVM, macOS on Apple
silicon (Hypervisor.framework), or Windows 11 on amd64 with Windows Hypervisor Platform
(preview). Plan for 8 GB of RAM at least and 16 GB to be comfortable: each computer takes
4 GiB by default, and a teammate's browser runs in a VM of its own. Keep 15 GB of disk free.
The first downloads come to about 2.3 GB: the base image (about 1.3 GB), the browser image
(about 0.6 GB) and the memory's embedding model (about 0.3 GB), each when it is first needed.

The install script in the [quick start](#quick-start) verifies the release's checksums and
installs `studio` to `~/.local/bin` without sudo; run as root, it stops. It restarts a Studio
that is running, and `studio uninstall` removes Studio again. `studio` prints a one-time login
link for its UI at `http://127.0.0.1:7878`. Updates are supported from v0.20.0 or later.

On Windows, or to install by hand, download an archive from
[Releases](https://github.com/lukaskoebe/sandbox-studio/releases). The macOS and Windows
builds aren't signed yet:
[Unsigned builds](https://lukaskoebe.github.io/sandbox-studio/getting-started/#unsigned-builds)
says how to open them and how to verify a download.
[Getting started](https://lukaskoebe.github.io/sandbox-studio/getting-started/) has the
platform notes and the guided setup.

## Security model

Studio assumes the agent on a computer is untrusted; all policy lives on the host. A computer
reaches the network only through Studio's gateway (TCP to public addresses, DNS through
Studio's resolver; UDP and ICMP are blocked). Credentials stay on the host, git pushes and
unknown hosts wait for approval, and the browser runs in its own VM. The UI listens on
loopback only and signs in with a one-time link.
[What Studio protects, and what it doesn't](https://lukaskoebe.github.io/sandbox-studio/threat-model/)
covers the limits, such as data leaving through hosts you allowed. Report vulnerabilities
privately as described in [SECURITY.md](SECURITY.md).

Studio sends no telemetry. [Network and privacy](https://lukaskoebe.github.io/sandbox-studio/network-and-privacy/)
lists every connection Studio itself makes, and which ones you can turn off.

## Building from source

Requirements: Go 1.26, Node 22 with pnpm 11, a C toolchain (the microsandbox SDK needs CGO),
and Docker for the images.

```sh
make web            # build the UI into the Go binary's embed directory
make build          # bin/studio, with both Linux guest agents embedded
make image          # build the base image and load it into microsandbox
make image-browser  # build and load the image for teammates' browsers
./bin/studio
```

For UI work, run `go run ./cmd/studio` and `pnpm dev` in `web/` (Vite proxies `/api`).
[CONTRIBUTING.md](CONTRIBUTING.md) lists the checks to run before sending a change,
[docs/](docs/README.md) explains how Studio is built, and [docs/release.md](docs/release.md)
how releases are cut.

## License

Apache License 2.0; see [LICENSE](LICENSE).
