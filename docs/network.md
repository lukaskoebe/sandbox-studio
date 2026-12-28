# Network, secrets and CA

Every TCP connection from a sandbox, including from containers inside it, goes through
Studio's gateway. Code: `internal/gateway` (SOCKS5, naming, interception), `internal/policy`
(rules and hold-and-ask), `internal/dnsproxy` (per-sandbox resolvers), `internal/caddyrule`
(Caddy rules), `internal/secrets` (vault), `internal/ca` (per-environment CA).

## The fence

microsandbox's own policy, fixed at creation (see [sandboxes](sandboxes.md#network)):
DNS only to the sandbox's resolver, TCP only to public addresses and only through the
gateway's SOCKS5 port, everything else denied. UDP is blocked, so QUIC falls back to TCP.
TCP to port 53 of a public address is denied too, by a rule ahead of the one that allows public TCP
(msb takes the first that matches): msb answers port 53 itself, and sends a query to a resolver the
guest picked, as in `dig +tcp @1.1.1.1`, there directly if the rules allow the address, past the
sandbox's resolver and the gateway. Now it answers NXDOMAIN. A VM keeps the rules it was created
with: a computer made by Studio 0.46.0 or older gets this rule at its next rebase or disk resize,
which create a new VM, as a fork does. An MCP broker VM gets it once its server is deleted and
added again, and a browser VM at Reset profile….
Private and host addresses are unreachable; host services are virtual hosts (below) or the
[agent channel](guest-agent.md). The environment's opt-ins are the exceptions, and the gateway
dials them: the ports of [this machine](#this-machine) it opened, as `host.studio.internal`,
and the entries of its [local network](#local-network) list.

## DNS

Each sandbox has its own loopback resolver (UDP and TCP, `dnsproxy`), so names can be mapped
back per sandbox. It records A/AAAA answers for IP→name lookups. Policy is applied at connect
time, and a lookup is itself a way out: a name reaches whoever runs its domain, with whatever the
sandbox wrote into it. So a lookup reaches the host's system resolvers only for a name the sandbox
may already connect to, on some port, without anybody being asked (`Engine.Resolvable`): a rule that
covers it, its security level (the curated list at `guarded` and `assisted`, public names at
`open`), or the hosts of a system VM or a template build. The rest is answered here:

- A name with no such permission gets a virtual address from `198.18.0.0/15`, which the gateway maps
  back to the name. A connection to it is decided, and held and asked about, like any other, and
  the gateway dials the name, so it doesn't matter what the sandbox was told. A rule made later
  gives the name real answers once the client looks it up again, within 30 s.
- Its other questions (AAAA, TXT, MX, SRV and so on) get no answers. One that no connection follows
  from, like TXT, MX or SRV, goes in the sandbox's connection log, once a minute per name. A tool
  that needs those records, such as `mongodb+srv://`, needs a rule for the name first.
- A name under no real top-level domain, such as `metadata.google.internal`, `nas.local` or a single
  label, gets NXDOMAIN at once, unless a rule or the local network list covers it. It can't be a
  public host, and nothing should wait on a card for it.
- A name that a [deny rule](#dns-level-deny) refuses gets NXDOMAIN, and a name on the
  [local network](#local-network) list gets virtual addresses for what the host's resolvers answer.
- An answer of the host's resolvers with an address that isn't public, for a name that isn't on
  the local network list, becomes NXDOMAIN whole (`Hooks.Private`), so a public name can't be
  pointed at the local network. An AAAA question gets no records instead, since a name may have
  public IPv4 addresses beside it, and a DNS64 address counts as the IPv4 address inside it.
  The sandbox's connection log says which address it was and that
  the name belongs on the list, once a minute per name: without that, an allowed host behind a VPN
  that isn't listed would only look like a name that doesn't exist.

The host's resolvers are the nameservers of `/etc/resolv.conf`, then 1.1.1.1 and 9.9.9.9, asked
in that order until one answers. The file is read again once it changes (`dnsproxy.System`, looked
at every two seconds at most), so a VPN that connects after Studio started is asked from then on.

**microsandbox's own filter is off.** microsandbox forwards a VM's DNS to the sandbox's resolver
and, with its rebind protection on, filters on the way: it drops answers with private addresses,
and since 0.7.16, which Studio got with 0.8, it answers every name under `.local` with NXDOMAIN itself, without asking the
resolver, unless the VM may reach all private addresses directly. No sandbox may, so
`.local` hosts behind a VPN on the local network list could not be looked up at all. `Create` therefore turns
the protection off (`DNSConfig.RebindProtection`), and the sandbox's resolver, the only one a VM
reaches, does the filtering above itself. Nothing else relied on it: the VM's firewall still
allows TCP to public addresses only, and the gateway checks every address it dials. A VM keeps
the setting it was created with, and so do its forks and what is restored from its checkpoints:
one made by Studio 0.38 or older gets a VM that looks `.local` names up at its next rebase or
disk resize. Until then its Details tab says so, if its environment lists a name under `.local`
(`runtime.RefusesLocalNames`, read from msb's stored configuration of the VM, once per VM).
- Names under `studio.internal` are answered here too: `198.18.0.1` for Studio's services,
  `198.18.0.2` for `host.studio.internal`, and a virtual address of its own for each
  `a-b-c-d.lan.studio.internal`.

If the policy can't be read, the lookup stays here. Some things look different as a result: until a
name is allowed, `dig` and `getent` show its virtual address, a name that doesn't exist looks like
it does (the card appears, and an allowed connection then fails to dial instead of the lookup
failing), and software that refuses private addresses by itself may count `198.18.0.0/15` as one.

## Gateway pipeline

Per connection (`gateway.go`). A failure to accept one (out of file descriptors, say) never
stops the gateway: it tries again after 5 ms, doubling up to a second, and logs once per streak.

1. Identify the sandbox from its SOCKS5 user (the sandbox ID) and password (derived from
   the gateway key, which only Studio and microsandbox know). A sandbox has at most 2048
   connections open through the gateway (`maxConns`): each takes two of Studio's file
   descriptors, and one sandbox shouldn't run Studio out of them for all. Past that the CONNECT
   gets a general failure, the Connections list shows it failed with "too many connections
   open", and the log says so at most once a minute. Only then does the client hear that the
   connection is open.
2. Name the destination: the SOCKS domain if the client sent one, else the sandbox's DNS
   map, else sniff TLS SNI or the HTTP Host header. Sniffing waits up to 5 s on ports 80 and
   443, 300 ms when the name is already known, 1 s otherwise, because some protocols (SSH)
   wait for the server to speak first. A name the client sends is lower-cased and loses one
   trailing dot; then it must be a host name or IP address, with no spaces and no wildcard.
   A sniffed name that fails this is ignored; a SOCKS domain that fails it is refused.
3. A name under `lan.studio.internal` becomes the address it stands for
   (`192-168-178-20.lan.studio.internal` is `192.168.178.20`), so the policy and the log see
   the address. An intercepted connection still serves the name: its certificate is for the
   name the client sent in SNI, and a Host header naming it passes as the address
   (`gateway.standsFor`). Other names under `*.studio.internal` are virtual hosts served by the gateway
   itself, e.g. `git.studio.internal` for [git review](git-review.md),
   `transfer.studio.internal` for the [copies between VMs](rebase.md#workspace-and-home-copy) and
   `mcp.studio.internal` for the [MCP servers Studio owns](mcp.md), except
   `host.studio.internal`, which goes on like any host.
4. Ask the policy (below). Without a decision, the connection is held.
5. Act:
   - `allow`: dial the **name** (not the IP the sandbox picked) and splice the bytes. The dialer
     takes public addresses only, plus the private addresses of a local network entry, and
     dials `host.studio.internal` on loopback if its port is open.
   - `proxy` and `caddy` rules, any web connection to a host a secret is bound to, and every
     HTTPS connection of a browser VM are intercepted: TLS is terminated with a certificate from
     the environment's CA, then each HTTP request is checked, rewritten and sent on over a new
     connection to the rule's upstream (the same host unless the rule names another). Non-web
     traffic under such a rule fails.
   - `deny`, a dismissed approval, or no answer in time: HTTP and intercepted TLS get a
     readable 403 (`X-Sandbox-Studio: refused`) telling the agent what happened and whether
     to retry, with the approval for `studio wait` while one waits; other protocols are closed.

Upstream dials refuse non-public addresses, so neither the gateway nor Caddy upstreams reach
the host or private networks. The exceptions are the environment's opt-ins:
[this machine](#this-machine)'s open ports and the [local network](#local-network) list.
`DialPublic`, which Studio uses for its own forge connections, never makes them.

## Rules

A rule (`store.Rule`) has a host pattern, ports and ranges of ports (`portRanges`, such as
8000 to 8100; neither = any port), an action (`allow`,
`proxy`, `caddy`, `deny`), a scope (sandbox, teammate or environment) and, for `proxy`,
headers to set (values may use `{secret.NAME}`) and where its requests go (see
[proxy rule overrides](#proxy-rule-overrides)); for `caddy`, a Caddyfile snippet.

A host pattern is a name, a wildcard (`*.example.com`), an IP address, or a range of addresses
such as `198.18.0.0/24` (`policy.ValidPattern`): IPv4 `/8` or narrower, IPv6 `/32` or narrower,
written masked. A range covers connections to its addresses, never a name that resolves into it.
Ranges of ports are stored in the `ports` column as text ("80,443,8000-8100"), so the database
needs no migration; up to 16 per rule. Environment files, suggested rules (`rule-add --ports
8000-8100`) and the rule dialog's Ports field ("22, 8000-8100") take them.

A rule also records its origin: `manual` for rules written on Settings → Network or through the
API, `approval` for rules created by approving or denying a request, and `reviewer` for a rule
the [AI reviewer](#ai-reviewer-assisted) made. `curated` is reserved: the curated list allows
hosts as a decision of the level, not as a rule, and Activity shows it (see
[security levels](#security-levels)). The origin is read-only and set when the rule is created;
rules from before origins existed are `manual`.

A rule can be browser-only (`browserOnly`). It covers the requests of the environment's browser
VMs and none of the sandboxes' own connections: the policy leaves it out of matching for a
connection or request that isn't a browser VM's (`Engine.active`), so it settles only
`network.request` approvals, doesn't terminate a sandbox's connections, and doesn't refuse a
sandbox's lookups. A browser request's card makes its rule browser-only unless the user picks
"Browsers and computers" in Options; the rule dialog has "Only in the browser", Settings → Network
marks such rules "browser only", and environment files keep the flag.

A rule can expire (`expiresAt`). From that moment it stops matching, and a sweep deletes it
within a minute. A request's Allow arrow and its Options offer "1 hour"; the API takes
`expiresAt` when a rule is created and on an allow or deny decision (it must be in the
future). Settings → Network counts down the time left.

A rule counts the connections it decides (`hits`) and when it last did (`lastHitAt`). The
policy counts them in memory and writes the counts about once a minute and at shutdown, so
the figures can lag by a minute. A rule is unused when it has decided nothing in 30 days and
is at least 30 days old; Settings → Network marks those, and `unused=1` shows only them.

A rule no sandbox can reach is saved, but it never applies, and since the connection is refused
before the policy is asked, it never gets a hit either. The API fills in `unreachable` with the
reason (`Gateway.Unreachable`, `gateway/reach.go`) when it lists, creates or updates a rule:
`localhost` and loopback addresses (the sandbox itself), this computer's own addresses (use
`host.studio.internal`), `host.studio.internal` on a port that isn't open, a private address or
port the [local network](#local-network) list doesn't cover, a `lan.studio.internal` name (rules
name the address), and addresses no entry can list, such as link-local ones. A name is never
flagged, since it may resolve anywhere, and neither is a deny rule. Settings → Network shows the
reason under the host, with a link to Settings → Ports and LAN, and the rule dialog warns on save.

Matching (`policy/match.go`):

- An environment-wide `deny` always wins, so it works as a fence.
- Otherwise sandbox rules beat teammate rules, which beat environment rules. Teammate rules
  apply only to sandboxes the catalog says that teammate owns.
- Within a scope: the most specific host pattern wins (`*.example.com` also matches
  `example.com`; an address beats a range, and a narrower range a wider one), then rules that
  name ports, then rules that name a request, then `deny` over
  `allow`.

Only when no rule matches does a [security level](#security-levels) decide, and then the user.

An agent can suggest a rule for its computer or its teammate, or a change to one or its
deletion, with `studio suggest rule-add|rule-change|rule-delete` ([agent
command](agent-cli.md#suggested-changes)). Nothing changes until the user applies it: the
Rules section shows a banner, "N proposed changes", that opens the cards, with the rules for
the host before and after. Apply goes through the rule dialog's own step
(`api.changeRule`, `suggest.createRule`/`updateRule`/`deleteRule`) and makes a `manual` rule;
it refuses a suggestion whose base, the rules for the host that apply to the computer, changed
since. Proxy and Caddy rules, environment-scoped rules and the `*` host can't be suggested.

### Request rules

An allow or deny rule can also name the requests it covers: `method` (`GET`, `HEAD`, `POST`,
`PUT`, `PATCH`, `DELETE` or `OPTIONS`; empty is any) and `pathPrefix` (a path ending in `*`,
such as `/repos/*`; empty is any path). Such a rule decides only requests on connections
Studio terminates, and a connection is terminated when a rule names its host's requests: the
browser VM's HTTPS always is, so is a connection that a host rule allows when a request
rule names its host, and so is a connection the curated list allows to one of its
[read-only hosts](#curated-list). The other requests of the host are decided by its host rules as before.
Connections are matched without request rules, so a connection is never decided by one.

Paths are matched after cleaning (dot segments and doubled slashes resolved). An allow covers
only a path that is already clean: `/repos/../x` isn't covered by `/repos/*`, since the upstream
might read it as `/x`. A deny matches the cleaned path, so it can't be walked around. A backslash
counts as a slash, and the whole path is matched, however little of it an approval shows.

Methods are matched ignoring case, since some upstreams take `delete` for `DELETE`. A request
with a method-override header (`X-HTTP-Method-Override`, `X-HTTP-Method`, `X-Method-Override`)
may be any method to the upstream: a rule that names a method covers it only if it is a deny
(`policy.methodFits`), so an allow of `GET /x/*` doesn't let a `GET` that says `DELETE` through,
and a deny of `DELETE /api/*` refuses a `POST` that might be one.

A connection a rule's host and ports name goes through only if Studio can read its requests. One
whose first bytes aren't HTTP or TLS within the gateway's wait, such as SSH or a method Studio
doesn't know, is closed and shows its reason in Connections: otherwise it would pass a deny rule
just by not looking like web traffic. Give the rule `ports` to leave a host's other ports alone.

A browser request's approval offers the request's first directory as a rule, such as `GET
/repos/*` (see [approvals](approvals.md#network-approval-cards)).

## Trackers

A browser VM is denied the built-in tracker list without being asked: `internal/policy/trackers.txt`,
shipped with Studio and versioned. Its domains are measurement, audience, session-replay and
ad-delivery services, in the spirit of EasyPrivacy; an entry also covers its subdomains. The
check comes after an explicit rule (an allow rule for the host wins, a deny rule denies) and
before any approval, site approval or security level. The environment switch "Block trackers in the browser"
(`environments.block_trackers`, on by default) turns the list off. Each denial shows in Activity
as "Denied · tracker", one row per host with its attempts.

## Chromium's own requests

Chromium calls Google's services on its own: sign-in, sync, component updates, network time,
autofill, model downloads and its new tab page. Each would ask the user about a host no page
needed. The guest agent writes managed policies to `/etc/chromium/policies/managed/` before it
launches agent-browser (`internal/guest/browser_policy.go`), which turn most of them off.
Three calls go out anyway, with Chromium 155: the check for signed-in Google accounts
(`accounts.google.com/ListAccounts`), the push messaging check-in
(`android.clients.google.com/checkin`) and the component updater
(`update.googleapis.com/service/update2/`). A browser VM's requests to these paths are denied
without asking (`internal/policy/chromium.go`), after the rules, so an allow rule lets them
through. Each shows in Activity as "Denied · Chromium's own", with the reason. Other paths of
the same hosts, such as a Google sign-in page, are decided as usual.

Chromium also uploads reports to the sites it visits: Network Error Logging, the Reporting API
and CSP violation reports, each to a host the site names, such as `a.nel.cloudflare.com`. They
are denied the same way, by what they are rather than by host
(`isReport` in `internal/gateway/request.go`): a POST with a `Content-Type` of
`application/reports+json` or `application/csp-report`, and the CORS preflight before one (an
OPTIONS with no `Sec-Fetch-Mode`, asking for POST with only `content-type`). A page's own
requests carry `Sec-Fetch-Mode`, so its preflights are decided as usual.

A page's CORS preflight (an OPTIONS with an `Origin` and an `Access-Control-Request-Method`) is
decided as the request it asks to send: `HTTPRequest.Preflight` holds that method
(`requestInfo`). A request rule naming the method covers the preflight too, so "POST /v1/*"
lets its preflights through and a deny of it refuses them. The card shows the request, such as
"POST /v1/items", and says it is the preflight. "Once" on it lets the preflight through, and
then the request it asked about (`internal/policy/preflight.go`): once, from the same sandbox,
with the same method and path, within 30 seconds. Without that the request would raise a card
of its own after the preflight passed.

Studio's own answers (refusals, a 502 when the upstream can't be reached, a 421) carry
`Access-Control-Allow-Origin` with the request's `Origin`, credentials allowed and
`X-Sandbox-Studio` exposed (`writeRefusal`). A page, and DevTools, then show why, such as
"waiting for approval", rather than a CORS error. They hold nothing of the upstream's, and a
refused preflight still fails, as a preflight needs an OK status.

## System VMs

The VMs of subscription logins (`claude-login`, `codex-login`, `claude-utility` and
`codex-utility`, see [subscription logins](teammates.md#subscription-logins)) reach only the hosts
their kind needs, listed in `internal/policy/system.go`. The rules still decide first, so a deny
rule the user set holds. Any other host is refused without a hold and without an approval card.

A template build's VM (`build-<job>`) reaches the hosts its own steps download from on ports 80
and 443 without anyone being asked, at every security level: the Debian archives and Docker's
apt repository, mise's version lists, Node.js, Go, Python's version index and its precompiled builds on GitHub, the Sigstore trust roots mise checks their attestations against and the
Nix releases (`BuildHosts` in `internal/policy/system.go`). A deny rule still wins. Any other host,
such as one a spec's `setup` script fetches from, is held and asked as for any sandbox.

## Network settings

Two sections of the Settings page ([frontend](frontend.md#routes)) show the network. The
private hosts list and this computer's ports are edited under Settings → Ports and LAN:

- **Settings → Network** (`web/src/routes/e.$env.settings.network.tsx`) starts with an intro
  and the environment's [security level](#security-levels), then lists the
  rules, the [curated list](#curated-list) with a switch for each entry, and the tracker list with
  its switch. The rules' search and scope, action, origin and unused
  filters are URL search params (`q`, `scope`, `action`, `origin`, `unused=1`), so a filtered
  view can be shared. The filters sit on top of the rules' card. Each rule shows its action as
  a word with a mark, its scope with the computer's, teammate's or environment's mark (or, for
  a rule of one of Studio's own VMs, the MCP server's title or "<teammate>'s browser"; the scope
  filter offers both as "MCP server" and "Browser"), and its
  age, followed by how it came to be unless it was written by hand ("approved", "by the
  reviewer"); an unused rule has an "unused" chip, and a rule without a note offers Add note on
  hover. Delete unused removes the unused rules the filters show, after a confirmation. Rules are
  sorted by registrable domain: the last two labels, or three under a short list of two-label
  suffixes such as `co.uk` (`web/src/lib/network-rules.ts`). No public suffix list is used. A
  domain with several rules gets a heading row, with its rules indented under it. The curated
  list shows its entries in columns by group, each with its switch and its host count, which
  opens the hosts.
- **Settings → Activity** (`web/src/routes/e.$env.settings.activity.tsx`) lists every decided
  approval of the environment, newest first; its Network chip (`?kind=network`) shows the network
  ones: the ones you decided, and the ones a level, the curated list or the
  [AI reviewer](#ai-reviewer-assisted) allowed or denied. A reviewer's decision has a Revert.

Pending network approvals (connections and browser requests) are on Home and in the top bar's
approvals list. A sandbox's connections are also on top of its Connections list and behind a count
on its screen, which then leaves them out of the list. The old addresses `/e/$env/network` and `/network/rules` redirect to Settings → Network,
`/network/requests` to Home and `/network/activity` to Settings → Activity.

## Hold and ask

With no matching rule, and no [security level](#security-levels) allowing it, the gateway holds
the connection (the TLS ClientHello stays
buffered) for up to 60 s and raises a `network` approval. Repeated attempts for the same
subject merge into one pending approval with an attempt counter.

Answers (`policy.Resolve`): allow or deny with a new rule (scope sandbox, teammate or
environment; host pattern from the suggestions: the name or its registrable domain as a
wildcard, never a public suffix), or dismiss. Rules created this way cover 80 and 443 for web
traffic, else the exact port. A new or changed rule settles other pending approvals it
covers and wakes held connections, so an approved `npm install` finishes without a retry.

"Allow once" and "Deny once" (in the card's Options) create no rule. They decide the
connections held for this request, and the next connection to the host asks again. A browser's
card stands for all its page's waiting requests to the host, and Allow once lets through the
request it shows and any other GET; a held POST or another method gets a card of its own, since
it could change something. A GET carrying data in its path still goes along. Activity
shows them as "Approved once" and "Denied once"; a connection denied once gets a 403 that says
the user denied it.

A timeout leaves the approval pending. While a connection is held, the approval's `heldUntil` says
when the last one gives up (`Engine.HeldUntil`, noted in the wait every gate shares, see
[approvals](approvals.md#waiting-for-an-answer); in memory, so a restart ends it along with the
connections). Without it nothing holds the request open and the client has seen a failure, so
pages offer Always allow and Ignore rather than Once. A retry holds it again. Studio doesn't
notice a client that disconnects early: the gateway waits on the answer, not on the client, so
such a request shows as held until its time runs out.

Connections from one sandbox that arrive within 3 seconds of each other show as one row on
Home and in the top bar's list, with Each, Ignore all, Deny all, and Allow all with another
length behind its arrow (Ignore all dismisses each request: refused this time, no rule; see
[approvals](approvals.md#realtime-and-ui)). The computer's count of held connections and its
Connections answer with the same buttons (`ConnectionAnswerButtons` in
`web/src/components/waiting-requests.tsx`). A browser's requests group by the page they belong
to instead: one sandbox's pending requests to one top-level site are one row, titled with the
site. A navigation keeps its own row, since it needs the site decision.

### Scans

A computer that tries many addresses or many ports in a few seconds is scanning, and a card for
each would bury the user (`policy/scan.go`). From one computer within 10 s (`ScanWindow`):

- 8 or more addresses of one /24 (IPv4) or one /64 (IPv6) on one port, or
- 8 or more ports of one address

are a scan (`ScanMin`). Only connections to a literal address count: a name that resolves is
never part of a scan, nor is a browser's request. The scan's held requests show as one row on
Home and in the top bar's list, "api tried 30 addresses on port 8080", with the range under it:
"198.18.0.1 to 198.18.0.30 · in 4 s · looks like a scan" (or "api tried 101 ports of
10.0.4.12", "8000 to 8100"). Its answers:

- **Ignore all**, the first choice, dismisses every request of the scan: refused this time, no rule.
- **Allow range…** (**Allow ports…** for a scan of ports) opens the row: one rule for the scan's
  network on its port (`198.18.0.0/24`, port 8080), or for its address on the range of ports it
  tried, for the computer, its teammate or the environment, always or for 1 hour. The API's
  decision takes the option `range` (`NetworkOptions.Range`) on any request of the scan; the new
  rule settles the others.
- **Each** splits it into a row per request, as before.

Once the scan is noticed, its further attempts don't wait: the policy refuses them at once
(`policy.ErrScan`) and counts them on the row. An HTTP request gets a 403 that says why: "Studio
refused this as part of a scan of 198.18.0.0/24 port 8080. Say what you are looking for, or
suggest a rule with `studio suggest rule-add`." The computer's running chat, if it has one, gets
the same words once per scan, as a message from Studio (`chat.FromScan`); it steers the turn
under way, and only when it starts a turn of its own does it count toward the teammate's turns
(`budget.Scan`). A scan ends when its requests are answered and it has been quiet for a minute;
Studio keeps scans in memory, so a restart forgets them.

A sandbox has at most 100 network cards waiting (`store.MaxWaitingNetwork`, `network` and
`network.request` together). A sandbox reaches new hosts as fast as it likes, and each would be a
card of its own, so past the cap a request to a host it hasn't asked about yet is refused at once,
without a card: "Sandbox Studio didn't ask the user about …: 100 of this sandbox's requests
already wait for approval." The Connections list keeps it as undecided. A host that already has a
card still counts an attempt, other sandboxes are not held back, and each answer makes room.

A browser VM's HTTPS is held differently. Its connections are terminated first, with no hold
(see [interception](#interception-and-secrets)), and each request that no rule covers is held
as a `network.request` approval. That approval names the request: method and path (never the
query), the top-level site it belongs to, and the Referer the browser sent, which is shown and
never trusted. A navigation's site is its own host; a subresource belongs to the page the
browser drove last (`browser.TopLevel`). Approvals are keyed by host and site, so a page's
requests to one host share one card. A write to a read-only host of the [curated list](#curated-list)
has a card of its own, keyed by its method and path, and no site.

A page that is loading belongs to the site of the navigation that loads it. The broker clears
a page's URL while it drives a command, so without that the requests of a page under way had no
site. When a navigation is allowed, the policy tells the broker (`Browsers.Navigating`), which
marks the page it drove last as loading that site until it reads the page's URL again.

A navigation allowed by the user approves its site for the browser session, without a rule:
its navigations are allowed, and so are its subresources while every page the browser has open
is on an approved site (a subresource's page isn't known for certain when several are open, so
none may be unapproved). That holds for the user's Allow on the card, which makes a rule, for
any rule that matches it except the reviewer's, and for "This session" (allow with the lifetime `session` and no pattern; `allow_site` in the engine). A
reviewer's rule, the security level and Allow once don't approve the site (`chosen` in
`policy.decide`). The approved sites end with the browser
session: when the browser VM stops, idles out or is removed. The pending requests of the
page's site are approved with it.

The card's Options choose who a rule covers ("<teammate>'s browser", "All browsers" or
"Browsers and computers"; the teammate's approval scope picks the default) and for how long
("Always", "1 hour", "This session" or "Once"); the Allow and Deny buttons name the lifetime.
"This session" on a request that isn't a navigation (the lifetime `session` with the host
pattern picked on the card; `allow_session` in the engine) allows the hosts the pattern covers in the teammate's browser until the
session ends, whichever page asks (`browser.ApproveHost`), and makes no rule: the sandboxes'
own connections to the hosts still ask, as do other teammates' browsers. The teammate's pending
browser requests the pattern covers are approved with it. A sandbox's connection, or its write
to a read-only host of the [curated list](#curated-list), can't be allowed this way
(`ErrNotBrowser`, 422), nor its write for a site (`ErrNotSite`), and neither answer approves
the sandbox's pending writes: a write's card names the sandbox, as a browser request's names the
sandbox that drives the browser, and only its `write` flag tells them apart
(`policy.browserRequest`). Denying for the session denies once.

60 s comes from spike S6: it covers curl, git, npm and apt, and pip succeeds on retry. Node
`fetch` gives up after 10 s, so the UI must show the request quickly.

## Security levels

Each environment has one level, which decides what happens when no rule matches. Explicit rules
always win, in either direction, and so do the tracker list and the sites and hosts a browser
session was approved for, which come before the level. Each teammate can override the level for its own
sandboxes; "Environment default" follows the environment. The level is set on Settings → Network,
in the teammate's settings, and in the setup's network step, with one radio row per level in one
card (`SecurityLevelPicker` in `web/src/components/security-level.tsx`): what connects without
asking, with examples and a link to the curated list, what asks, and at `assisted` the reviewer's
model or that there is none. Where the card is wide, those sit in two columns under one head
each, so the levels compare at a glance; where it is narrow, each row labels them. Guarded is
marked recommended, and a line beneath says what no level lets through (below).

| Level | No rule matches → | For whom |
| --- | --- | --- |
| `locked` | ask for every host, as before levels | sensitive work |
| `guarded` (default for new environments) | allow the [curated list](#curated-list); ask for the rest | most users |
| `assisted` | allow the curated list; the [AI reviewer](#ai-reviewer-assisted) decides the rest, and asks when it is unsure | people who find prompts tiring |
| `open` | allow public names and public addresses, and log them in Activity as "Allowed · level Open" | throwaway experiments |

The decision table is `levelInput.decide` in `internal/policy/level.go`. It reads the level,
whether the host is on the curated list, whether the request carries a placeholder of a secret the
host isn't bound to, and whether the host is a name or a public address. The tests cover every
combination, and the engine tests cover the level with rules, the tracker list and teammates.

No level does these things:

- allow a request that carries a placeholder of a secret its host isn't bound to: the request is
  asked about, and the gateway refuses to send the placeholder's value anywhere else. The AI
  reviewer never sees such a request. A connection the gateway doesn't terminate isn't read, so its
  bytes pass as before: a placeholder there is only a random name that no host can turn into a
  secret;
- allow a private or otherwise non-public address, such as loopback, RFC 1918, carrier-grade NAT or
  link-local. The dialer refuses them anyway, unless the [local network](#local-network) list
  covers them;
- allow a name on the [local network](#local-network) list or
  [this machine](#this-machine), even at `open`: the AI reviewer never sees one either. Only a
  rule you make or an approval reaches them;
- lift the tracker list for a browser VM, or an explicit deny rule;
- send a secret to a host it isn't bound to. Secrets reach bound hosts at every level.

An allow by a level or the curated list makes no rule. It is recorded in Activity, with the
reason (the curated entry's name, or the level), and a host's repeated connections count as its
attempts. Changing the level applies to the connections made after the change; approvals that are
already waiting stay in the inbox.

Existing environments were made `locked` by migration 030, which is what Studio did before levels,
so an upgrade opens nothing up. New environments start at `guarded`. An environment import starts at
`guarded` as well, since the file carries neither the level nor the curated switches. Where no
provider has a utility model, `assisted` asks like `guarded`, and Settings → Network says so.

## Curated list

The curated list is development infrastructure that Studio ships as data:
`internal/policy/curated.json`, embedded in the binary and versioned by its `version` field. It has
package registries, toolchain downloads, container registries, forge read access and the CDNs they
use. Each entry has a stable `id`, a name, a group, its exact host names and its ports (80 and 443
only, and 80 only where the source needs it).

The list is for fetching things. Eight hosts also take writes, which would carry a workspace out
with no card, using a token of anyone's: `github.com`, `gitlab.com`, `registry.npmjs.org`,
`crates.io`, `rubygems.org`, `registry-1.docker.io`, `ghcr.io` and `quay.io`, an entry's `readOnly`
hosts. The list allows only their reads: `GET`, `HEAD`, `OPTIONS`, and a `POST` to a path in the
entry's `readPosts`: `/owner/repo/git-upload-pack` (a clone or fetch),
`/owner/repo/info/lfs/objects/batch` (the LFS request that lists objects; an upload is a write of its
own, here or on another host), or npm's audit requests. The forges' patterns name a repository, since
a path that only ends like a git request can be a write: `POST
/api/v4/projects/1/repository/files/git-upload-pack` creates a file on GitLab. A path that cleaning
changes doesn't read. To see the requests, the gateway
terminates these connections with the environment's CA, as it does for a host with
[request rules](#request-rules), and refuses one that isn't HTTP or TLS. The other hosts only
serve downloads, and their connections pass unread.

A write asks, as a request with its method and path: `git push` to `github.com` shows `POST
/owner/repo.git/git-receive-pack`, and the client waits on it as on any held connection. It is a
sandbox's request, so its card has the sandbox's scopes and a card of its own for each path, and it
starts at a rule for writes like it (`POST /owner/*`). At `assisted`, the reviewer sees it first. A
browser VM's writes to these hosts ask in the same way, as its own requests. A rule for the host,
which is the user's word and not the list's, ends all of this: its connections pass unread, unless
request rules name the host. So does `open`, which allows the host itself, and a template build's
hosts, which its own steps need.

A client that doesn't trust the environment's CA can't reach these hosts. The guests' system bundle
has the CA, and the usual variables point at it, including `DENO_TLS_CA_STORE=system` for Deno. A tool
with a trust store of its own, such as a JDK from mise, fails the handshake, and Connections shows
that. `keytool -importcert -noprompt -cacerts -storepass changeit -alias sandbox-studio -file
/etc/sandbox-studio/ca.crt` adds the CA to a JDK, and a rule for the host gets any client through.
A request with a method-override header (`X-HTTP-Method-Override`, `X-HTTP-Method`,
`X-Method-Override`) counts as a write, as the upstream may go by it. As no allow of a method
covers it, its card starts at a rule for the host instead.

The `guarded`, `assisted` and `open` levels allow an entry's hosts on its ports when no rule matches.
Settings → Network lists the entries with a search and a switch for each one. A switched-off entry is
asked about like any other host. An environment stores its switched-off IDs (`curated_off`, migration
030).

To propose a change, open a pull request that edits `internal/policy/curated.json`: add or change an
entry with a stable ID, the exact host names, and only the ports its source needs; give the
reason in the description, showing that the hosts are development infrastructure and not trackers
or general content hosts; and bump `version` (`YYYY.M.N`). `TestCuratedListIsWellFormed` checks the
shape of the file.

## AI reviewer (assisted)

At `assisted`, a request that no rule and no curated entry covers goes to an AI reviewer before the
user is asked. The reviewer is the environment's utility model, the one the memory consolidation
uses: Studio's own model ([teammates](teammates.md#studios-own-model)), by default the
provider of the teammate that has had a utility model longest (`agentmem.EnvironmentUtility`).
While it is off, or without one, the request is asked about.

- **What it sees:** the host and port; the method and path, for requests Studio reads (a browser
  VM's HTTPS); the site of the page, for a browser request; and the sandbox's current task, its last
  user prompt, cut to 500 characters. Never secrets, bodies, headers other than the ones named here,
  or placeholders. A request that carries a placeholder is never sent: it is asked about.
- **How it is asked:** the request is one JSON object between `<request>` and `</request>`. The
  host, path, page and task are untrusted data, and the system prompt says so. JSON escaping keeps
  them from closing the tags. The answer must be exactly one JSON object,
  `{"decision": "allow" | "ask" | "deny", "reason": "..."}`, with nothing before or after it.
  Anything else, a timeout of 8 seconds, or an error asks the user.
- **What it decides:** an allow or a deny makes a rule of origin `reviewer` for the sandbox, the
  host and the ports an approval would use, which expires after 24 hours. Activity shows the
  decision and its reason, with a Revert. Reverting deletes the rule; the host is then asked about
  for the rest of the session, and not reviewed again for that task.
- **How often:** a question is asked once per sandbox, task and host:port for the session. Connections
  that arrive while a question is open wait for its answer. A new prompt is a new task, so the
  host is asked about again.
- **Budget:** a sandbox may put 60 questions to the reviewer in an hour (`reviewBudget`, a rolling
  hour, in memory), unanswered ones included. Past that, its new hosts are asked about as at
  `ask` until the hour frees one up, and the log says so once. A busy or hostile sandbox can't run
  up the model's bill.
- **Costs:** the calls go to the provider, and are not counted in the memory extraction budget.
- **Tests** use a fake model. Nothing calls a real API in them.

## DNS-level deny

A deny rule that covers every port of a name refuses the name at lookup too: the sandbox's
lookups of it get NXDOMAIN, so tools fail at once instead of waiting on a held connection. The
rule may be scoped to the sandbox, its teammate or the environment. A name that some rule with
ports also covers is never refused at lookup, since that rule may allow it on other ports. A
browser VM's lookups go by the browser-only rules as its connections do: a browser-only allow of
`cdn.example.com` under a deny of `*.example.com` lets the browser look the name up, and a
browser-only deny refuses only the browser's lookups. A
name nothing refuses gets [a virtual address or real answers](#dns), so that it can be approved.
Connections are still checked when they are made, so a refusal here is only the faster answer. A refused lookup goes in the
sandbox's connection log, once a minute per name, with the rule that refused it.

## This machine

The fence refuses the host's addresses, and a sandbox's `localhost` is the sandbox. An
environment's host ports (Settings → Ports and LAN → This machine; `store.HostPorts`,
`gateway/host.go`) are the opt-in to a service on the computer Studio runs on:

- A sandbox connects to `host.studio.internal` on an open port. Its resolver answers
  `198.18.0.2`, an address of its own, so a connection that names no server (SSH) is still
  named. The gateway asks the policy like for any host, then dials the port on `127.0.0.1`,
  or on `::1` if nothing answers there, so a service listening on loopback or `0.0.0.0` answers.
- A port that isn't open is refused with a message that says where to open it. Studio's own
  ports (its server, the gateway, the template registry) are refused whether listed or not.
- The policy decides each connection: a rule for `host.studio.internal`, or an approval. A
  security level never allows it (`publicHost` is false for it), nor the AI reviewer.
  Approvals, rules, imports and reviewers never open ports; an environment file doesn't carry
  them. Saving an OpenAI-compatible provider whose base URL is on `localhost` opens its port,
  as the owner asked for it ([teammates](teammates.md#providers)).
- Secrets are swapped into plain `http://` requests to `host.studio.internal`: the gateway
  reaches it over loopback, so the value never crosses a network. Any other host gets
  placeholders only over TLS.
- A remote MCP server at that name takes the same ports and refusals, dialed by Studio itself
  ([MCP](mcp.md#reaching-it)).
- The agent is told the name in its instructions (`machineInstructions`, the Network bullet),
  and `sandbox_info` lists it with the open ports under `network.host`, so it doesn't try
  `localhost` or the LAN address and asks the user to open a port it needs.

## Local network

Upstream connections refuse non-public addresses, so a NAS at `192.168.178.20` or a host
that resolves to a private address, such as `git.example.local` behind a VPN, is unreachable by
default. An environment's local network list (Settings → Ports and LAN; `store.PrivateHost`, "private
hosts" in the code and the API) is the opt-in for such hosts:

- A connection to a listed name on a listed port may reach the private addresses that name
  resolves to: RFC 1918 (10/8, 172.16/12, 192.168/16), IPv6 unique local (fc00::/7) and
  carrier-grade NAT (100.64/10, which Tailscale uses). Public addresses stay reachable as before.
- A listed private IPv4 address or range (`192.168.178.20`, `192.168.178.0/24`, within those
  ranges) may be reached on a listed port. The fence refuses private addresses, so a sandbox
  connects to `192-168-178-20.lan.studio.internal`; its resolver answers a virtual address,
  and the gateway turns the name back into the address, which rules, approvals and the log
  name. Only IPv4 is listed by address; an IPv6 host is listed by name.
- Stays refused for every entry: loopback, link-local (including the cloud metadata address
  169.254.169.254), unspecified and multicast addresses, `198.18.0.0/15` (Studio's virtual
  services), the host's own addresses, public ones included (so a dev server on `0.0.0.0`
  stays out of reach; [this machine](#this-machine) opens such a port) and Studio's own
  ports.
- A name not on the list stays refused private addresses and this computer's own, whatever DNS
  says, so a name that rebinds to a private address is still blocked, and a site this computer
  serves at its public address is reached through `host.studio.internal` instead. A name entry never covers an address, and an
  address entry never covers a name that resolves to it.
- The list only lifts the address restriction. The policy still decides, so a listed host
  needs an allow rule or an approval. A level never allows a private address or a listed name,
  nor does the AI reviewer. Approvals, rules and imports never add to the list. An environment
  file doesn't carry it, so an import starts without one.
- A name entry is a host name or a wildcard over a domain of its own: `git.example.local` or
  `*.example.local`. Not `*`, and not a public suffix such as `*.com`. Ports default to 80 and
  443; other ports, such as 22 for SSH, must be listed.

**Names.** The sandbox asks its own resolver, which asks the host's resolvers, so the VPN's
split DNS applies (on Linux, through systemd-resolved's routing domains). Listed names never
go to the public fallback resolvers (1.1.1.1, 9.9.9.9), so internal names don't leak when the
host's resolver is down. A sandbox is never told a private address (see [DNS](#dns)),
so for a listed name the resolver answers with a virtual address from `198.18.0.0/15`, which
the gateway maps back to the name, as it does for `*.studio.internal`. Lookups of listed names
get IPv4 addresses only. When the sandbox connects, the gateway dials the name, not the
address the sandbox holds: it resolves the name itself, with the host's resolver (Go's
`net.DefaultResolver`, which reads `/etc/resolv.conf` and `nsswitch.conf`, or the system
resolver through cgo), and checks each address it connects to. That is why the sandbox's
answers never matter for a listed name, and why a `.local` name must resolve through
unicast DNS on the host. mDNS-only names (answered on the LAN by multicast) aren't supported.
On systemd-resolved, a `.local` name goes to the VPN's DNS only when the VPN link has a routing
domain for it. Check with `resolvectl query git.example.local`.

**Other protocols.** The gateway dials the name of any TCP connection that has one (from SOCKS,
the sandbox's DNS answers, or the TLS server name or HTTP Host), so `ssh` to a listed host works
on a listed port, such as 22, given a rule that allows the host. A connection by IP
address alone, for example through a hosts file entry, can't reach a listed name, since the
gateway needs the name; list the address instead. Names through a VPN are untested here: no
VPN was available.

**Setup.**

1. In Settings → Ports and LAN → Local network, add `*.example.local` (or `git.example.local`). Add a port such as
   `22` only if a protocol other than web needs it.
2. On the host, check the name resolves: `resolvectl query git.example.local`.
3. Allow the host: approve the sandbox's request on Home, or add an allow rule for
   `*.example.local` on Settings → Network.
4. From a sandbox, check the connection: `curl -v https://git.example.local/`. A refusal says
   which rule or address refused it.

If the name doesn't resolve in the sandbox (`getent hosts git.example.local` prints nothing)
although it does on the host: a computer made by Studio 0.38 or older can't look up a name
under `.local` until it is rebased once (its Details tab says so); and the sandbox's resolver
asks the nameservers of `/etc/resolv.conf` directly, so `dig @<first nameserver> git.example.local`
on the host must answer too, not only `getent hosts`, which also reads `/etc/hosts` and mDNS.

Removing an entry takes effect on the next connection. It doesn't close connections already
open.

## Proxy rule overrides

A `proxy` rule can change where its requests go. The rule editor offers these under Advanced:

- **Upstream**: a host or host:port to send the requests to, instead of the rule's host. The
  port defaults to the connection's. The upstream goes through the same dial guard: public
  addresses, or the private addresses of a [local network](#local-network) entry. Secrets
  go only to the upstream they are bound to, so a placeholder of a secret bound only to the
  approved host is refused.
- **Host header**: the Host header sent upstream. Without it, the sandbox's Host header (the
  approved host) is sent.
- **SNI**: the TLS server name sent upstream, which the upstream's certificate must match.
  Without it, the upstream's name is used.
- **CA**: PEM certificates trusted for the upstream, besides the system's, for upstreams with a
  private CA. Up to eight certificates; a private key is refused.

The sandbox's Host header must still name the approved host, so a rule can't be used to reach
another site through a shared front end.

## Interception and secrets

On intercepted connections (`intercept.go`):

- placeholders are swapped for values in request headers (including Basic credentials),
  path and query, never in bodies (an upstream may store a body and hand it back);
- a request that carries a placeholder of a secret its host isn't bound to is never allowed by a
  [security level](#security-levels): a browser request is asked about, and the rewrite refuses
  it either way;
- a placeholder of a secret not bound to this host refuses the request, and so does one of a
  secret the sandbox doesn't see (another sandbox's or teammate's, or one a more specific
  secret of the same name overrides);
- the rule's headers are set;
- on a browser VM's connection, a teammate's [browser login](browser.md#browser-logins) for the
  upstream is sent as `Authorization: Basic` when the request has none, and a top-level page
  answering `401` with `WWW-Authenticate: Basic` is reported (`Gateway.SignIn`);
- the Host header must match the approved host (no domain fronting);
- responses mask the values of the host's secrets (same length, so `Content-Length` holds,
  overlapping values included), and secret-bearing responses drop trailers. This masks
  literal values only; it can't detect an upstream that transforms a credential.

### Claude Code's hosts

A computer whose teammate runs Claude Code reaches `downloads.claude.ai` without asking, for its
install ([harnesses](harnesses.md#installing-claude-code)), and `registry.npmjs.org` only while
that install runs, for Claude's chat adapter. A terminal-only teammate's computer also reaches
`platform.claude.com` without asking, where Claude Code's `/login` trades its code for the
sign-in. `api.anthropic.com` and `claude.ai` are decided like any host: the form that adds a
terminal-only teammate offers, checked, two allow rules for the teammate's computers on port 443
("Claude Code talks to Anthropic directly; Studio can't look inside these connections"), which
the Rules page lists and removes (`allowClaude` on `createTeammate` and
`createDefaultTeammate`). Once allowed, connections to these three hosts are spliced, never
terminated, even where a bound secret would open them: the sign-in on them stays between Claude
Code and Anthropic. Where the user asked for their requests to be read, by a proxy or Caddy rule,
a rule that names a method or path, or the AI reviewer's allow, the connection is refused instead
of passed unread. A deny rule still refuses them. `mcp-proxy.anthropic.com`, claude.ai's
connectors, is refused for these computers before any rule. On connections the gateway does
terminate, such a computer's requests to other hosts go through the format guard
(`internal/claudesub`): one carrying something shaped like Claude Code's sign-in is held with a
`claude.token` card until the user allows that request once, within a minute.

Allowing Anthropic's API is a channel Studio can't watch: an agent could send the computer's
files there under another account's key, and the tunnel hides it. The rule is the user's to
remove, and the threat model says so.

### Updates of coding agents

While Studio [updates a coding agent by itself](harnesses.md#updating-by-itself), for the minutes
that takes, the computer reaches that agent's download hosts without asking (`policy.HarnessHosts`):
`downloads.claude.ai` for Claude Code, `registry.npmjs.org` for Codex, `github.com` and
`release-assets.githubusercontent.com` for OpenCode. Deny rules still refuse them. Nobody is there
to answer a card, so a connection of the computer's that would ask the user is refused at once with
a message to try again (`policy.ErrUpdating`), also one of a job that runs in the background. An
update the user starts is decided like any other connection.

### Refused secrets

The sandbox only sees placeholders, so it can't tell an expired or mistyped value from any
other failure. The gateway notes which secrets it swapped into each request, in the headers,
path, query or a rule's `{secret.NAME}` headers, and reports a `401` answer to one with the
names of those secrets (`Gateway.Rejected`). It reports every answer to such a request too
(`Gateway.Answered`), by which Studio knows that an AI provider is at a limit
([fallback](teammates.md#fallback)). `internal/secretcheck` counts the 401s per
sandbox, secret and host: three within ten minutes post a `secret.rejected` card, "<host>
refused the secret <NAME>". **Update secret** opens the secret's dialog under **Settings →
Secrets** (`?edit=<id>`); for a provider's API key, **Update key** opens **Settings → AI
providers**. **Not now** stops asking about that secret and host for a day. A subscription's
token is left out: Studio refreshes it itself, and the providers page shows a sign-in that
needs renewing.

Only 401 counts. A 403 often means the credential works but lacks access to that one
resource, which a new value wouldn't fix. Connections the gateway doesn't intercept (no
secret bound to the host, no proxy rule) are spliced, so their statuses are never seen.

## Credentials

A placeholder works only for a value sent as it is. A client that signs with the value (AWS
SigV4) gets a signature the host refuses, so a secret with a **kind** works the other way:
Studio keeps it and issues the sandbox short-lived credentials made from it, which the tool
gets through its own helper interface. Design: [credentials](design/credentials.md).

- A kind is a recipe (`internal/credentials/recipes/*.yaml`, embedded): the issuer, the
  fields of the secret form, the hosts, the lifetime, and what the sandbox gets. Issuers are
  code; there is one, `aws-sts`. `GET /api/secret-kinds` lists the kinds for the form.
- A kind secret's one secret field is its sealed value; the others are its `fields`
  (migration `057_credential_kinds.sql`). It has no placeholder, isn't in the sandbox's
  environment or in the gateway's bindings, and can be neither studio-only nor a browser
  login.
- The recipe's files are managed blocks of the home (`HomeFile.Comment` puts `# ` before the
  markers, for INI files), one entry per secret the sandbox sees, written when its config
  is; with none, the block goes. Its env vars are set only when the sandbox sees exactly one
  secret of the kind.
- `studio-agent credential <secret> <format>` asks Studio over the call channel and prints
  the recipe's answer of that format. The first request of a sandbox's run raises a
  `credential.issue` approval and waits up to 100 seconds; **Allow until it stops** holds for
  the run, **Always** (the lifetime `always`) for every sandbox of the teammate, or the sandbox if no
  teammate owns it (`credential_grants`), and **Allow for 1 hour** (a time) the same with an
  expiry. An answer that is kept lives in the store only, so
  [revoking it](approvals.md#standing-answers) makes the next call ask. Issued credentials are cached per sandbox and
  secret until five minutes before they expire, and logged. The answer is checked before the
  cache, so a sandbox that restarts asks again even while its last run's credentials are
  cached.
- AWS: `~/.aws/config` gets a `[profile <name>]` with `credential_process`, and `AWS_PROFILE`
  picks it when there is one. With a role ARN the issuer calls `AssumeRole` (session
  `studio-<sandbox>`), otherwise `GetSessionToken`, on the region's STS endpoint or the
  global one; SigV4 is signed in `awssts.go`. `AWS_CA_BUNDLE` points at the system bundle in
  every sandbox and container, as AWS's tools don't read the system store otherwise.
- A SigV4-signed request whose access key is a placeholder (in `Authorization` or a
  presigned URL's `X-Amz-Credential`) is refused with a message saying to add the key as an
  AWS secret.

Not built yet: issued values don't join the gateway's bindings (masked in responses,
refused on other hosts), and there is no virtual host for tools that can't run
`studio-agent`, such as Docker containers in the sandbox.

## Caddy rules

A `caddy` rule's config is the body of one site block, compiled by Caddy's Caddyfile adapter
and run as a library (no listeners, no admin endpoint, storage in `<data>/caddy`). The
compiler (`caddyrule/compile.go`) allows a fixed set of matchers, handlers and
`reverse_proxy` options. It refuses environment and file placeholders, `{$VAR}`, `import`
and `encode`; upstreams must be fixed addresses, dialed as the gateway dials (the local network
and this computer included). Secrets
(`{secret.NAME}`) may appear only in `reverse_proxy` request header values, only for
`https` upstreams the secret is bound to. Caddy never sees them: it gets a marker that
Studio's transport fills in. The sandbox's own placeholders are not swapped under a Caddy
rule.

## Secrets vault

- Values are sealed in `studio.db` with a master key in the OS keychain (macOS Keychain,
  Windows Credential Manager, Secret Service; service "Sandbox Studio", account
  `master-key-<install id>`). Without a keychain the key is a 0600 file `<data>/vault.key`.
  The backend is recorded on first start and only that one is used afterwards; Studio never
  generates a replacement key.
- Each secret has hosts it is bound to: at least one, never a bare `*`.
- Sandboxes see the secret's name as an env var holding a placeholder,
  `studio-` plus 32 base32 characters (160 bits), generated once.
- A secret is scoped to the environment, to teammates (every sandbox they own; the
  `secret_teammates` table) or to one sandbox. A name is unique per scope, and a teammate has
  one secret of each name, its own or shared (migrations `022_secret_scopes.sql`,
  `072_secret_teammates.sql`). The name and scope can change (`PUT …/secrets/{id}` with
  `name`, `scope`); the placeholder never does. A sandbox sees its environment's secrets, its
  teammate's and its own; of secrets sharing a name the most specific wins (sandbox over
  teammate over environment). `Vault.Env` and `Vault.Bindings` resolve this per sandbox, the
  gateway refuses the placeholder of any other secret, and a write reconfigures only the
  sandboxes its scope covers (all of the environment's after a rename or a move). A secret
  goes with its last teammate. The browser's `fill_credential` uses the same visibility for
  the sandbox driving it.
- A teammate's browser logins (`browserOnly`, with an optional username) are secrets no
  sandbox sees; only its teammates' browsers use them, and their value can be read back
  (`GET …/secrets/{id}/value`). See [browser logins](browser.md#browser-logins).
- Provider API keys and forge tokens are secrets too, managed by their owner (the secrets
  API answers 409 for them). They always belong to the environment.

## Per-environment CA

Each environment has its own CA (`internal/ca`): 10-year CA, 7-day leaf certificates renewed
a day early, at most 1024 cached leaves per environment. Private keys are stored in the
catalog sealed by the vault. Certificates and placeholders therefore never validate across
environments. How guests trust the CA: [guest agent](guest-agent.md#ca-trust-and-placeholders-in-the-guest).

## Connection log

The gateway keeps the last 500 connections per sandbox, in memory only (`connlog.go`):
host, its `site`, port, verdict (`pending`, `open`, `allowed`, `denied`, `undecided`,
`failed`), rule, bytes. The sandbox's Connections panel shows it (`GET
…/sandboxes/{id}/connections`).

`site` is the host's registrable domain by the public suffix list (`policy.Site`, the unit a
browser's site approvals use: `golang.org/x/net/publicsuffix`, private suffixes such as
`github.io` included); an IP address, or a name under no known suffix, is its own. The panel
(`web/src/components/connections-panel.tsx`) puts what waits for an answer on top, as rows to
answer there, and any held connection without such a row above the rest. The others group by
`site`, the domain reached last first: a domain with one connection keeps its row, one with
several is one row with the latest verdict, the count, the latest time, the hosts reached, a
tally of the verdicts when they differ and the bytes, opening to its connections. Unlike the
rules list, which sorts by a short list of suffixes in the browser, this uses the full list on
the server.

### Recording intercepted traffic

**Record intercepted traffic** in the Connections panel keeps the HTTP requests of the
sandbox's intercepted connections (a browser VM's HTTPS, proxy and Caddy rules, hosts with
secrets) with their responses, to see what a tool sends and gets (`record.go`). Connections
the gateway splices can't be read and aren't recorded.

- **What is kept.** Method, URL, headers and the first 64 KiB of each body, as the sandbox
  sent and got them: placeholders rather than the values Studio put in, and the values of the
  host's secrets masked anywhere, before a body is cut, so a cut can't leave part of one.
  gzip and deflate bodies are decompressed for reading (the traffic itself isn't changed);
  other encodings and binary bodies are shown by size. Each request names the headers Studio
  set, changed or removed, the secrets it sent and the browser login, and why Studio refused
  it, if it did. The newest 200 requests are kept.
- **For how long.** The sandbox's own tokens, cookies and what is typed into a browser's pages
  are in it, so a recording is short and in memory only: it stops by itself after 15 minutes
  (starting it again restarts them), and what it kept goes an hour after it stopped, on
  **Clear**, when the sandbox is deleted, or when Studio stops. Nothing is written to disk.
- **API.** `GET`/`PUT {recording}`/`DELETE …/sandboxes/{id}/recording` read, start or stop,
  and clear it; `GET …/recording/requests` lists what it kept, newest first.
