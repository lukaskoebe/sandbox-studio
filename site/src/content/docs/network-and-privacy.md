---
title: Network and privacy
description: Every connection Studio itself makes, why and when, and which ones you can turn off. Studio sends no telemetry.
---

Studio sends no telemetry. It has no analytics, no usage statistics and no crash reporting, and it has no account or server of its own to send them to. This page lists every connection Studio makes by itself, what the computers and agents reach, and what goes to the services you add.

## What Studio downloads

| What | From | When | Turn it off |
| --- | --- | --- | --- |
| [Update check](#update-check) | `api.github.com` | Once a day | **Settings → Updates → Off** |
| [Studio releases](#updates) | `github.com`, `api.github.com` | When you update, or by itself with **Install automatically** | Don't choose **Install automatically** |
| [microsandbox runtime](#microsandbox-runtime) | `github.com` | At start, when it is missing or too old | No switch: computers need it |
| [Images](#images) | `ghcr.io`, or the registry a template names | When a computer or browser first needs one | No switch: computers need them |
| [Embedding model](#memory-embeddings) | `github.com`, `huggingface.co` | The first time something is stored in memory | Keep memory empty |
| [Claude Code](#claude-code) | `downloads.claude.ai`, and `registry.npmjs.org` for its chat adapter, from the computer | A Claude Code teammate's computer's first start, and its updates | Use another agent |
| [Harness versions](#harness-versions) | `registry.npmjs.org` | When you look for a harness update | Don't look |
| [MCP catalog](#mcp-catalog) | `registry.modelcontextprotocol.io`, `registry.npmjs.org`, `pypi.org`, `github.com`, `raw.githubusercontent.com` | When you search the catalog or add a server by its link | Don't use it |

The web UI loads nothing from the internet: its scripts, styles and fonts are part of Studio. Links to these docs and to GitHub open only when you choose them.

### Update check

Once a day, Studio asks GitHub's API for the latest release of Sandbox Studio. The request carries Studio's version in its `User-Agent`, such as `sandbox-studio/v0.43.0`, and nothing else of yours; GitHub sees your IP address, as with any request. **Check for updates** asks right away. A build that isn't a release, such as one from source, never checks.

To stop it, set **Settings → Updates** to **Off**. See [Update Studio](../getting-started/#update-studio) for the other modes.

### Updates

**Update now**, or **Install automatically** under **Settings → Updates**, downloads the release's archive and `checksums.txt` from GitHub, and checks the archive's build attestation with GitHub's API before it installs anything. With **Off** or **Tell me**, Studio downloads a release only when you choose **Update now**. The install script downloads from GitHub in the same way.

### microsandbox runtime

Studio runs computers on [microsandbox](https://docs.microsandbox.dev). When Studio starts and microsandbox is missing, or older than the release this Studio needs, it downloads that release from microsandbox's GitHub releases. A newer microsandbox, or one you installed yourself somewhere else, is left alone. There is no switch: without it, no computer runs.

### Images

A computer starts from Studio's base image, which Studio pulls from `ghcr.io` the first time a computer needs it, and again after an update that brings a new one. A teammate's browser runs on the browser image, pulled from `ghcr.io` the first time a teammate opens a browser. A [template](../templates/) pulls the image it names from that image's registry when you build it. While the base image isn't on disk yet, `studio doctor` and **Settings → Diagnostics** ask `ghcr.io` whether it can be pulled. Pulls are anonymous, unless Docker on this machine has a saved login for the registry.

### Memory embeddings

[Memory](../memory/) finds notes by meaning with a small model that runs on this machine. The first time something is stored in memory, such as a fact a teammate learned or one you added, Studio downloads two files into its data directory and checks each against a pinned SHA-256:

- llama.cpp, the library that runs the model, from [llama.cpp's GitHub releases](https://github.com/ggml-org/llama.cpp/releases) (on Linux arm64 from [llama-cpp-builder](https://github.com/hybridgroup/llama-cpp-builder/releases)). It is MIT licensed.
- EmbeddingGemma 300M, about 334 MB, from [Hugging Face](https://huggingface.co/ggml-org/embeddinggemma-300M-GGUF). It is Google's model, provided under the [Gemma Terms of Use](https://ai.google.dev/gemma/terms) and the [Gemma Prohibited Use Policy](https://ai.google.dev/gemma/prohibited_use_policy). Studio uses it only to turn memory text into vectors on this machine.

An empty memory downloads nothing. To keep it empty, turn off **Learn from its chats** in each teammate's settings under **Knowledge → Memory**, add no facts yourself, and don't ask a teammate to remember anything. Without the model, memory search matches words only. To use a llama.cpp you already have instead of the download, set `STUDIO_LLAMA_LIB` to the directory of its libraries; the model is still downloaded.

### Claude Code

Claude Code is Anthropic's software, so Studio doesn't ship it, nor Claude's chat adapter, which brings Anthropic's Agent SDK. A computer whose teammate runs Claude Code downloads it on its first start, from Anthropic's official distribution, through the computer's own network fence, and checks it against the checksums Studio pins for its version; the adapter comes from npm's registry, which the computer reaches only while that install runs. A teammate on a Claude subscription keeps it up to date by itself; the computer's **Details** shows the version.

### Harness versions

When you look for an update of a computer's Claude Code, Codex or OpenCode, Studio asks npm's registry, or GitHub for OpenCode, for the newest release, and keeps the answer for a while. It also asks once a day for the ones your teammates run, unless **Settings → General → Update coding agents** is **Off**.

### MCP catalog

When you search the catalog of [MCP servers](../mcp-servers/), Studio searches the official MCP Registry. When you add a server by its link or package name, Studio reads the package from npm or PyPI, or the repository from GitHub. For a server that is a container image, it asks the image's registry which image the tag means: when you open its form and when you install it. **Check for updates** on a server's page asks npm, PyPI or the image's registry for a newer version. Studio makes these requests itself, so your browser never contacts these sites. It reads them as data and runs nothing on this machine.

## What goes to your AI provider

Besides the agents' own sessions, Studio calls a small, cheap model for a few jobs of its own: **Studio's own model**, chosen under **Settings → AI providers**. **Automatic** takes your teammates' provider; **Off** turns these calls off. The calls go from this machine to that provider, with your key or sign-in, and count against a daily budget. A Claude subscription can't be Studio's own model: it signs in on the computer, where Studio can't call it.

A teammate on a Claude subscription talks to Anthropic straight from its computer: Studio passes those connections through without opening them, so neither the sign-in nor the conversation goes through Studio's interception. Adding the teammate asks whether to allow `api.anthropic.com` and `claude.ai` for its computers; the two rules are on **Network**, to remove. See the [threat model](../threat-model/#anthropics-hosts-are-a-channel-studio-cant-watch).

| Job | What it sends | Turn it off |
| --- | --- | --- |
| [Memory](../memory/#what-leaves-the-host) | Parts of a teammate's conversations, to pull out facts and a summary; facts, to tidy them | **Learn from its chats** and **Tidy every night**, per teammate under **Knowledge → Memory** |
| [Assisted network reviewer](../network/#assisted-and-the-ai-reviewer) | A request's host, port, method and path, the page it belongs to, and the computer's last prompt | Pick **Guarded** or **Locked** as the security level |
| [Lead](../lead/) | The facts of the day and short notes of each teammate's turns | Untick every day under **On** in Lead's settings; it then calls the model only when you ask it something, make a plan or a standing order runs |
| [Tool sentences](../mcp-servers/#a-sentence-for-each-call) | An MCP tool's name, description and schema, never a call's values | No switch; a tool's sentence is written once |

The reviewer never sees secrets, request bodies or secret placeholders. Studio rejects extracted facts that look like credentials, but keep secrets out of conversations anyway.

## What the computers reach

Computers, teammates' browsers and MCP servers' VMs reach the network only through Studio's gateway, under your rules: a host no rule covers waits for your answer, depending on the security level. That includes the agents' calls to your provider, where the gateway puts the real key in place of a placeholder, and package installs during a template build. Studio looks up a name for a computer only when the computer may connect to it. See [Network rules and approvals](../network/).

## Services you add

Studio connects to a service on your behalf only after you add it, and only for what you use it for:

- **Git forges** you add: pushes you approve, pull requests and their comments. See [Git review](../git-review/).
- **AI providers**: subscription sign-ins and their refreshes, the model list of an OpenAI-compatible endpoint, and the utility model above.
- **MCP servers** reached by URL: Studio connects to them when a teammate's agent calls a tool. See [MCP servers](../mcp-servers/).
- **AWS access keys** among your secrets: AWS's token service, to make the short-lived credentials a computer asks for. See [Secrets](../secrets/#aws-access-keys).

## Reports stay on your machine

The diagnostics report under **Settings → Diagnostics** replaces names, hosts, paths, addresses and emails before you see it, and Studio never sends it anywhere: you copy or save it, and attach it to an issue if you choose. A [report a teammate offers](../chat/#reports-for-studios-developers) works the same way: you read and edit it, and it reaches GitHub only if you send it from your own browser and account. See [Report a problem](../troubleshooting/#report-a-problem).
