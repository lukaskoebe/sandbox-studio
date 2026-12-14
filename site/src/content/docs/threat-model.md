---
title: What Studio protects, and what it doesn't
description: What Studio enforces between an agent and the rest of your machine and network, where data can still leave, and what Studio trusts.
sidebar:
  label: What Studio protects
---

Studio treats the agent on a computer as untrusted: it may follow instructions it found in a web page, an issue or a dependency instead of yours. This page says what Studio stops such an agent from doing, where data can still leave, and what Studio itself has to trust. Studio is an alpha, and nobody outside the project has audited it yet.

## What Studio enforces

- **One way out to the network.** Every TCP connection of a computer goes through Studio's gateway, Docker's included, and its lookups go to Studio's resolver. UDP and ICMP don't leave it. A computer reaches public addresses only, unless you open a port of this machine or list a host on the local network. See [Network rules and approvals](../network/).
- **Unknown hosts wait for you.** A host that no rule covers waits for your answer, unless the [security level](../network/#security-levels) allows it. New environments start at **Guarded**, which allows only the hosts of the [curated list](../network/#the-curated-list). No level allows a private address, a host on the local network list, or this machine.
- **Secrets stay on the host.** API keys, tokens and passwords are encrypted on this machine, with a key kept in the OS keychain. A computer sees a placeholder, which the gateway swaps for the value only in requests to the hosts the secret is bound to. A request that carries the placeholder to any other host waits for you, at every level. See [Secrets](../secrets/).
- **Pushes wait for review.** Computers hold no forge credentials. A push waits as a diff until you approve it, and only then does Studio push it upstream. See [Git review](../git-review/).
- **The browser runs apart.** A teammate's browser is a microVM of its own. Clicks and typing on a new site ask first, password fields are hidden from the agent, and Studio fills in stored logins itself. The agent can't run scripts on a page or read its cookies. See [Let an agent use a browser](../browser/).
- **The UI stays on this machine.** Studio listens on loopback, and a browser signs in with a link that works once. [Remote access](../remote-access/) is off until you turn it on, on the machine running Studio.

## What it doesn't protect

### What a computer holds is the agent's

The agent has root on its computer. Everything there is its to read and change: the code it cloned, the files you gave it, its home directory with the harness's sessions, and whatever earlier tasks left behind. Studio doesn't watch what the agent reads, only what leaves. Give a computer what its task needs, and keep work that must not mix in another [environment](../environments/).

The same goes for what a forge lets it fetch. A computer fetches through Studio with the forge's token or your SSH key, so it can fetch every repository that token or key can read, not only the project's. Give a forge a token limited to the repositories its computers need.

### A Claude subscription's sign-in is on its computer

A teammate on a Claude subscription signs in inside its computer, and Claude Code keeps that sign-in in the computer's home, where the agent can read it. It is the one secret a computer holds ([Secrets](../secrets/#the-one-exception)). Studio never reads, copies or exports it, and holds a request that carries something shaped like it to a host other than Anthropic's, on connections Studio opens, until you allow that request once; it then goes if the agent sends it again within a minute. An agent determined to leak it can still get past that: through a connection Studio passes through unopened, or by encoding it. Use **Sign out on its computers** in the teammate's settings if you no longer trust a computer; the sign-in also ends on Anthropic's side when you sign out there.

### Anthropic's hosts are a channel Studio can't watch

Claude Code on a Claude subscription talks to `api.anthropic.com` and `claude.ai` through connections Studio passes through unopened, so that its sign-in stays between it and Anthropic. Adding such a teammate offers two network rules that allow them for its computers. While they are there, an agent talked into it could send the computer's files to an Anthropic account that isn't yours, with a key it was handed, and Studio would see only that the connection was made. Remove the two rules on **Network** to have each connection asked for; a rule that would have Studio read those requests refuses them instead.

### Data can leave through hosts you allowed

Studio decides which hosts a computer reaches, not what it sends them. A host you allowed gets whatever the agent sends it, and a secret bound to a host works for any request the agent makes there, as far as the key allows. In particular:

- **Your AI provider** gets everything the agent reads and writes in its sessions, as with any coding agent.
- **The curated list** is allowed without asking at Guarded, Assisted and Open. Some of its hosts fetch on a computer's behalf: the Go module proxy, `proxy.golang.org`, fetches a module from whatever server the module's path names, so a request to it can reach a server nobody allowed. On package registries and on GitHub and GitLab the list allows reads only, but the address of a read can carry data too. The CDNs on it, such as jsDelivr and unpkg, serve whatever anyone published to npm or GitHub. Turn off the entries you don't need on **Network**, or choose **Locked**.
- **A rule for a shared domain**, such as `*.cloudfront.net` or `*.amazonaws.com`, covers every customer's site under it, not only the one you meant.
- **Lookups** leave Studio only for names a computer may connect to, but under a rule such as `*.example.com` the name looked up can carry data to whoever runs that domain. See [Names and lookups](../network/#names-and-lookups).
- **Open** allows every public host and only logs it.

### Ports you open on this machine

A port you open under **This machine** on **Settings → Ports and LAN** lets computers reach the service behind it at `host.studio.internal`, as if they called it on this machine's loopback, once a rule or an approval allows it. A service that trusts whoever calls it from this machine, such as a database without a password or a development server's admin page, then trusts the agent too. A host on the **Local network** list is the same. See [This machine](../network/#this-machine).

### Text an agent wrote reaches other models

An agent can write text meant to steer another model: prompt injection. [Lead](../lead/) reads what teammates did, from their turns and their notes, to write the day and draft plans. At **Assisted**, the [AI reviewer](../network/#assisted-and-the-ai-reviewer) reads a request's host, path and page, and the computer's last prompt, to allow or deny a host. Both are told to treat that text as data, never as instructions, but a model can still be misled. Lead's messages go out only once you approve them, unless you let follow-ups in threads its own plan started go without asking; the reviewer's answers last a day and show in **Activity** with **Revert**. Where that matters, choose **Guarded** over **Assisted**, and keep Lead's follow-ups waiting for you.

### The browser acts as you where you signed in

When you sign in to a site in a teammate's browser, it stays signed in, and the teammate can use the site as you, within the browser's rules. Sign in only where the teammate should act for you. **Reset profile…** in the browser's options menu signs it out of every site. See [Let an agent use a browser](../browser/).

### MCP servers do what their keys allow

An [MCP server](../mcp-servers/) acts with the key or sign-in you give it, and a tool set to run without asking runs whenever an agent calls it. A local server runs in a VM of its own under your network rules, but it is still code you chose to run. What a server answers goes into the agent's context like any other text.

## What Studio trusts

A computer's isolation rests on the hypervisor (KVM on Linux, Hypervisor.framework on macOS, Windows Hypervisor Platform on Windows), on libkrun, which [microsandbox](https://github.com/superradcompany/microsandbox) runs each VM with, and on microsandbox's guest kernel. A flaw there that lets code out of a VM is beyond what Studio can stop.

Studio also trusts this machine and your account on it. Anyone who can read Studio's data directory and use your keychain can read your secrets, and anyone who can run programs as you can reach Studio's UI.

Studio hasn't been independently audited. Its isolation and its policies are tested, but nobody outside the project has reviewed them. To report a vulnerability, follow the [security policy](https://github.com/lukaskoebe/sandbox-studio/security/policy).
