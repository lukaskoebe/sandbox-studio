# API, auth and storage

## HTTP API

- `net/http` routing and `log/slog`. Operations are declared with
  [huma](https://github.com/danielgtaylor/huma) in `internal/api`, which produces the
  OpenAPI 3.1 document.
- `make api` writes it to `web/openapi.json` (`studio openapi`) and generates
  `web/src/lib/api/schema.gen.ts` with `openapi-typescript`. CI fails if either is stale.
- Almost everything is under `/api/environments/{env}/...`. Global routes: environments,
  `/api/approvals`, `/api/events`, `/api/health`, `/api/provider-kinds`, `/api/setup`
  (the guided setup, for the environment named in `?env=`), `/api/onboarding` (Home's Get to
  know Studio card, the first-time tips and the one-time notes, for `?env=`) and `/api/system/*`
  (doctor, autostart, updates, the previews setting, the host's git identity, its folders for
  a local forge).
- Streaming endpoints are plain handlers outside huma (`api.go`, `exports.go`, `uploads.go`): SSE at
  `/api/events` for change notices (see [approvals](approvals.md#realtime-and-ui)) and at
  `…/chats/{chat}/stream` for a chat, which the terminal UI follows; WebSockets
  (`coder/websocket`) for the web UI's socket `/api/live` (below), terminal attach and the
  browser live view; sandbox export download and import upload; a file upload into a sandbox's
  workspace (`uploads.go`, see [guest agent](guest-agent.md#uploads)).
- `/api/live` (`live.go`, `web/src/lib/live.ts`) is one socket per web UI tab for everything the
  tab follows: the change notices of `/api/events`, and the chats it shows, each with the events
  of its stream. Studio speaks HTTP/1.1, on loopback and over remote access, and there a browser
  keeps six connections to it for all its tabs; a stream per tab and per open chat took them
  all after a few tabs, and the next chat stopped updating while requests waited. Browsers pool
  WebSockets apart from those six. The tab sends `{"type":"follow","sub":N,"env":…,"chat":…,"after":rev}`
  and `{"type":"unfollow","sub":N}`, where `sub` is its own name for the follow; Studio sends
  `{"type":"change","change":…}`, `{"type":"chat","sub":N,"event":…,"rev":…,"data":…}` with
  the chat stream's `chat`, `turn`, `item` and `queue` events, and `{"type":"end","sub":N,
  "status":…}` when the chat is deleted (404) or can't be read. Studio subscribes to the notices
  before the socket opens, so the tab reads again what it read before the open. A tab follows
  at most 32 chats; one that falls behind on the notices loses the socket and opens it again,
  and then follows its chats again from their last revs.
- The handler chain is `api.Guard(auth.Middleware(preview.Route(…, mux)))`; the embedded UI
  (`internal/webui`) is served at `/`.
- The e2e build (`-tags e2e`) adds a control API under `/api/e2e/` for the fake runtime. It
  isn't in the OpenAPI document; see [frontend](frontend.md#end-to-end-tests).

## Auth

Studio's main listener is on loopback only. `internal/webauth` and `internal/api/guard.go`
protect it from other local users and from web pages. Remote access, when the user turns it on,
adds a second listener with a chain of its own ([below](#remote-access)).

- `Guard` rejects a Host that isn't a loopback name (DNS rebinding) and unsafe methods whose
  Origin is another site (e.g. a form on a preview page). A WebSocket upgrade's Origin has to
  match Studio's in scheme as well as host and port.
- On Studio's own host (not a preview's or DevTools' name under `.localhost`), `Guard` also
  sends `Content-Security-Policy: frame-ancestors 'self'` and `X-Frame-Options: SAMEORIGIN`, so
  no other site can frame Studio's pages to steer a click. Studio's UI frames only artifacts,
  from its own origin (their own policy names it), and previews and DevTools on their own hosts.
- The loopback chain refuses a request that carries a device cookie (`__Host-studio_device`),
  even beside a valid session: 403, and `/api/auth/status` says `tier: "local"`. A device's
  cookie means something only on the remote listener.
- At start Studio logs a one-time login link, and on a color terminal also prints it in a
  framed box (not when `NO_COLOR` is set or stderr is not a terminal). The ticket is in the
  URL fragment, removed before the app loads data, and exchanged once within ten minutes for
  a host-bound `studio_session` cookie (HttpOnly, SameSite=Strict, 30 days). In a
  terminal Studio also opens a second link in the browser (`-no-browser` turns that off).
- Each session is a row in `web_sessions`: the cookie is `<id>.<secret>`, and the row keeps
  the secret's SHA-256, the host, the User-Agent and the expiry. `/api/auth/logout` deletes
  the row, so a copy of the cookie stops working too. `GET /api/system/sessions` lists them,
  and `POST /api/system/sessions/sign-out-everywhere` (Settings → General) deletes every row,
  the caller's too, and ends their event streams and terminals; both are local only. Cookies
  from before sessions were rows (signed with the install key) are refused.
- A request without a session says why when it carries a session cookie, so the login gate
  can tell a browser whose login ended from one that never logged in: `/api/auth/status` and
  the API's 401 have `ended`: `update` (a signed cookie of an older Studio), `expired` or
  `signed-out` (it names no session: logged out, Sign out everywhere). Without a cookie there
  is none; the web app then remembers in local storage that it had logged in.
- The login ticket shows in `studio.log` (mode 0600) and in the browser command's arguments,
  where another local user could see it; it works once, for ten minutes.
- The web app's login gate polls `/api/auth/status` every three seconds while its tab is
  visible, so a page opened while Studio was down, or left on the gate during a restart,
  connects by itself with the cookie it has.
- `studio login-url` asks the running server for a fresh link, authenticating with a control
  token derived from the install key; only the short-lived ticket reaches the browser.
- Previews: opening one issues a one-minute ticket that sets a separate host-scoped
  `studio_preview` cookie for that preview host (eight hours, SameSite=Lax). Studio's
  cookies are stripped before proxying to the guest, and guest responses can't set Studio
  cookies or cookies for sibling hosts.
- The chat's preview panel frames the preview cross-site, so its login (`embed=1`) sets
  `studio_preview` as SameSite=None, Secure and Partitioned, which only frames under
  Studio's site get. Chromium sends a framed page's service worker no partitioned cookie,
  neither for its script nor for its fetches, so the same login also sets
  `studio_preview_frame`: SameSite=None and not partitioned (a browser that blocks
  third-party cookies drops it, and the worker stays out). It counts only for requests
  with `Sec-Fetch-Site: same-origin` or `Sec-Fetch-Mode: navigate`, which the preview's own
  pages and worker send and another site's requests can't (browsers set those headers);
  its signature is of its own kind, so it can't stand in for `studio_preview`.
- The desktop app's webview keeps no cookie for a framed preview at all: WebKitGTK's libsoup
  refuses SameSite=None without Secure and Secure over http, `*.localhost` included, and
  macOS's WKWebView blocks third-party cookies. So the app's panel asks for `keyed=1` and frames
  `<port>-<id>-<key>.localhost`, whose first label ends in the preview's key: 128 bits of a MAC
  of the plain host and port under the install key (`internal/webauth/keyed.go`). The gate lets
  in whatever comes to that host with the right key, no cookie needed, and refuses a wrong one.
  The key stays the same for a preview, so its origin and storage do too; it is as good as a
  login for that one preview, for whoever learns the address. Such a preview's responses get
  `Referrer-Policy: same-origin` unless the app sets one, so the host doesn't go to other sites.
- A module service worker's script and imports come without cookies; they carry a capability
  in their URL instead, which the gate accepts only on the browser's own worker fetches →
  [guest agent](guest-agent.md#terminals-and-previews).
- While the panel shows a preview, it logs in again once the login is an hour old, from a
  hidden frame and with a new ticket (`renew=1`): the login sets both cookies and answers with
  an empty page instead of the preview. An app left open keeps working past the eight hours,
  its service worker's fetches included, without being reloaded. The panel checks every
  minute, which catches up after the computer slept, and when its tab shows again.
- An app behind HTTP basic auth: a framed page's challenge (`401` with a `Basic`
  `WWW-Authenticate`, `Sec-Fetch-Dest: iframe`) reaches the browser as a page without the
  challenge, which posts its realm and path to the frame's parent, so the browser shows no
  dialog over all of Studio (`internal/preview/basicauth.go`). The panel asks in its own dialog
  over the preview, sends the sign-in with `PUT …/previews/{port}/basic-auth`, and opens the
  page again. Studio keeps it in memory only, until it stops, and adds it to that preview's
  requests that carry no `Authorization` of their own; one the app refuses is dropped and asked
  again (`DELETE` forgets it). A preview in a tab of its own keeps the browser's dialog.
- The panel's address bar: Studio can't read a framed preview's address across origins, so the
  script every preview page loads first (`/__studio/preview-sw.js`, `internal/webauth`) also
  carries a bridge to the panel. It posts only to Studio's page: the frame's parent, on a
  loopback host at the preview's port, and the frame's ancestor where the browser names it. It
  reports the path as a page loads and on pushState, replaceState, popstate and hashchange,
  says when a page starts to leave (the loading bar), and hands Studio a click on a link to
  another site instead of following it: Studio opens it in a new tab, or, for `localhost:<port>`
  or another preview host of the same sandbox, switches the panel to that port. It takes back,
  forward and go-to-a-path commands from that page only, the path on its own origin. A page
  without the bridge (not HTML, or before Studio's script) still opens a typed path, with a new
  login on it.
- Redirects (`internal/preview/redirect.go`): an app writes its own address as it sees it,
  such as `http://localhost:3000/login` from a base URL in its config, which the browser would
  take to the user's own computer. So the proxy rewrites a `Location` (on any status, a 201's
  too) and a `Refresh` that name the computer: `localhost`, a loopback or unspecified address
  (`127.0.0.0/8`, `::1`, `0.0.0.0`, `::`), the computer's host name (the guest's hello, which is
  the sandbox's name), or a preview host of the same sandbox on the same Studio port. The same
  port becomes the preview's own host, keyed if it was, with the path, query and fragment.
  Another port's preview has a cookie of its own, so a tab's navigation there goes through a
  one-time login on it: a new ticket in the `Location`, with `next` (a keyed host goes straight
  to the other port's keyed host). A response that carries a ticket is `Cache-Control:
  no-store`, as a cached 301 or 308 would send the browser to a used ticket from then on. A
  `Refresh` gets one if its delay is 30 seconds at most, half a ticket's life; a longer one gets
  the plain address. A script's fetch, a 201 and a POST's 307 or 308 get the plain address,
  which lets in only a browser already logged in there. Tickets for redirects are kept apart
  (`Auth.IssuePreviewRedirect`): 32 per sandbox and 128 in all, the oldest going first, so an
  app that redirects in a loop can't push out the panel's or the desktop launch's tickets. Relative addresses, other
  schemes and sites, other sandboxes' previews, another Studio port and `*.localhost`
  subdomains stay as they are. Who reaches what doesn't change: the login is for the same
  sandbox, whose app reaches its other ports anyway.
- In a frame (`Sec-Fetch-Dest: iframe` on a navigation), a redirect to another port or another
  site becomes a page of Studio's (200, `no-store`, the app's cookies kept). Its script shows
  it only in the panel's frame: the parent is the top window, on a loopback host at Studio's
  port (and the frame's ancestor, where the browser names it), and of another origin. There the
  port page posts the bridge's link message for `localhost:<port>/path`, so the panel switches
  to that port, or says nothing listens there; the away page offers Open in new tab, an `open`
  message on which the panel opens the page that redirected (after a POST, the one shown) in a
  tab of its own, and Continue here. Sign-in pages refuse to be framed, and the cookies an app
  sets in the cross-site frame, such as a sign-in's state, never reach a tab. Any other frame,
  such as one of the app's own, goes on at once to where the redirect went, another port
  through its login with `embed=1`, and without scripts by a `<noscript>` refresh.
- An HTTPS address of the computer, or of a preview host of the same sandbox, from a preview
  reached over plain HTTP (`X-Forwarded-Proto: http`), gets a page saying that the preview
  can't follow it: Studio speaks plain HTTP to the guest and serves previews over plain HTTP, so
  it would loop on an app that insists on HTTPS (ASP.NET Core's `UseHttpsRedirection`, which
  builds the address from the preview's `Host`) or leave the preview. A script's fetch keeps the
  redirect.
- A guest's `Set-Cookie` whose `Domain` is the computer's (`localhost`, a loopback or
  unspecified address, its host name) or the preview's own host loses the attribute, so the
  cookie is host-only on that preview: in the computer it reaches every port of localhost, here
  that preview alone. Any other `Domain` is still dropped.
- What the proxy can't rewrite: addresses a page builds in the browser. Where the browser has
  the Navigation API (Chromium), the bridge cancels a framed page's own navigation to
  `localhost:<port>` (a script setting `location`, a meta refresh, a form) and hands it to the
  panel as a link. Otherwise, and in a tab of its own, `location.href`, `fetch` or a form to
  `http://localhost:8080` reach the user's computer. Each port is a site with its own login, so
  pages can't share cookies or fetch across ports either; a dev server's proxy keeps an API on
  the page's origin. An OAuth provider calls back to the address registered with it, so
  `http://localhost:3000/callback` lands on the user's computer: the preview's address
  (`http://3000-<id>.localhost:<studio-port>/callback`) has to be registered too.
- Both of the panel's frames (the preview and the hidden renewal) are sandboxed with
  everything a web app needs (scripts, its own origin and storage, forms, dialogs, popups that
  leave the sandbox, downloads) but top navigation, so a script in the preview can't send
  Studio's page elsewhere by setting `top.location`. A link of the preview's own that targets
  `_top` or `_parent`, which the sandbox would block, the bridge opens in the frame. Its origin
  stays its own, so the login cookies and the keyed host work as before.
- The Vite dev server (`pnpm dev`, `pnpm dev:lan`) proxies `/api` with Studio's origin and
  goes through the same login exchange; it gets no key or bypass. `dev:lan` is plain HTTP on all
  interfaces, so it is for a LAN you trust only ([frontend](frontend.md#development)).

### Connected Studios

`/api/studios` lists, adds, renames and removes the Studios on other computers, over SSH; all of it is
the host's only. `POST /api/studios/{id}/open` answers with an address that opens one, once. Requests to
`studio-<id>.localhost` never reach this Studio's API: `internal/connected` sends them to that Studio
with its login there. See [the design](design/connected-studios.md#as-built-stage-1).

### Remote access

Off by default. The host's own browser or app turns it on in Settings → Remote access, and
`-remote=off` keeps it off for one run. The design and its threat model are in
[design/remote-access.md](design/remote-access.md); the code is `internal/remote`.

- **The listener:** TLS only, HTTP/1.1, on the private or CGNAT addresses of the interfaces
  the user ticks, never `0.0.0.0` or a public address. The port is `-addr`'s plus 3 (7881) unless
  changed, and the gateway counts it among Studio's own ports. Studio follows address changes:
  it binds a new address, closes the old one, and re-issues the certificate.
- **The certificate:** Studio's own CA, apart from the environments' CAs: ECDSA P-256, five
  years, its key sealed by the vault. Critical name constraints let it sign only names under
  `.local`, `home.arpa` and the suffix the user gave when it was made (such as `lan`), and
  only `10/8`, `172.16/12`, `192.168/16` and `100.64/10`. The leaf lives in memory: 90 days,
  renewed with 30 left. Its names are the name devices use (the router's DNS name for the host
  when it resolves to a bound address, else `<hostname>.local`, or the user's own), then each
  bound address. `/ca`, `/ca.crt` and `/ca.mobileconfig` serve the CA to an unpaired phone; its
  SHA-256 shows as six words on both screens.
- **Your own certificate:** `PUT /api/remote/certificate {certFile, keyFile}` (host only) points
  Studio at a PEM certificate and key, such as `tailscale cert` output; `DELETE` stops using
  it. Studio refuses files that don't read or match, an expired certificate, and one none of
  whose names covers the listener's names or resolves to a bound address (422, with the reason
  as `detail`). The listener serves it by SNI for the names it covers, and the CA's leaf
  otherwise. Its names join the listener's names, and one that resolves to a bound address
  comes first unless the user set a name. Studio stats the files every 30 seconds and reads them
  again when they change; a pair that doesn't read keeps the last good one serving.
  `/api/pair/info` says `trusted` for a name it covers, and the remote access view has
  `ownCert` and `urlTrusted`.
- **Offline copies:** `PUT /api/remote/offline {days}` (host only; 0, 1, 3 or 7) sets how many
  days after its last contact a device may show what it kept. `/api/auth/status` tells a
  signed-in device as `offlineDays`. The answer that ends a pairing (revoked, expired, signed
  out) carries `Clear-Site-Data: "cache", "storage"`.
- **Its chain:** `remote.Guard` → device check → `remote.Tiers` → the API. It serves the API,
  the web app and the pairing endpoints, and nothing else: no previews, DevTools, launch, quit,
  login exchange or MCP callback. It never reads `studio_session` or the control token.
- **Guard:** the Host must be one of the certificates' names with the listener's port (else
  421; `localhost` is refused too). Unsafe methods and WebSocket upgrades need an Origin of
  exactly `https://<Host>`. API requests a browser marks as from elsewhere (`Sec-Fetch-Site`
  other than `same-origin` or `none`) are refused. Responses carry `X-Frame-Options: SAMEORIGIN`, `X-Content-Type-Options:
  nosniff` and `Referrer-Policy: no-referrer`. No HSTS: it would also cover `dev:lan`'s port.
- **Pairing:** `POST /api/remote/pairings` (host only) opens one pairing at a time, for five
  minutes. QR 2 carries a 128-bit secret in the URL fragment; the 8-character Crockford code
  (`XXXX-XXXX`) works too. Five wrong codes close the pairing. `POST /api/pair/claim` from the
  phone shows its name, user agent, address and two match words on the host, which answers
  Allow or Deny within two minutes. Only then does `POST /api/pair/status` hand the phone its
  cookie, once.
- **Devices:** `remote_devices` keeps a SHA-256 of each device's secret. The cookie is
  `__Host-studio_device=<id>.<secret>`: Secure, HttpOnly, SameSite=Strict. A device unseen for
  14 days or signed in 90 days ago pairs again, or, with a passkey, signs in again with it.
  Revoking one (`DELETE /api/remote/devices/{id}`) deletes it and its passkeys, and closes its
  open connections at once, event streams and terminals included; **Revoke all** also turns
  remote access off.
- **Passkeys** (WebAuthn, through `go-webauthn`): the RP ID is the name the device opened Studio
  by, never an address (409 `urn:sandbox-studio:address`). User verification is required,
  attestation "none". The ceremonies are `POST /api/auth/passkey/options` with
  `{"use": "register" | "step-up" | "sign-in"}`, then `POST /api/auth/passkey` with the same
  `use` and the browser's `credential`; both answer with the device. A challenge lasts two
  minutes and works once. A device adds its first passkey within ten minutes of pairing or of
  the host's `POST /api/remote/devices/{id}/passkey-window` (host only), and any later one after
  a check. `remote_passkeys` keeps each one's public key, sign count, transports and backup
  flags; `DELETE /api/remote/devices/{id}/passkeys/{passkey}` removes one. A device whose pairing
  ran out but has a passkey is signed out, not revoked: the API answers 401 with type
  `urn:sandbox-studio:sign-in`, and `"use": "sign-in"` gives it a new cookie secret. A passkey
  never signs in a browser without its device's cookie.
- **Tiers:** every operation has one, in `internal/api/tiers.go`, published as `x-studio-tier`
  in the OpenAPI document. A device may call `read` and `steer` operations, and `step-up` ones
  within ten minutes of a passkey check (`"use": "step-up"`); `local` ones are the host's
  always. Without a check, a step-up operation answers 403 with type
  `urn:sandbox-studio:step-up`, or `urn:sandbox-studio:no-passkey` from a device without one;
  the web app asks for the passkey and sends the request again. An operation or plain route
  without a tier is `local`, and a test fails until it gets one. A local-only refusal is 403
  with "Do this on the computer running Studio." `/api/auth/status` tells the web app its tier
  (`steer`, or `step-up` with a passkey for this name), `signIn`, and `passkeyName`. Approvals
  follow the same split: a device allows network requests for the exact host and browser
  clicks, and after a check also wildcards, remembered decisions, pushes, credentials and MCP.
  A device's MCP sign-in uses paste mode with the loopback redirect.
- **Limits and the log:** ten failed device or passkey checks a minute from one address block
  it for ten minutes (429); pairing endpoints take ten requests a minute per address.
  `remote_log` keeps pairings, denials, revokes, new addresses, passkeys added and removed,
  sign-ins, passkey checks and failed attempts (counted, not one row each), shown in Settings.

## Storage

- SQLite through `modernc.org/sqlite` (pure Go, with FTS5), one file `studio.db` with WAL,
  foreign keys on and a 5 s busy timeout.
- Migrations are embedded SQL files, `internal/store/migrations/NNN_name.sql`, applied in
  order, each in its own transaction (foreign keys off during the migration and checked
  before commit, as SQLite's table-rebuild procedure needs). `PRAGMA user_version` counts the
  applied ones. A database with more than this binary knows, which a newer Studio migrated, is
  refused (`store.ErrNewerSchema`) and left untouched, so an older binary never runs on tables
  it doesn't know, and a downgrade or an updater's rollback needs the backup from before.
- Every query on environment-owned data takes an environment ID, so rows can't leak across
  environments by accident.
- Memory keeps its own tables in the same database (`internal/memory`).
- The template build worker holds a nonblocking OS file lock derived from the database
  path (Linux, macOS, Windows), so two processes never recover or claim the same build
  queue.
