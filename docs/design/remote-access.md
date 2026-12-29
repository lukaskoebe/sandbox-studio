# Remote access to Studio (design)

Status: stages 0, 1 and 2 built, 2026-12-06; where the build differs from this proposal,
[As built](#as-built-stages-0-and-1) and [As built (stage 2)](#as-built-stage-2) say so. Stage 3's
terminal client, revocable browser sessions and own certificate are built too
([As built (stage 3, clients)](#as-built-stage-3-clients),
[As built (stage 3, server)](#as-built-stage-3-server)); the desktop app and previews on a device
are still proposals. It comes from a feature request of 2026-12-05: control Studio securely over
the network, the home network included. Line numbers are from `main` at 2a859f4a. **Unverified** marks what nobody
has run, or read in a primary source, yet.

## Goal

The owner drives Studio from their phone or another computer: on the home LAN first, and from
elsewhere through a VPN they already run. Nothing changes for the computer Studio runs on.

- **One front door.** A second listener, TLS only, on addresses the owner picks. Loopback stays as
  it is.
- **Paired devices only.** A device joins once, from the host's own screen, and can be listed and
  revoked.
- **Less power from afar.** A remote device steers and approves. Some things stay on the host.
- **Agents never reach it.** A computer can't connect to the listener, start a pairing, or approve
  one.

## Non-goals

- Hosting Studio for other people, or several users (`docs/architecture.md:29`).
- Studio on the public internet, directly or through a cloud tunnel.
- Accounts, a relay service, or anything Studio runs outside the owner's machines.

## What exists today

| Piece | Today | Where |
|---|---|---|
| Listener | `127.0.0.1:7878`; `run` refuses any non-loopback `-addr` | `cmd/studio/main.go:112`, `:279-281` |
| Handler chain | `api.Guard(auth.Middleware(DevToolsRoute(preview.Route(mux))))` | `cmd/studio/main.go:724` |
| Guard | Host must be loopback or `*.localhost`; unsafe methods with a foreign Origin get 403 | `internal/api/guard.go:14-30` |
| Web sessions | one-time ticket in the URL fragment, 10 min; then a signed, host-bound `studio_session` cookie, HttpOnly, SameSite=Strict, 30 days, stateless | `internal/webauth/auth.go:37-38`, `:380-409` |
| Control token | an HMAC of the install key; mints tickets at `POST /api/auth/launch` | `internal/webauth/auth.go:234-242` |
| TUI, `studio` CLI, desktop app | read the install key from the catalog, use the control token, refuse non-loopback addresses | `cmd/studio/login.go:25-34`, `internal/tui/client.go:61-67` |
| Previews | `http://<port>-<id>.localhost:<studio port>/`, own cookie or keyed host | `internal/api/api.go:567-570`, `internal/webauth/keyed.go` |
| DevTools | `devtools-<token>.localhost`, let through without a cookie, the token checked by the broker | `internal/webauth/devtools.go`, `auth.go:270-275` |
| MCP OAuth | redirect URI `"http://" + Host + "/oauth/mcp/callback"`, or the user's own with a paste | `internal/api/mcp_oauth.go:100`, `:248` |
| Off the host | the preview panel said "Previews only open on the machine running Studio"; a paired device can open them since 2026-12-23 | `web/src/components/chat/preview-panel.tsx:132-152` |

**Settings → Ports and LAN doesn't expose anything inbound.** It is the other direction: which of
the host's ports (`host.studio.internal`) and which LAN hosts a computer may reach
(`docs/network.md:494-560`). Nothing of Studio or of a computer listens on the LAN today, except
the Vite dev server below.

### Findings in today's code

1. **`pnpm dev:lan` already puts Studio on the LAN, over plain HTTP.** `web/package.json:7` runs
   Vite on `0.0.0.0:3000`. Its proxy sets the Host to Studio's (`changeOrigin`) and rewrites a
   same-host Origin to Studio's (`web/vite.config.ts:14-21`, `:37-45`), so Guard sees loopback.
   Logging in still needs a ticket. But the ticket and the 30-day cookie cross the LAN in clear
   text, and the cookie is bound to `127.0.0.1:7878`. So a sniffed cookie also works against the
   real Studio, and nothing can revoke it (finding 2). On 2026-12-06 something was listening on
   `0.0.0.0:3000`.
2. **Sessions can't be revoked.** Logout only clears the client's cookie
   (`internal/webauth/auth.go:356-370`). A copy stays valid for 30 days, unless the install key
   changes, which also changes the control token and every preview key. `docs/api.md` says so.
   That is fine on loopback, but not for a phone that can be lost. Fixed in stage 3: sessions
   are rows now, and logout deletes them ("As built (stage 3, server)").
3. **Routing goes by the Host header alone.** Guard lets through any `*.localhost` (`guard.go:38`).
   The middleware then picks main, DevTools or preview by Host (`auth.go:257-312`). On a
   non-loopback listener, a LAN client could send `Host: localhost:7878` and be treated as the
   main host. Cookies would still be checked, but the remote listener has to decide by which
   listener a request came in on, not by its Host.
4. **WebSocket upgrades bypass Guard's Origin check.** Guard checks Origin only on unsafe
   methods (`guard.go:20-27`), and an upgrade is a GET. Terminals and the browser's live view rely
   on coder/websocket's default (`internal/api/terminal.go:45`, `internal/api/browser.go:528`).
   That default compares only the Origin's host with Host and ignores the scheme. It is fine on
   loopback. The remote guard should check upgrades itself.
5. **The MCP redirect URI is always `http://`** (`mcp_oauth.go:100`, `:248`). Behind TLS it would
   name the wrong scheme. On a non-loopback name, providers refuse an `http` redirect anyway.
6. **Cookies are `Secure` only if `r.TLS != nil`** (`auth.go:367`, `:522`). Behind a
   TLS-terminating proxy (`tailscale serve`, cloudflared), cookies would go out without `Secure`.
   Guard's `sameOrigin` would also refuse every write, because it expects `http` there
   (`guard.go:47-51`).

None of these is a hole on loopback today. Finding 1 is a risk now, whenever `dev:lan` runs.

## What "remote control" means per client

| Client | Remote use | Works today? | Plan |
|---|---|---|---|
| Browser on a phone or tablet | chats, approvals, questions, start/stop, Home, notifications | only through `dev:lan` (finding 1) | the main target: stages 1–2 |
| Browser on a laptop | the full UI, previews and DevTools included | yes, through an SSH tunnel on the same port | stage 0 documents it; stage 1 also serves it, without previews |
| `studio tui` and `studio <command>` | from another computer's terminal | yes: `ssh -t host studio tui`, `ssh host studio approve …` (`docs/tui.md:746`) | stage 3, built: `studio pair <url>`, then `studio -connect <name> tui` ([as built](#as-built-stage-3-clients)) |
| Desktop app on another computer | a window onto a remote Studio | no: it asks the local `studio login-url` | stage 3: pair it like a device and pin the CA; waits on Wails (spike S15) |
| Agent command (`studio` in a computer) | the user over SSH into a computer | yes, through the host's `studio ssh-proxy` | unchanged; `ssh -J host` works |

**What the user likely wants first:** the web UI on a phone on the home network, to follow
chats, answer approvals and questions, and get notified. The phone layouts and the takeover
controls for touch already exist (`docs/browser.md:452-470`). A laptop in the house is
already covered by the SSH tunnel.

## Exposure options

| | (a) LAN listener, TLS | (b) SSH tunnel | (c) Tailnet or WireGuard | (d) Cloud tunnel |
|---|---|---|---|---|
| Setup | turn on, install Studio's CA on each phone once (about 2 min on iOS), pair | `ssh -L 7878:127.0.0.1:7878 host`, then `ssh host studio login-url` | a VPN app on every device and an account (Tailscale) or keys (WireGuard) | an account, a domain, cloudflared, an Access policy |
| What's exposed | one TLS port on the chosen LAN addresses | nothing new; sshd as before | the port to tailnet peers that the ACL allows | a public hostname, and Cloudflare sees the plain traffic |
| Fails open when | auth has a bug: the whole LAN (TVs, guests' phones) reaches it | never; a stolen SSH key was already the host | ACL left at the default "all devices"; Funnel turned on by mistake | the Access policy is removed or wrong: Studio on the internet |
| Phone certificates | private CA: iOS profile plus "full trust"; Android Chrome takes a user CA | none (works on loopback) | `tailscale serve` or a tailnet cert: a real Let's Encrypt cert; a WireGuard address needs (a)'s CA | real cert |
| Secure context (service worker, notifications, clipboard, WebCrypto, passkeys) | yes, once the CA is trusted; passkeys need a name, not an IP | yes (loopback counts) | yes with HTTPS | yes |
| Previews, DevTools | no (`*.localhost` resolves on the phone itself) | yes, if the local port is also 7878 | no | no |
| From outside home | only through a VPN home | wherever SSH reaches | yes | yes |

Notes per option:

- **(a)** needs a name for passkeys and a stable bookmark. `<hostname>.local` is published by
  macOS, Windows, and Linux with avahi. iOS resolves it, and Android 12+ probably does
  (**unverified**). But `.local` is multicast DNS: it stays on the local network, so a phone on
  a VPN can't resolve it. The router's own name for the host works in both places. Many home
  routers name every device `<name>.lan`, and their WireGuard setups give the phone the router
  as DNS server, so `studio-host.lan` resolves to the host's address in both places. A bare
  IP works as well, with an IP SAN, but it can't carry a passkey. Public DNS names that point to a private IP, such as sslip.io or one's own
  domain, are dropped by routers with rebind protection (many home routers by default). A Studio CA
  must not be the environments' interception CAs (`internal/store/ca.go`). Those sign for any
  host.
- **(b)** works today for everything, because the laptop's browser sees loopback. The preview
  hosts carry Studio's port (`api.go:569`), so the local port must match. On a phone, iOS ends
  background SSH tunnels within minutes, so it isn't an answer there.
- **(c)** comes in three forms. **`tailscale serve`** proxies from `127.0.0.1`, so Studio can't
  tell a remote request from a local one. Its identity headers (`Tailscale-User-Login`) can be
  forged by any local process. Finding 6 applies, and Studio would have to accept the ts.net name
  as a Host. **Embedded tsnet** gives a real peer identity (`WhoIs`), but it is a large new
  dependency and a node the user has to log in. Its address is also not an interface address of
  the host, so the gateway's own-address check (`internal/gateway/private.go:243-262`) wouldn't
  keep computers away from it. **Binding (a)'s listener on `tailscale0` or `wg0`** is the same
  code as (a) and keeps both checks. The tailnet ACL becomes a second gate.
- **(d)** contradicts the non-goals. TLS ends at the provider, so terminals, chats and diffs pass
  through it in plain text. The hostname lands in Certificate Transparency logs.

**HSTS:** don't send it. It is per host and ignores ports, so `Strict-Transport-Security` on
`<hostname>.local` would also force HTTPS onto `http://<hostname>.local:3000` (`dev:lan`).
Studio serves TLS only on that port anyway.

### Recommendation

Build **(a)**: one remote listener, TLS only, bound to interface addresses the owner ticks.
That can be a LAN interface, `tailscale0`, `wg0`, or the router's WireGuard address. It never binds
`0.0.0.0`, where a new interface such as a café Wi-Fi or a Docker bridge would pick it up
silently. Each device trusts a Studio-made CA that is name-constrained to private names. Devices
are paired from the host and confirmed there. This covers "away from home" through any VPN the
user already has, with no third party in Studio. Document **(b)** now, for laptops. Don't build
tsnet. Don't support `tailscale serve`, Funnel, or cloud tunnels as front doors: Studio's guard
keeps refusing their Host names.

## Design

### The remote listener

- A second `http.Server` with `TLSConfig` and its own chain:
  `remote.Guard(auth.DeviceMiddleware(remote.Tiers(mux)))`. It has no `preview.Route`, no
  `DevToolsRoute`, and no `/api/auth/launch`, `/quit` or `/exchange`. It never accepts
  `studio_session` or the control token. The loopback chain never accepts a device cookie.
  Finding 3 can't arise, since nothing routes by Host on this listener.
- **Guard:** the Host must be one of the certificate's names (the `.local` name, a name the user
  set, the chosen IPs), else 421. A rebinding name fails here and at TLS (the SNI gets a
  mismatched certificate). Unsafe methods and WebSocket upgrades need an Origin that equals
  `https://<host>` exactly. API GETs with `Sec-Fetch-Site` other than `same-origin` or `none` get
  403.
- **Addresses:** chosen per interface, re-read every 30 s. A new DHCP lease rebinds the listener
  and re-issues the leaf. An interface that goes away closes its socket, so nothing falls back to
  other addresses. Only private and CGNAT addresses can be chosen. Port: `-addr`'s port + 3
  (7881), next to the gateway and registry (`main.go:240-252`), and changeable.
- It starts only after the vault opens, since the CA key is sealed by the vault. `-remote=off`
  starts Studio with it off, for recovery.
- **Computers never reach it:** the fence already refuses private destinations, and the gateway
  refuses the host's own addresses even for local network entries. The remote port joins the
  gateway's `Own` list (`main.go:493`), so a "This machine" entry for it is refused too.

### Certificates

- **The remote CA:** ECDSA P-256, valid for 5 years. Its key is sealed by the vault like the
  environment CAs. It carries X.509 name constraints: DNS `.local`, `home.arpa` and the user's
  own suffix, such as `lan`; IP 10/8, 172.16/12, 192.168/16 and 100.64/10. The constraints
  are fixed when the CA is made: a suffix added later means installing a new CA on every device,
  so setup asks for it first and suggests the DNS domain the host's network hands out. A stolen key can then only spoof home
  names, not the phone's bank. Whether iOS and Android Chrome enforce name constraints on
  user-installed roots is **unverified**: check it in stage 1's first step.
- **The leaf:** 90 days, renewed at 30 days left. Its SANs are the chosen name, `.local`, and
  each bound address as an IP SAN. When DHCP hands the host a new address, the leaf is re-issued
  and devices keep trusting it, but bookmarks to the old address break: setup suggests a fixed
  address in the router. It has EKU `serverAuth` and SANs only, as
  Apple requires (at most 825 days).
- `/ca.crt` and `/ca.mobileconfig` are served on the remote listener without a session. Settings
  shows the fingerprint as words (`maple orbit violet …`), and the phone's download page and the
  iOS profile details show the same.
- **Bring your own (stage 3):** a certificate and key from files, such as `tailscale cert` output
  for a tailnet name. Then tailnet devices need no CA. Studio embeds Caddy, which already pulls in
  `tailscale/tscert` (`go.mod:243`), so Studio could also ask tailscaled itself (**unverified**).
  Built from files in stage 3 ("As built (stage 3, server)"); tscert is a follow-up.

### Pairing

Pairing starts only from a loopback session (the host's browser or app), never from a device or
an agent.

1. Host: **Add a device** shows QR 1, `https://<name>:7881/ca`, with the fingerprint words and
   per-platform steps. iOS: install the profile, then turn on full trust under General → About →
   Certificate Trust Settings. A device that already trusts the CA skips this.
2. Phone: the first visit shows one certificate warning. The page shows the words and the
   download. The owner compares the words and installs the CA.
3. Host: **Next** shows QR 2, `https://<name>:7881/pair#<128-bit secret>`, and an 8-character
   code (Crockford base32, 40 bits) for `https://<name>:7881/pair`. The code expires after
   5 minutes. One pairing is open at a time, and 5 wrong codes close it.
4. Phone: the page asks for a device name (prefilled from the user agent) and shows two match
   words.
5. Host: "iPhone (Safari, 192.168.178.31) wants to pair. Does it show *harbor violet*?" **Allow**
   or **Deny**. Without Allow there is no device. A leaked code or photographed QR is useless
   unless the owner is at the host and confirms.
6. Phone: gets its device cookie and lands on Home. Stage 2 offers "Add a passkey" here.

Residual risk: someone with a MITM position on the LAN during steps 2–5 could relay the session if
the owner skips the word check. That is in the pairing's documentation.

### Devices and sessions

- **Store:** `remote_devices` (id, name, user agent, paired at, last seen, last IP, secret hash,
  passkey credential, revoked at). The cookie is `__Host-studio_device=<id>.<secret>`: Secure,
  HttpOnly, SameSite=Strict, Path=/, with no Domain. Every request checks it against an in-memory
  copy of the table.
- **Lifetime:** 14 days idle (sliding) and 90 days absolute, then pair again. In stage 2 a
  passkey sign-in renews it instead.
- **Revoke:** takes effect at once. Studio tracks each device's event streams, terminals and
  live views, and closes them. **Revoke all** also turns remote access off.
- **Why login links aren't enough:** only a process that reads the catalog can mint them. Getting
  one to a phone means sending a bearer URL through some other channel. They make the stateless
  30-day cookie of finding 2, with no device behind it, no list and no revoke. Over plain HTTP
  that cookie isn't `Secure`. The control token behind them never rotates, so it must never cross
  the network.
- **Why not device keys in IndexedDB:** Safari can delete script-written storage after 7 days
  without a visit, unless the page is on the Home Screen. So the phone would have to pair again.
  Passkeys live in the platform's keychain instead.
- **Passkeys (stage 2):** WebAuthn with the RP ID set to the listener's name (IP addresses can't
  be RP IDs, and Chrome refuses WebAuthn on certificate errors). They are used for signing in
  again and for step-up, with user verification. iCloud or Google may sync the passkey to the
  owner's other devices. That is acceptable, and the device list shows which passkey signed in.

### What a remote device may do

Each API operation gets a tier in huma's `Metadata`. The plain mux routes (terminal and browser
sockets, `/oauth/mcp/callback`) get theirs from a table. **An operation without a tier is local
only**, so a new route fails closed. A test walks the OpenAPI document and the table.

| Tier | Who | Covers |
|---|---|---|
| Read | any paired device | everything the UI shows, except secret values |
| Steer | any paired device | chats, answers, comments; approvals of network requests (once, or the teammate's usual scope) and browser clicks; start, stop, suspend; terminals; tasks and Lead plans |
| Step-up | a passkey check in the last 10 minutes (stage 2; local only before) | pushes and pull requests; credential fills; wildcard rules, rule deletes, security levels; providers, teammates, MCP servers and their sign-ins; deleting computers or environments; restore, export, import; installing an update; writing a secret's value (write only) |
| Local only | loopback session only | see the next section |

A local-only control shows on a device as disabled, with "Do this on the host".

### What stays local only, always

| What | Why |
|---|---|
| Secret values (`GET …/secrets/{id}/value`, `secrets.go:202`) | the one place the vault shows plaintext; a stolen phone mustn't read every token |
| Settings → Ports and LAN (host ports, local network list) | they open the host and the LAN to computers, the same boundary this feature crosses |
| Remote access settings, pairing, the CA | a device mustn't widen its own access; it may revoke devices, itself included |
| Commit signing on/off and the key (`git-review.md:185`) | it hands the host's SSH agent identity to computers; signatures themselves need no approval |
| Host folders and host logins (`/api/system/folders`, `host_logins.go`) | they read the host's file tree and its Claude, Codex and opencode tokens |
| DevTools, keyed preview hosts | full CDP, and bearer-in-the-host addresses; `*.localhost` only |
| Quit, restart, uninstall, the keychain wait page, `/api/auth/launch` | host process control; the control token never leaves loopback |
| The diagnostics report (`POST /api/system/diagnostics/report`) | it reads Studio's own log, anonymized but still the host's |

### Rate limits and the log

- A pairing closes after 5 wrong codes. One pairing is open at a time, and `/pair` takes
  10 requests a minute per IP.
- 10 failed device checks a minute from one IP give 429 for 10 minutes. A wrong Host gets 421 and
  isn't counted.
- At most 32 streams and sockets per device.
- Pairings, revokes, sign-ins from a new IP, and failed attempts (grouped per IP and hour) go to
  Activity under a **Remote** filter. A failed pairing also shows on the host's open dialog.

### Previews, DevTools and MCP sign-ins from a device

- **DevTools and the preview hosts of the computer running Studio** stay off the remote listener:
  Guard refuses their Hosts, and the chain has no route for them. A device opens previews at an
  address of their own instead, once the host lets it.
  [Spike S16](../spikes.md#s16--app-previews-on-a-paired-phone-2026-12-07) tested the options
  in Chromium and WebKit. Other ports of Studio's name are unsafe: cookies ignore ports, so
  another port can replace the device cookie. Per-preview `.local` names isolate fully, but
  they don't resolve over WireGuard.
  - **Recommendation:** serve previews on the listener's IP address, a port each, and serve
    Studio by its name only. The IP is a site of its own, so Studio's cookies and API stay out
    of reach. The previews share one cookie jar, so a gate refuses requests from other preview
    ports (`same-site`, or a foreign `Origin`). The proxy keeps each preview's app cookies to
    that preview.
  - **Hand-over:** a one-time ticket, opened top-level from Studio's page, sets a
    device-bound cookie that a revoke ends.
  - **What stays open:** cookies that scripts can read stay shared between previews on the
    same phone.
  - **Built for teammates' apps** on 2026-12-19, each behind a switch of its own:
    [On paired devices](apps.md#on-paired-devices).
  - **Built for previews of any port** on 2026-12-23, behind one switch that is off:
    [Previews](apps.md#previews).
- **MCP sign-ins** are step-up, so they stay local in stage 1. From stage 2, a device's sign-in
  uses paste mode with the loopback redirect (`http://127.0.0.1:<port>/oauth/mcp/callback`). The
  provider sees the same redirect as a local sign-in, so the dynamic registration is reused. The
  phone lands on its own localhost, and the owner pastes the address into the existing paste-back
  (`docs/mcp.md:156-158`), bound to the device's session. The remote listener doesn't serve the
  callback. The broker's paste-back and device codes for local servers work unchanged.
  Independently, fix finding 5: build the redirect from the request's scheme.

## Threat model

| Threat | Mitigation |
|---|---|
| Another device on the LAN (TV, guest, compromised laptop) | TLS only; no device cookie means only `/ca`, `/pair` and 401; pairing needs the host's Allow; rate limits; tiers fail closed |
| Sniffing or MITM on Wi-Fi | TLS with a pinned private CA; cookies `Secure` and `__Host-`; the word check at CA install and pairing |
| A malicious page in the owner's browser: CSRF | SameSite=Strict device cookie; exact Origin on unsafe methods and upgrades; `Sec-Fetch-Site` on API GETs |
| DNS rebinding | a Host allowlist from the certificate's names; the TLS name mismatch |
| Cross-origin WebSocket | the remote guard checks Origin and scheme before the upgrade (finding 4) |
| Stolen or lost phone | the phone's lock; step-up needs Face ID or the PIN through a passkey; revoke from the host or another device, which closes its streams at once; 14-day idle expiry |
| Leaked pairing code or QR | 5 minutes, single use, 5 tries, and the host's Allow with match words |
| Leaked device cookie (backup, malware) | revocable; HttpOnly; last IP and user agent shown; step-up still needs the passkey |
| A teammate's app on a paired device: a page an agent wrote | the host's switch per app, off; an origin of its own at the computer's address while Studio answers by name only; a gate that takes the app's own requests only; its cookies kept in Studio ([design](apps.md#on-paired-devices)) |
| Preview and DevTools hosts reached remotely | refused by Host, absent from the chain; keyed hosts too |
| An agent reaching the listener | the fence (private addresses), the gateway's own-address check, `Own` ports; no tsnet node, whose address that check wouldn't see; no public tunnel name an approval could allow |
| An agent pairing or approving a device | pairing starts only from a loopback session, and Allow is a host-only, local-only action; computers can't reach loopback Studio |
| MCP OAuth callback hijack | no callback on the remote listener; paste mode bound to the session; state, PKCE and `iss` as today |
| The remote CA's key stolen | sealed by the vault; name constraints limit it to home names; **Make a new CA** in Settings |
| `dev:lan` (finding 1) | stage 0 documents it as trusted-LAN-only; later the listener replaces the need for it |

## Changes, staged

**Stage 0: docs only.**

- `site/src/content/docs/remote-access.md` (new): the SSH tunnel for a laptop: same port,
  `ssh host studio login-url`, previews included. `ssh -t host studio tui` for the terminal.
- `docs/frontend.md`, `web/vite.config.ts` comment: `dev:lan` sends the session in clear text and
  the cookie works on the real Studio; use it only on a LAN you trust.

**Stage 1: the listener, pairing, devices.** Small and useful: a phone on the LAN reads, chats and
approves.

- `internal/remote` (new): settings, interface watch and bind, `Guard`, `Tiers`, the per-device
  connection registry, `ca.go` (CA with name constraints, leaf, `.mobileconfig`), rate limits.
- `internal/webauth`: `devices.go`: the pairing ticket kind (secret plus code, a host Allow
  state), the `__Host-studio_device` cookie and `DeviceMiddleware`. `Middleware` refuses device
  cookies.
- `internal/store`: a migration for `remote_devices`, `remote_pairings`, and the remote CA (cert
  and sealed key). Settings keys hold the addresses, port and name.
- `internal/api`: `remote.go`: `GET/PUT /api/remote`, `POST /api/remote/pairings`,
  `POST …/{id}/allow`, `GET/DELETE /api/remote/devices[/{id}]` (local only, except list and
  delete), and `POST /api/pair/claim` on the remote listener. A `tier` in every operation's
  `Metadata`. `/api/auth/status` adds `remote` and `tier`.
- `internal/gateway`: the remote port in `Own`.
- `cmd/studio/main.go`: build and start the remote server after the vault, restart it on
  settings changes, add the `-remote=off` flag. `cmd/studio` doctor: the addresses exist,
  `<hostname>.local` resolves, the CA's and leaf's expiry.
- `web/src/components/settings/remote.tsx` (new page), `web/src/routes/pair.tsx`,
  `web/src/lib/remote.ts` (the tier from auth status), and disabled local-only controls.
- `docs/api.md` Auth, `docs/architecture.md` security model, a `docs/decisions.md` row, and the
  user page.

#### As built (stages 0 and 1)

Built on 2026-12-06 as above, with these differences:

- **Where the code lives:** devices, pairing and the device check are in `internal/remote`
  (`devices.go`, `pairing.go`, `http.go`), not `internal/webauth`. The chain is
  `remote.Guard(s.deviceCheck(remote.Tiers(tier, app)))`. `webauth.Middleware` only refuses a
  device cookie on loopback, and `/api/auth/status` reports `remote` and `tier`.
- **Pairings are in memory,** not in a `remote_pairings` table: one at a time, gone on a
  restart. The migration adds `remote_devices`, `remote_ca` and `remote_log`. The leaf lives in
  memory too, issued at start and on a change.
- **The cookie's hand-over:** after Allow, the phone's `POST /api/pair/status` with its claim
  token gets the cookie, once. `/api/pair/info` gives the words to the unpaired pages.
- **Tiers** are one table in `internal/api/tiers.go`, not huma `Metadata`; the OpenAPI document
  carries each as `x-studio-tier`. Plain mux routes get theirs by pattern from the same file,
  and a test scans the source for routes without one. An `/api` path that matches no route is
  local only.
- **The log** is its own table and shows in Settings → Remote access, not in Activity under a
  Remote filter. Failed attempts are counted per address and hour in one row.
- **Names and addresses:** IPv4 only for now (`tcp4`); the name constraints are IPv4 too. A
  one-label suffix must be one routers use at home (`lan`, `home`, `internal`, `localdomain`,
  `intranet`, `private`, `router`), since one like `com` would let the CA sign anyone's site.
- **The pages:** `/pair` and `/ca` render from the web app's auth gate whenever the page is on
  the remote listener and unpaired; `routes/pair.tsx` only sends a paired browser to Home.
- **Extra headers** on the remote chain: `X-Frame-Options: SAMEORIGIN`,
  `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`.
- **On a device,** the network card's default is the exact host, never a wildcard pattern.
- **Finding 4** (the WebSocket Origin's scheme) is fixed on both chains: Guard checks upgrades on
  the remote one, and the terminal and live-view sockets compare the full origin on loopback.
  Finding 5 waits for stage 2 as planned.
- **Tests:** the e2e build lets the remote listener bind 127.0.0.2 only, on a fake `wlan0`, and
  names the computer `studio-e2e.lan`; the phone is a second Chromium with
  `--host-resolver-rules` and `ignoreHTTPSErrors`, so the e2e run doesn't install the CA.
- **Checked on a real phone (2026-12-06):** Chrome on Android installed the CA, accepted the
  name-constrained root for the router's name (`<host>.lan`), and paired over the home
  Wi-Fi. **Still unverified:** iOS (the `.mobileconfig` install and its name
  constraints), Safari's handling of the `__Host-` cookie, Origin and WebSockets over this TLS,
  and the router's name over WireGuard.

**Stage 2: passkeys and step-up.** WebAuthn registration at pairing, sign-in, and step-up. The
step-up tier opens remotely. A service worker and notifications on the remote origin. MCP sign-ins
in paste mode. Fix finding 5 (the MCP redirect's scheme). New dependency to discuss: a WebAuthn verifier (go-webauthn, or ES256
with "none" attestation by hand).

#### As built (stage 2)

Built on 2026-12-06, with these choices and differences:

- **Library:** `github.com/go-webauthn/webauthn`, the user's choice of 2026-12-06
  ([decisions](../decisions.md)). The RP ID is the name in the Host the device opened, without
  the port. A page opened by an address gets 409 `urn:sandbox-studio:address`, and the UI says
  why. User verification required, "none" attestation, resident keys preferred. A ceremony lasts
  2 minutes, is one per device and is used once; Studio checks its expiry with its own clock.
- **Store:** `remote_passkeys` (migration 084): ID, device, RP ID, public key, sign count,
  transports, AAGUID, backup flags, added and last used. `remote_devices` gains `signed_in_at`
  and drops the unused `passkey` column. A revoke deletes the device's passkeys in the same
  transaction.
- **Endpoints:** the ceremonies are plain handlers on the remote chain, outside OpenAPI:
  `POST /api/auth/passkey/options {use}` and `POST /api/auth/passkey {use, credential}`, where
  `use` is `register`, `step-up` or `sign-in`. New operations: Allow a passkey
  (`POST /api/remote/devices/{id}/passkey-window`, local only) and Remove
  (`DELETE /api/remote/devices/{id}/passkeys/{passkey}`, steer). `/api/auth/status` adds
  `signIn`, `passkeyName` and `url`, and its tier is `step-up` for a device with a passkey for
  this name.
- **Adding a passkey** needs an OK, as pairing did: within 10 minutes of pairing, within 10
  minutes of the host's **Allow a passkey**, or after a check with a passkey the device has. So a
  stolen cookie can't add a passkey of its own. At most 8 per device.
- **A passkey belongs to one device.** It never pairs a browser by itself: signing in again
  needs the device's cookie and that device's passkey. A passkey that iCloud or Google synced to
  another phone does nothing there.
- **Lifetime:** a device without a passkey is revoked after 14 idle days or 90 days, as before.
  One with a passkey is signed out instead: the API answers 401 `urn:sandbox-studio:sign-in`, the
  page shows **Sign in again**, and the passkey signs it in with a new cookie secret. Every check
  renews the 90 days. A signed-out device unseen for 90 days is revoked. Its cookie's Max-Age is
  400 days, Chrome's cap, so Studio's lifetime decides, not the browser's.
- **Step-up:** a check opens a 10-minute window, per device and in memory. Without one, a step-up
  route answers 403 `urn:sandbox-studio:step-up`, or `urn:sandbox-studio:no-passkey` on a device
  without a passkey. The web client asks in a dialog, since Safari runs WebAuthn only from a
  tap, then sends the request again. Reads that need step-up don't ask. A revoke, a sign-out,
  removing the last passkey and a restart close the window. Checks, sign-ins, and added and
  removed passkeys go to the remote log. A device without a passkey sees step-up controls off,
  with "Add a passkey in Settings → Remote access".
- **Failed checks** count toward the limit of 10 a minute and go to the log: a wrong RP ID or
  origin, no user verification, a sign count that went back, another device's passkey, and a
  reused, expired or unknown challenge. go-webauthn only flags a sign count that went back;
  Studio refuses it.
- **Approvals on a device:** after a check, also wildcard rules, rules wider than the teammate's
  usual scope, remembered decisions, pushes and pull requests, forge comments and reviews,
  credentials, souls, plans, memory, agents' permissions and MCP. Signatures with the host's
  key, Studio's own reports and kinds Studio doesn't know stay the host's.
- **MCP sign-ins** from a device use paste mode with the loopback redirect, bound to
  `device:<id>` instead of a Studio session. The phone opens the provider from a link in the
  paste dialog: a tab opened first would hide the passkey check. Finding 5: the redirect's and
  the callback's scheme come from the request. Studio's callback is plain HTTP on loopback, so
  a sign-in that came in over TLS and wasn't a device's is refused, not built wrong.
- **Notifications:** a service worker (`web/public/sw.js`; since "Offline on a device" below it
  also keeps the app's files, and on the host's own page does only that) shows the page's notifications, as Chrome on Android shows none without one, and brings
  the page forward on a tap. No web push: it needs the browser maker's push service, an outside
  party, so a phone hears from Studio only while a Studio page is open. iOS shows notifications
  only for web apps on the Home Screen.
- **Review fixes (before release):**
  - **Cookie rotation:** every passkey check (sign-in, step-up, register-check) and every added
    passkey gives the device a new secret and cookie, saved before it is sent. The old cookie
    steers for one more minute, for requests already sent, but gets no step-up and starts no
    ceremony; a signed-out device's old cookie gets no grace. So a copied cookie can't use or
    keep a check's window, or add a passkey of its own.
  - **Another passkey** on a device that has one takes a `register-check` in the same browser,
    which opens a 2-minute add window: two taps in the UI. Removing another device's passkey,
    or one of several of its own, takes a check; its own last one stays steer.
  - **Pairing:** `/api/pair/status` isn't rate limited (its 256-bit claim token guards it), and
    refused requests don't count toward the limit; the page polls every 3 s and backs off on a
    429. A wrong or expired cookie counts as a failed check on `/api/*` only, and is cleared.
    While the pairing page offers a passkey, AuthGate's poll doesn't swap it for Studio.
  - **Networks, not interfaces:** a tick is an interface and the IPv4 subnet it was on, and
    Studio binds only addresses whose subnet equals a ticked one. A new network shows as
    unticked; a ticked one the computer isn't on stays saved, "not connected now". Closing a
    socket (untick, leaving the network, a new port, off) ends every connection it accepted,
    WebSockets and event streams too. The old `interfaces` setting is ignored, so remote access
    starts off. A café on the same subnet as home still looks like home: telling them apart
    would need the gateway's MAC or the Wi-Fi's name.
  - A device's allow without a check keeps to the request's own host and port, and making a CA
    and changing the settings share a lock.
- **Tests:** a software authenticator in `internal/remote/passkeys_test.go`; the e2e run uses
  Chromium's virtual authenticator over CDP, and `POST /api/e2e/remote/devices/{id}/age` ages a
  pairing in memory. Chromium allowed WebAuthn with Playwright's `ignoreHTTPSErrors`.
- **Checked on a real phone (2026-12-06):** Chrome on Android added a passkey in Google Password
  Manager (backup eligible) with the router's name (`<host>.lan`) as the RP ID, against
  Studio's CA. **Still unverified:** a step-up check and a sign-in again with it, Safari on iOS
  and iCloud Keychain, and a synced passkey on a second device.

**Stage 3: other clients and names.** `studio tui -remote https://<name>:7881`: paired with a code,
the credential kept in the OS keychain, the CA pinned. The desktop app's "Connect to another
Studio", with the CA fingerprint from the QR (pinning in Wails' webviews is **unverified**).
Bring-your-own certificate (tailnet). The previews spike (done: S16). Optionally, move loopback
sessions to a table too, so logout revokes (finding 2).

#### As built (stage 3, clients)

Built 2026-12-07: the terminal pairs and reaches a remote Studio. The desktop app doesn't yet
(spike S15).

- **Command shape.** `studio pair [-name <name>] <address>` pairs once. The address is the one
  Settings → Remote access shows, such as `https://studio-host.lan:7881`. The port defaults
  to 7881, and `/pair` on the end is ignored. Then `studio -connect <name> tui` and
  `studio -connect <name> <command>` reach that Studio. `<name>` is the address or its first label
  (`studio-host`). `$STUDIO_CONNECT` does the same, and the flag wins. `studio pair` alone lists the
  pairings. `studio unpair <name>` signs out there and forgets the pairing here. It was `-remote`
  in the proposal; that flag was taken (`-remote=off` keeps the listener closed).
- **Flags before the command.** Go's flag package stops at the first word that isn't a flag, so
  `-connect` goes before the command. After it, the sandbox commands say so, and `studio tui`
  refuses extra words. An explicit `-connect` on a command that only works on this computer's
  Studio (`quit`, `restart`, `login-url`, `ssh`, a bare `studio`, …) is an error.
  `$STUDIO_CONNECT` never reaches those commands, so it can't stop the local Studio by mistake.
- **Pairing from a terminal** (`internal/remoteclient`):
  1. It fetches `/ca.crt` over TLS that trusts nothing yet. It checks that the certificate is a CA
     with name constraints, and that the leaf the listener showed on that connection chains to
     it for the host name.
  2. It prints the CA's six words and its SHA-256. The owner compares them with Settings → Remote
     access and types y. Anything else stops.
  3. Then it pins the CA: from here on, TLS to that Studio trusts that CA alone, never the system
     roots. Studio's CA may only sign for private names, so this trusts nothing else.
  4. It asks for the code that Add a device shows. A wrong code is asked again. It claims with
     `POST /api/pair/claim`, sending the listener's origin as `Origin`, as the pairing page does.
  5. It prints the two match words and asks `/api/pair/status` every 3 s until Allow. The answer
     that says allowed sets the device cookie.
  The device's name on the host is `-name`, or "Terminal on <this computer's name>". The host
  lists it by its User-Agent, `SandboxStudio-Terminal/<version> (<system>)`.
- **What is kept where.** The cookie and the pinned CA (DER) are one item in the OS keychain:
  service "Sandbox Studio", account `remote-device <origin>`. This uses the vault's keychain
  code (`secrets.KeychainItem`). So a changed index can't point the cookie at another CA. An index
  of the pairings, with nothing secret in it, is `remotes.json` in `$SANDBOX_STUDIO_HOME`, else in
  `sandbox-studio` in the user's config directory. There is no file fallback for the cookie. A
  computer without a keychain can't pair yet.
- **The client** (`internal/tui`). `tui.ConnectRemote` checks `/api/auth/status` first. The client
  then sends the device cookie, `Origin` and the User-Agent with every request. Event streams,
  chat streams and terminals go over `wss://` through the same pinned transport.
  - A cookie the server sets replaces the kept one. One cleared with `Max-Age=-1` drops it, so it
    isn't sent again.
  - `Close` doesn't sign out: on the listener, `/api/auth/logout` revokes the device. Only
    `studio unpair` calls it.
  - The terminal gets its own wording for refusals:
    - A 401 says the pairing ended (revoked, signed out or expired) and gives `studio pair <url>`.
    - A step-up or no-passkey problem says a terminal can't make a passkey check. It says to do
      the action on the host or in a browser paired with a passkey.
    - `HostOnly` is replaced by a sentence for a terminal.
  - A leaf that the pinned CA didn't sign (a new CA, or someone in between) gets its own message,
    and the cookie isn't sent.
- **Tier.** A terminal can't make a passkey check, so it stays at the steer tier. `ls`, `show`,
  `start`, `stop`, `suspend`, `resume`, `create`, `fork`, `ask`, chats, approvals of the exact
  host, checkpoints and terminals work. `rm` and `restore` (step-up) fail with the passkey
  message. Host-only routes fail with the host-only one.
- **Tests.** `internal/tui/remote_test.go` runs a test Studio's real remote listener on
  127.0.0.1, standing in for wlan0, as `studio-host.lan`. Over it, the tests cover:
  pairing as `studio pair` does it (CA words, a wrong code, a lower-case code, match words, the
  host's Allow), reads, the event stream, stop, a terminal's WebSocket past the guards, the
  step-up and host-only messages, revoke (401, cookie dropped), sign-out, and a new CA. The
  store and the command-line rules have unit tests with a fake keychain. Nothing touches the OS
  keychain.
- **Not done or unverified.** The desktop app (S15: Linux works in a prototype, macOS and Windows
  need a server-trust hook in Wails). A certificate of the owner's own (the other half of stage 3)
  can't pair a terminal yet: pairing wants the leaf to chain to `/ca.crt`. Sign-out revokes the
  device today. If browser sessions become revocable apart from devices, `studio unpair` should
  follow. No run against a real second computer yet.

#### As built (stage 3, server)

Built on 2026-12-07, beside the client half above.

**Browser sessions in a table (finding 2).**

- `web_sessions` (migration 085): ID, the SHA-256 of a 256-bit secret, the host it belongs
  to, the browser's User-Agent (200 characters at most), created and expires. The cookie is
  `<id>.<secret>`; Studio compares the hash in constant time and checks the host and the
  expiry. Studio loads the rows at start and keeps them in memory; a write goes to the store
  first. At most 512 rows: a new one pushes out the expired ones, then the oldest.
- **Lifetime** is still 30 days from the login, not renewed by use. The login ticket's 10
  minutes and the preview cookies' 8 hours are unchanged.
- **Logout** deletes the row, so a copy of the cookie stops working at once. It answers 401
  without a session, 500 if the store fails (the row stays, and so does the cookie).
- **Sign out everywhere** (`POST /api/system/sessions/sign-out-everywhere`, local only) deletes
  every row, the asking one too, and closes the requests in flight on them: event streams,
  terminals and the browser's live view end, as a device's do on a revoke. The page then shows
  the login screen with "You signed out everywhere", and needs a new login link. Paired
  devices aren't touched; they have Revoke all. **Settings → General → Browser sessions**
  lists the rows (`GET /api/system/sessions`, local only): the browser and platform from the
  User-Agent (anything else as "Command line"), when it signed in and was last used, the
  asking one first as "This browser", then by last use, the ones unused for 7 days folded
  under "Older". Each row but the asking one has Sign out (`POST
  /api/system/sessions/{id}/sign-out`, local only). Added 2026-12-14: an exchange from a
  browser whose cookie names a good session for the host ends that session (the new one
  replaces it), and `last_used_at` (migration 117) is written at most every 10 minutes per
  session, from the requests the middleware tracks.
- **Cookies from before the upgrade are refused,** not turned into rows. Taking one once would
  mean trusting a cookie that can't be revoked, possibly a copy (finding 1's sniffed
  `dev:lan` cookie), and giving it a revocable row with a fresh 30 days. Refusing costs one
  new login per browser: the desktop app logs in by itself, and `studio login-url` makes a
  link. The page says "Your login ended", and that the update ended it (`ended: "update"` on
  `/api/auth/status`, for a cookie with the old signature). So Sign out everywhere has nothing
  stateless left to end.
- **Not ended by it:** preview cookies (signed, 8 hours, per preview host), which a session
  hands out, and the control token, which belongs to the install key. Changing the install key
  still ends both.

**Bring your own certificate.**

- **Setting:** `remote-access-certificate`, a JSON pair of absolute paths (`~/` is expanded),
  apart from `PUT /api/remote`, so saving the other settings keeps it.
  `PUT /api/remote/certificate {certFile, keyFile}` and `DELETE /api/remote/certificate`,
  both local only, return the remote access view. The files stay where they are, such as
  `tailscale cert`'s output; Studio reads them, up to 1 MiB each, as the user it runs as.
- **Refused, with the reason in a sentence:** a missing or unreadable file, no PEM
  certificate, no private key, a key that isn't the certificate's, a certificate expired or
  not valid yet, one with no DNS name, a relative path, and remote access being off. And the
  name check: one of its names must cover the listener's name, the router's name or a bound
  address's name, or resolve to an address remote access listens on. Otherwise: "Its name,
  studio.example.com, doesn't resolve to an address remote access listens on (192.168.178.20).
  Tick the network it's on first, such as tailscale0 for a tailnet name." A wildcard covers one
  label, as in browsers.
- **Serving by SNI:** the TLS config asks for the own certificate first; a ServerName it covers
  gets it with its chain, any other name or an address gets Studio's CA leaf. The leaf's SANs
  are the names the CA permits, as before.
- **Names:** an own certificate's names join the listener's names, so the Host check takes
  them; the certificate's holder controls where they lead, so they don't open a rebinding
  hole. The order is the Name setting, then own-certificate names that resolve to a bound
  address, the router's name, `<host>.local`, the addresses, then its other names. Since
  2026-12-14 the router's names the listener used are kept (setting `remote-access-names`):
  a lease without a search domain (`search .`) no longer drops the name devices paired on,
  which the guard then answered with 421. A kept name is served while it resolves to a bound
  address, left out while it resolves to nothing or to another of the host's addresses, and
  forgotten after 3 lookups in a row send it to an address none of the host's interfaces has.
  The lookups of a round run at once, 3 s all told, before apply takes its lock.
  `<host>.local` that resolves only to addresses the listener doesn't bind (Avahi announcing a
  Docker bridge) goes after the addresses. The doctor's name check says which addresses the
  name resolves to, notes IPv6 ones the IPv4-only listener doesn't take, and while remote
  access listens nowhere names the unticked network the host is on; Home shows the same
  (`GET /api/remote/unticked`, which lists interfaces only, and nothing while remote access is
  off, before the listener's first apply or during one). The IPv6 note leaves out link-local
  addresses. So with
  the Name field empty, the URL and the QR codes move to the tailnet name, and devices open
  Studio without its CA. The Name field also takes a name only the own certificate covers
  (one the CA's constraints don't), and loses it again when the certificate goes.
- **No CA for those names:** `/api/pair/info` says `trusted` when the page's name is covered,
  and the pairing page then hides "First time? Trust Studio's certificate". **Add a device**
  skips its first step when the URL's name is covered, and `/ca` on such a name says the phone
  doesn't need it there.
- **Renewal:** every 30 seconds, with the interface watch, Studio stats both files. A changed
  size or modification time, or a failed last read, reads them again. A good pair replaces the
  old one for new handshakes; a bad one keeps serving the last good certificate and says why in
  Settings and in `studio doctor` (warn), until it expires (fail). Settings and the doctor warn 14
  days before expiry. After a restart, files that don't read leave remote access on Studio's
  CA leaf and say so.
- **A device paired under one name, opened by another:** its `__Host-studio_device` cookie is
  host-only and its passkeys' RP ID is the name, so by the other name it is a new browser. It
  sees the pairing page; pairing there makes a second device entry, and a passkey is added
  again for that name. This was so for the router's name and `.local` already, and the user
  page says to use one name everywhere. The UI says it when choosing a certificate: the URL
  moves to its name, and phones paired by another name pair again there, or keep using that
  name. Stopping the certificate doesn't revoke the devices paired by its name: they come back
  if it does, and Revoke ends them.
- **Asking tailscaled directly** (`tailscale/tscert`) is a follow-up: it would make an
  indirect module a direct one, it needs the user to be tailscaled's operator, and a first
  certificate can take a minute to issue. The files cover it: `tailscale cert` writes them, and
  running it again from a timer renews them.
- **Tests:** `internal/remote/owncert_test.go` (refusals, SNI, renewal, a broken renewal,
  restart, expiry, removal), `internal/webauth/sessions_test.go`, and two e2e specs: `sessions`
  (a copied cookie after logout, Sign out everywhere with two browsers) and `remote-own-cert`
  (the e2e build writes a certificate for a tailnet name signed by a stand-in CA, and the phone
  pairs by that name without the "First time?" step).
- **Still unverified:** a real `tailscale cert` file pair, and a phone opening the tailnet
  name. Both need a tailnet.

#### As built (offline on a device)

Built on 2026-12-19. The installed web app opens without a connection and shows Studio as the
device last saw it, read-only. Artifacts offline are left for later.

**The app's files.**

- The build writes a list into `sw.js` (`web/shell-files.ts`, a Vite step): its version, the
  SHA-256 of its `index.html` and the hashed assets, icons and manifest. The worker fetches them
  when it installs, compares the index with its hash, and puts the index in the cache last, so a
  cache with an index is whole. Left out are the syntax highlighter's grammars and the workers'
  own files, two thirds of the build: 350 files, 7 MB uncompressed, remain. A failed fill doesn't
  stop the worker, which notifications need; it tries again after a page loads.
- **Nothing else is ever cached**, but what another app shared (`studio-shared`): it waits for the page
  at `/share`, is gone after an hour, and goes with the copies. The worker answers page loads and the listed files; `/api`,
  `/git`, artifacts (`/a/`), the CA's downloads and MCP callbacks go to the browser untouched.
  The index is safe to cache: it is the same embedded file for everyone, with no session in it,
  and the CSP on it has no nonce. It keeps its headers in the cache.
- **Page loads** go to the network first, and open from the cache when it fails or hasn't
  answered after 3 seconds. Listed files come from the cache, as their names are their content.
- **A new version** installs beside the old one and waits. The page says "Studio was updated.
  Reload to use the new version." and reloads on **Reload**. It reloads by itself only as the one
  page, out of view or untouched since it came back, with nothing half done; a page that came from Studio
  after the update already runs it, and lets it take over without a word. The old version's
  cache goes when the new one takes over. The page asks for updates when its socket opens
  again, when it comes back in view, and every hour.
- **On loopback** the worker keeps the files too, 10 seconds after the page loaded, and nothing
  else: with Studio down, the page opens and says "Studio isn't running", and goes on by itself.
  Previews and DevTools are other origins (`*.localhost`), and so is the dev server, which
  registers none. The desktop app doesn't either: it has its own way to start Studio.

**The copies.**

- They are in IndexedDB (`studio-offline`), on the remote origin only: the answers of an explicit
  list of queries (`web/src/lib/offline/kept-queries.ts`), and the last 200 items, 1 MB at most,
  of the 20 last changed chats. The list: environments, pending approvals, and each environment's
  teammates, computers, chats, terminal sessions and Lead, and each teammate's timeline and list
  of artifacts. All are in the read tier. An MCP sign-in's address and code are taken out of its
  approval. Pictures, files, diffs, terminals and settings aren't kept.
- A test asks every GET path of the API through the same code and fails if one that isn't on the
  list reaches the disk, or one on it isn't in the read tier.
- The query library's own persister (`@tanstack/query-persist-client-core`) writes and restores
  them. Changed answers are written together every 5 seconds, and a chat that streams every 10,
  not on every token; also when the page is hidden. The rest of the 20 chats are read in the
  background after the chat list arrives, one at a time and each at most once a minute.
- Chats that ended up deleted are dropped with the next list.

**Their lifetime.**

- The host sets it in **Settings → Remote access → Offline copies**: off, 1, 3 (the default) or
  7 days (`PUT /api/remote/offline`, local only; the global setting `remote-offline`).
  `/api/auth/status` tells a signed-in device as `offlineDays`, and that answer is the only thing
  that lets a browser keep anything. They count from the device's last contact, which the page
  notes every 30 seconds.
- **Off** wipes them: at once on a connected device, on the next contact on others.
- **A clock set back** by more than 10 minutes from the latest time the page saw ends them, as
  it can't say any more how long ago the contact was. The check runs when the page opens and
  every 30 seconds.
- **A revoked device** gets `Clear-Site-Data: "cache", "storage"` with the answer that clears its
  cookie, on any path, and the page wipes the copies itself too. So does signing out or pairing
  again. One that only has to sign in with its passkey loses the copies and keeps its drafts.
- **No crossing over:** the database holds the ID of the device it is for, and each write checks
  it in the same transaction. A tab from before the browser was paired again, or still open after
  another tab signed out, can't write into it; the tabs tell each other, and the old one closes
  what it shows. Every copy is under its environment's ID.
- **Only the build that wrote them reads them.** The database also holds the page's build, by its
  entry script's hashed name, as an update may change the shape of an answer. A page of another
  build shows and writes none. Opened without Studio, it drops them and says "Can't reach Studio",
  with the last contact; once Studio answers, it takes the database over and keeps copies anew,
  as after pairing. A page takes it over only as it opens, so a tab left open from before the
  update can't take it back. Drafts stay.

**Offline on the page.**

- The page is offline when Studio doesn't answer, whatever the phone says about its network:
  after a failed or slow request, or when the live socket drops, it asks `/api/auth/status`. It
  then asks again every 5 seconds while in view. A page that opens waits 1.5 seconds for Studio.
- A bar says "Offline: as of 14:02". Marks of work going on stand still and fade, and a turn that
  ran "was working". Approvals, questions, queued messages and everything else that answers or
  changes is off, with why, like the host's own controls. No request is sent while offline, and
  **none is queued**: the API client refuses them, and changes don't wait for the network as the
  query library would have them do.
- Pages without copies say "This page needs Studio". One that was open already stays, with its
  controls off, so nothing half written is lost.
- **A message written offline** stays a draft in its chat. It is kept past the end of the app
  (`localStorage`, under the device's ID), not its attached files, and goes only when the user
  taps Send.
- Back online, everything is read again and the bar goes.

**What it costs.** The copies aren't encrypted by Studio: whoever can open the phone's browser
can read them, as they can an open session. They are bounded by the read tier, the days and the
phone's own lock and encryption. A lost phone that never reaches Studio again keeps them on its
disk past their days, though the page no longer shows them and wipes them when it opens. iOS
clears a web app's storage after some weeks without use. The worker needs the certificate to be
trusted: a phone that only clicked the warning away has no offline mode.

**Tests:** `web/src/lib/offline/*.test.ts` with `node --test`, `internal/remote/offline_test.go`,
and the e2e spec `remote-offline` (offline with a reload, an approval that can't be answered, a
draft across the app's end and its Send, Studio out of reach on a working network, copies of
another build, the expiry,
the setting, a sign-out and a revoke). **Not verified:** a real iPhone or Android phone.

## UI sketch

**Settings → Remote access**, after Ports and LAN. Its header line says either "Off. Studio answers
only on this computer." or "On at https://studio-host.local:7881 · 2 devices".

- **Listen on:** one checkbox per interface with a private address ("Wi-Fi (wlp3s0)
  192.168.178.20", "Tailscale (tailscale0) 100.88.1.2"). Then the port, and the name (default
  `<hostname>.local`). With nothing ticked, remote access is off.
- **Certificate:** the fingerprint words, the date it was made, **Download** (.crt, iOS profile),
  and **Make a new CA** (devices must install it again).
- **Devices:** rows with the name, the browser and platform, when it was paired, last seen, the
  last IP, and a passkey mark. ⋯ offers Rename and Revoke. Then **Add a device** and **Revoke
  all**.
- **Log:** the latest pairings, revokes, and failed attempts.
- On a device the page shows only Devices (revoking works) and "Change these settings on the
  host."

The **Add a device** dialog has the two steps above. Step 2 counts down the code's 5 minutes, and
turns into the Allow/Deny prompt with the match words when a phone claims it.

## Tests

- `internal/remote` units: Host allowlist (a rebinding name, `localhost`, `*.localhost` and a
  preview host each get 421). Exact Origin with the scheme on unsafe methods and upgrades. A
  missing Origin on POST gets 403. The interface watch rebinds and never binds `0.0.0.0`. CA name
  constraints, leaf SANs, EKU and validity.
- `internal/webauth` units: device cookie valid, expired, revoked. `studio_session` and the
  control token refused on the remote chain; a device cookie refused on loopback. Pairing expiry,
  single use, 5 tries, no cookie before Allow.
- A tier test: every huma operation and every mux route has a tier. A device gets 403 on local-only
  routes and, before stage 2, on step-up routes.
- `internal/gateway`: the remote port is in `reservedPorts`. A connection to the host's LAN address
  on it is refused, even with a local network entry for the range.
- e2e (`web/e2e/remote.spec.ts`): `studio.ts` gets a `remote` option. The e2e build lets the remote
  listener bind `127.0.0.2` as its "LAN" address, and Chromium starts with
  `--host-resolver-rules` for the name and `--ignore-certificate-errors-spki-list` with the CA's
  hash, so the page is a real secure context. The test runs the pairing between a host context
  and a "phone" context (iPhone viewport): the code, Allow, then Home. The phone approves a held
  connection, sees "Do this on the host" on a secret, and the "only on the machine running Studio"
  preview message. A revoke from the host closes the phone's stream and the next request returns
  the pair page. Request contexts check a wrong Host, a cross-origin POST and upgrade, and the
  device cookie on the loopback address. Stage 2 adds a CDP virtual authenticator for passkeys.
- `web/e2e-live`: one test binding a second address on the real build, run in the release dry
  run.

## Open questions

| # | Question | Recommended answer |
|---|---|---|
| Q1 | Which client first? | The phone's browser on the home LAN. Laptops use the SSH tunnel until stage 3. |
| Q2 | From outside home too? Do you run Tailscale or a router VPN (WireGuard)? | Yes, through the same listener on that VPN's interface. Never a public tunnel. |
| Q3 | Approvals from the phone without a passkey check? | Network and browser-click approvals yes; pushes, credential fills and wildcard rules need step-up. |
| Q4 | Secret values on a device, ever? | Never readable. Writing a new value with step-up is fine. |
| Q5 | Session lifetime? | 14 days idle and 90 days absolute in stage 1; with passkeys, a tap renews. |
| Q6 | May a paired device pair others or change remote settings? | No. It may revoke devices, itself included. |
| Q7 | Previews on the phone? | Not in stages 1–2. Built 2026-12-23 as spike S16 recommends: previews on the listener's IP address, a port each, with Studio by name only, behind a switch that is off ([Previews](apps.md#previews)). |
| Q8 | Studio's own CA, or a real certificate? | Studio's CA by default; your own certificate files (such as a tailnet cert) as an option in stage 3. |
| Q9 | Port and name? | `-addr`'s port + 3 (7881). The name is the router's name for the host when there is one (`studio-host.lan`), since it also resolves over the VPN; `<hostname>.local` otherwise. One name everywhere: cookies and passkeys belong to it, so a device that uses the IP at home and the name away pairs twice. |
| Q10 | New dependencies: a QR encoder and, in stage 2, a WebAuthn verifier? | A small QR encoder in Go that renders SVG; go-webauthn after the issue discussion. |
| Q11 | `dev:lan` meanwhile? | Keep it for development, documented as trusted-LAN-only. Don't use it as the phone's daily path. |
