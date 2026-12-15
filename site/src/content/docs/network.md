---
title: Network rules and approvals
description: Decide what a computer's traffic can reach, and what happens when a host is unknown.
---

Every TCP connection of a computer (a small VM) goes through Studio's gateway, including connections made by Docker containers inside it. DNS uses Studio's resolver (see [Names and lookups](#names-and-lookups)). UDP and ICMP are blocked. Outbound connections go to public addresses only, unless you open a port of [this machine](#this-machine) or list a host on the [local network](#local-network).

## Unknown hosts wait for you

When a computer reaches a host not covered by a rule, Studio holds the connection and asks you. The request waits on **Home** under **Needs you**, on the teammate's page and at the top of **Network** under **Needs you** too, and on Studio's other pages in the **needs you** list at the right of the top bar. Each place shows it as the same row: its kind, the teammate, the computer and how long the connection is still held, then the host. The computer's screen shows a count such as **2 requests need you**, and **Network** in the sidebar says how many wait.

The row's **Allow** and **Deny** add a lasting rule for the teammate's choice of computers, so the next connection to the host doesn't ask; hover on them to see whom the rule covers. The arrow beside **Allow** picks another answer at once: **For 1 hour**, **Once, with no rule** while the connection is held, or a rule for only this computer, the teammate's computers or every computer. Its **More** item, or choosing the row anywhere else, opens the row in place with all its choices; **Show less** folds it again.

Opened, **Always allow** and **Always deny** add a lasting rule; the buttons follow **For** below, such as **Allow for 1 hour** or **Deny once**. When the request offers several host patterns, such as `registry.npmjs.org` and `*.npmjs.org`, pick one first. **Options** has two rows:

- **Who**: the whole **Environment**, the teammate's computers, or only this computer. The teammate's **New rules cover** setting picks the default. **Any port** makes the rule cover every port instead of the request's default ports.
- **For**: **Always**, **1 hour**, or **Once**, which answers this request, and other GET requests to the host that wait with it, and adds no rule; any other request asks again. **Once** is offered only while the connection is still held. A page's CORS preflight, which a browser sends before a request such as a POST to another site, shows that request and says it is the preflight; **Once** lets both through. When Studio refuses a page's request, the page and DevTools show why, such as "waiting for approval", instead of a CORS error.

**Why? (saved on the rule)** keeps a note with the rule. **Ignore** refuses the request this time without a rule. Its **Options** list the scopes narrowest first: only the computer that asked, the teammate's computers, or every computer in the environment. Which one a request starts with is set per teammate, under **Network → New rules cover** in its settings.

Studio holds the original connection for up to 60 seconds, and the row counts down, such as **Held, 42 s left**. If you allow it before the hold expires and the client is still waiting, Studio releases that same connection and the original operation continues. If the client gives up or the hold expires first, the connection closes, and the row says **No longer held**: **Allow** makes the rule, so the client's next try goes through, and **Ignore** in the opened row drops the request. Other requests that hold an action, such as a tool call waiting for a review or a command that asks for credentials, count down on their row the same way.

Requests one computer makes together share a row, such as **Network access · 3** with the hosts: **Allow all** gives each host the rule its own row's **Allow** would, and the arrow beside it allows them for an hour; **Deny all** denies them, **Ignore all** refuses them this time without making a rule, and **Each** splits them into a row per host. A browser page's requests share a row the same way. The same answers, **Ignore**, **Deny** and **Allow** with its arrow, are on the computer's screen, where the count opens them and its rules are lasting ones for that computer (**Review individually** opens them one by one), and in the computer's **Connections**, on each request and for all of them. Its requests that gave up are kept under **Gave up waiting**, answered for their next attempt. A computer has at most 100 requests waiting: past that, a connection to a new host is refused at once and says why, until you answer some.

### Scans

A computer that tries many addresses, or many ports, in a few seconds is scanning: 8 or more addresses of one network on one port, or 8 or more ports of one address, within 10 seconds. Only connections to an address count; a name never makes a scan. Rather than a row per address, the scan is one row, such as **api tried 30 addresses on port 8080** with `198.18.0.1 to 198.18.0.30 · in 4 s · looks like a scan` under it:

- **Ignore all**, the first choice, refuses the scan's requests this time without making a rule.
- **Allow range…** (**Allow ports…** for a scan of ports) opens the row to make one rule for the whole scan, such as `198.18.0.0/24` on port 8080, for this computer, the teammate's computers or every computer, always or for 1 hour.
- **Each** splits it into a row per request.

While the row waits, the scan's further attempts are refused at once and counted on the row. A web request is told why: "Studio refused this as part of a scan of 198.18.0.0/24 port 8080. Say what you are looking for, or suggest a rule with `studio suggest rule-add`." If the computer's agent has a chat running, it gets the same words once per scan, from Studio.

To hear of a held connection while Studio isn't in front, choose **Enable notifications** under **Settings → Notifications**. You can also answer in the [terminal UI](../tui/) or with `studio approve` and `studio deny` (see [CLI](../cli/)).

![A network request waiting for an Allow or Deny decision](../../assets/screenshots/approval.jpg)

The **Network** page, under **Environment** in the sidebar, starts with the requests that wait for you, if any; then it sets the security level, lists your rules, sorted by domain, with search and filters, then the curated list and the tracker list. The **Activity** page lists what was decided; its **Network** filter shows only connections. To see what one computer reached and what waits, open its **Details** tab and choose **Show…** next to **Connections**. What waits for you is on top, to answer there. Below it, the connections are newest first, and a domain reached more than once is one row, with its subdomains (`api.github.com` and `codeload.github.com` under `github.com`): it shows how many connections, the latest one's verdict, a tally when the verdicts differ, and opens to each connection.

## Names and lookups

A lookup leaves Studio only for a name the computer may already connect to: one a rule covers, or that its security level allows. Any other name gets an address of Studio's, and connecting to it asks you as usual; until the name is allowed, `dig` shows that address. So a lookup carries data only to a domain the computer may connect to anyway: under a rule such as `*.example.com`, a lookup of any name below it reaches whoever runs `example.com`, as a connection would. At **Open**, every public name is looked up. See [What Studio protects, and what it doesn't](../threat-model/).

- TXT, MX and SRV lookups come back empty, and Connections says so. A tool that needs those records, such as `mongodb+srv://`, needs a rule for the name first.
- A name under no real top-level domain, such as `metadata.google.internal` or `nas.local`, fails at once, unless a rule or the [local network](#local-network) list covers it.
- A name a deny rule refuses doesn't exist for the computer.
- Only Studio's resolver answers. Asking another one, as in `dig @1.1.1.1`, fails, over TCP too. A computer made by Studio 0.46.0 or older can still ask others over TCP until you rebase it, and so can an MCP server on this machine until you delete it and add it again.
- A name that resolves to a private address, such as a host behind a VPN, doesn't resolve either until it is on the [local network](#local-network) list, even if a rule allows it. Connections says so, with the address.

Studio asks the resolvers this machine uses, and follows them when they change, so a VPN you connect later is asked too.

## Security levels

Each environment has a security level, set under **Security level** on the **Network** page. It decides what happens when no rule matches a host. Rules always win, whichever way they allow or deny.

| Level | When no rule matches |
| --- | --- |
| **Locked** | Ask for every host. |
| **Guarded** | Allow the curated hosts (see below) and ask for the rest. New environments start here; the page marks it **Recommended**. |
| **Assisted** | Allow the curated hosts. An AI reviewer decides the rest, and asks you when it is unsure. |
| **Open** | Allow public hosts and log them in **Activity**. Deny rules and the tracker list still apply. |

A teammate can have its own level, under **New hosts** in its settings, stricter or looser than the environment's; **Environment default** follows the environment's. Environments that existed before levels were introduced are Locked, so nothing opens up on upgrade. At every level, a secret reaches only the hosts it is bound to, and a level never allows a private address or a host on the local network list.

## The curated list

The **Curated list** on the **Network** page lists the development hosts Studio allows at Guarded, Assisted and Open: package registries, toolchain downloads, container registries, read access to code forges, and content delivery networks. Each entry has a switch. Switch an entry off for an environment, and its hosts ask you like any other.

On package and container registries (npm, crates.io, RubyGems, Docker Hub, GHCR, Quay) and on GitHub and GitLab, the list allows reads only, and the entry says so: an install, clone or pull goes through, and a push or publish asks, with the request on its card. A rule for the host allows everything. Studio reads these requests over its own certificate, so a tool with a certificate store of its own, such as a JDK installed with mise, needs Studio's certificate authority there or a rule for the host.

## Trackers

**Block trackers in the browser**, on the **Network** page, is on unless you turn it off: the browser's requests to the domains of the built-in tracker list are denied without asking, unless a rule allows the host.

## Assisted and the AI reviewer

At Assisted, a host that no rule and no curated entry covers goes to an AI reviewer first. The reviewer answers from the host, the port, the request's method and path, the page a browser request belongs to, and the computer's last prompt. It never sees secrets, request bodies, or secret placeholders. Its allow or deny lasts a day and appears in **Activity**, with a **Revert** that undoes it. The level's card names the reviewer's model and provider. The reviewer answers at most 60 questions an hour for one computer; past that, the computer's new hosts ask you. Without a provider that has a utility model, Assisted asks you like Guarded does.

## Add a rule

On the **Network** page, choose **Add rule**. Enter a host such as `api.example.com` or `*.example.com`, an IP address, a range of addresses such as `198.18.0.0/24`, or `*`; a wildcard covers the root host and its subdomains, and a range covers connections to its addresses but no name. Add comma-separated ports and ranges of ports, such as `22, 8000-8100`, or leave ports empty to match every port. Under **Scope**, choose whether the rule applies to the whole environment, one teammate, one computer, or the VM of one local [MCP server](../mcp-servers/#local-servers), and add a **Note** if you like.

![The Add rule dialog for a Proxy rule, with host, ports, action, headers, scope and note](../../assets/screenshots/rule-dialog.jpg)

| Action | Use it for |
| --- | --- |
| **Allow** | Let matching connections through without a custom header rule. |
| **Proxy** | Let Studio handle HTTP and HTTPS requests and set request headers, such as an authorization header. |
| **Caddy** | Apply a restricted Caddyfile rule to rewrite, answer, or proxy HTTP requests. |
| **Deny** | Block matching connections. An environment-wide deny always wins. |

A **Proxy** rule's **Advanced** options set the upstream, the Host header, the SNI and a CA; **Insert secret** puts a placeholder into a header. A **Caddy** rule offers **Insert example**.

Check **Only in the browser** to limit a rule to the pages Studio's browser loads: the computers' own connections to the host still ask, or follow their other rules. The rules list marks such rules **browser only**.

The rules list shows each rule's scope, its note (**Add note** adds one), and where it came from: added by you, approved on a card, curated, or by the reviewer, with a countdown for a rule that expires. Filter it by scope, action and origin; the scopes **MCP server** and **Browser** show the rules of an MCP server's VM and of a teammate's browser, which name the server or the teammate. **Unused** shows the rules that are 30 days old with no connection in 30 days, and **Delete unused** removes them. A teammate's settings list its own rules and the environment's under **Network → Rules**.

An environment-wide deny always wins. Otherwise a computer's rules come first, then the teammate's, then the environment's. Within each, the most specific host wins (an address beats a range of addresses), then a rule with ports, then a rule for a method and path, and a deny beats an allow.

Proxy and Caddy rules handle HTTP and HTTPS requests inside Studio. Studio installs a per-environment certificate authority in each computer so it can intercept TLS for these rules. A host-bound secret also uses this path when Studio needs to replace its placeholder.

## Rules a teammate suggests

A teammate can suggest a rule for its computer or for itself, or a change to one of those rules or its deletion, with `studio suggest`. Nothing changes until you apply it, and the teammate doesn't wait for you: you get no notification, and the card is marked **Proposed** and names what it changes, such as *Adds to* `network.rules`. It shows on the teammate's home, on Home, and above the rules on the **Network** page, where a banner counts the **proposed changes**. **Details** shows the rules for the host before and after, the teammate's reason in its words, and under **As a change to the environment file** the rule as lines of that file, beside the host's other rules.

**Apply** adds, changes or deletes the rule as the rule dialog does. **Edit first** lets you change the rule's ports, whether it is for the computer or for all of the teammate's computers, its method, path and note before you apply it; the host and the action stay the teammate's, and the teammate is told that you edited it. If the rules for the host changed since the teammate suggested it, the card says it can't be applied as it is: **See both** shows the rules as they are now beside the proposed one, and **Ask** *the teammate* **again** declines it with a note of what changed. **Decline…** takes a note, which the teammate reads in the thread it suggested the rule in. A teammate can't suggest a Proxy or Caddy rule, a rule for the whole environment, or one for every host.

## Use a secret in a proxy rule

For a **Proxy** rule, enter a header value with a secret placeholder, for example `{secret.API_TOKEN}`. Studio replaces it only for HTTPS requests to a host that the secret is bound to. See [Secrets](../secrets/).

For a **Caddy** rule, the field accepts the body of a Caddy site block, not a full server configuration. This example proxies requests to an HTTPS API and adds a bound secret as a header:

```text title="Caddyfile"
reverse_proxy https://api.example.com {
  header_up X-Api-Key {secret.API_TOKEN}
}
```

Create the secret first and bind it to `api.example.com`. Studio checks Caddy rules before saving them. Rules support a limited set of request handlers and fixed public upstream hosts; imports, file access, environment lookups, extra listeners, and arbitrary Caddy modules are not available.

## This machine

Computers never reach the machine Studio runs on, so `ssh you@192.168.178.20` or `curl localhost:3000` from a computer fails: `localhost` is the computer itself, and this machine's own addresses are refused. To let computers reach a service here, open its port under **This machine** on **Settings → Ports and LAN**. Computers then connect to `host.studio.internal` on that port, for example `ssh you@host.studio.internal`, and Studio connects them to the port on this machine's loopback, so a service listening on `127.0.0.1` or `0.0.0.0` answers. Each connection still needs a rule for `host.studio.internal` or an approval; a security level never allows it. Studio's own ports stay closed. Agents are told this name, and that a closed port is yours to open, so they ask you instead of trying `localhost`.

## Local network

Computers reach public addresses only, so a NAS at `192.168.178.20` or a host behind a VPN, such as `git.example.local`, is unreachable by default. To let computers reach one, add it under **Local network** on **Settings → Ports and LAN**:

- A **name** or a wildcard such as `*.example.local`. Computers use the name as it is.
- A **private IPv4 address**, such as `192.168.178.20`, or a **range**, such as `192.168.178.0/24`. Computers can't connect to private addresses directly, so they use the name the list shows, `192-168-178-20.lan.studio.internal`; rules and approvals name the address itself.

Ports default to 80 and 443; list others, such as 22 for SSH. **Edit** changes an entry's address or ports in place. Adding an entry, or an edit that lets computers reach more, asks you to type the host first, so none is listed by a slip or by someone else's instructions. Each connection still needs a rule or an approval, never a security level. Approvals, rules, and imported environment files never add to the list, and loopback, link-local, and this machine's own addresses stay unreachable: use **This machine** for those.

A computer made by Studio 0.38 or older can't look up names ending in `.local` at all, listed or not: `getent hosts git.example.local` prints nothing in it. If your list has such a name, the computer's **Details** tab says *Can't look up .local names*, with **Rebase…**. Rebase it once, onto the current base or its own template, and it resolves them; new computers do from the start.

An entry for one of this machine's own addresses, such as its address on your Wi-Fi, does nothing, so the list marks it and says so; the note's **Open port … under This machine** opens the entry's ports there, where computers reach them as `host.studio.internal`. A range that includes this machine's addresses names them: computers reach the rest of the range.

## Rules no computer can reach

A rule for an address no computer can reach, such as `127.0.0.1`, this machine's own address, or a private address that isn't on the local network list, is saved, but it never applies. The **Network** page marks such a rule with the reason and **Open Ports and LAN**.

## Requests from the browser

When the browser asks for a host, the request card shows the page's request, such as `GET /npm/lib.js`. **Always allow** and **Always deny** make a rule that covers only the browser, so the agent can browse a site without its computer being able to download from it. Next to the host patterns, the card offers the request's method and path, such as `GET /npm/*`; a rule for it covers only those requests, and a connection to that host that isn't web traffic is refused.

When you allow the browser to open a site, the site is allowed for the rest of the browser session too: the page's own requests, such as its scripts and images on the same site, no longer ask. Requests to other hosts, such as a CDN, still ask once each.

**Options** on the card has two rows:

- **Who**: the teammate's browser, **All browsers** of the environment, or **Browsers and computers**, which also lets the computers connect to the host. The default is **All browsers** when the teammate's approval scope is the environment, and its own browser otherwise.
- **For**: **Always**, **1 hour**, **This session** or **Once**. **This session** allows the site, or the host or pattern you picked on the card, in that teammate's browser until the browser stops, and adds no rule; with it, the deny button is **Deny once**. **Once** answers only this request. **This session** and **Once** make no rule, so **Who** is off for them.

The Allow and Deny buttons say how long they last, such as **Allow for 1 hour**.

Reports that Chromium sends sites on its own, such as Network Error Logging, are refused without asking. A page a deny rule blocks says so in the teammate's browser, with **Open the rule**.

## Browser and Git approvals are separate

The network policy controls which hosts a computer can reach. Browser actions that change a page can also need a **browser action** approval. Git pushes to a forge configured in **Settings → Git forges** use **Git push** review. A network allow does not approve either of those actions. When git connects over SSH to a forge's host, the card says *This is git over SSH*, points to the repository's `https://` URL, and offers **Add forge for** the host when Studio has none. See [Browser](../browser/) and [Git review](../git-review/).

## Standing answers

An answer you keep decides later requests without asking: a rule, a browser action allowed on a site, an MCP tool set to Allow from its card, credentials a teammate may have. **Settings → Standing answers** lists all of them for the environment in one table, including what you allowed only until a browser or a computer stops, which no other page shows.

Each row says whether it allows or denies, what it covers, whom it covers (everyone, a teammate or one computer), where it came from (set by hand, an approval, the AI reviewer or the curated list) and until when it stands. **Revoke** removes it, so what it covered asks again: the rule is deleted, the browser pattern removed, the tool put back at Review, the credentials asked for again. Each kind's own page still shows and edits its own in full.

From a shell, `studio answers` prints the same list and `studio revoke <id>` removes one; see the [command line](../cli/).

## An environment nobody watches

A request that nothing has allowed holds the teammate's work while Studio asks you. When nobody is there to answer, for a job that runs overnight or on a server, that wait only costs time. Under **Settings → Standing answers**, **Requests nothing answers** has two choices:

- **Ask me**, the default, holds the action and waits for your answer.
- **Deny at once** records the request as before and fails the action right away. A connection is refused with a message that says this environment asks nobody; a tool or an agent's own permission prompt is told the same.

It applies to every kind of request in the environment: connections, browser actions, MCP calls, credentials and agents' permission prompts. The requests still show under **Needs you**, so you can see afterwards what the work wanted; answering one covers the next try.

Allow what the work needs before it starts. `studio allow api.example.com --for 2h` makes a rule that ends after two hours, and `studio unknown deny` switches the environment; see the [command line](../cli/).
