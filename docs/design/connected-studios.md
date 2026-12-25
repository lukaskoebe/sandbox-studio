# Connected Studios

Status: stages 1 to 3 are built (2026-12-23, [as built](#as-built-stage-1)), and the other Studios
are [part of this one's lists](#as-built-part-of-this-studios-lists) (2026-12-24). The paired
connections of stage 4 are a concept from 2026-12-22, when the way over SSH was tried
([S17](../spikes.md#s17--another-studio-over-ssh-2026-12-22)), also to a Studio inside a Studio
computer. It builds on [remote access](remote-access.md).

## Goal

The owner has a Studio on more than one computer, such as a desktop, a home server and a laptop.
From the one in front of them they see what waits on each, open any of them, and work there as if
they sat at it.

## Non-goals

- One merged Studio: teammates, rules and secrets stay on the computer they are on.
- Other people's Studios, and a relay or an account of Studio's own.
- Reaching a third Studio through a second one. Each connection is made from the Studio that uses it.

## What works today

| Way | What it gives | What is missing |
|---|---|---|
| `ssh -L 7878:127.0.0.1:7878 host`, then `ssh host studio login-url` | everything, previews included | by hand; beside a Studio of one's own it needs another local port, which the login link and the previews don't know |
| The other Studio's own address (`https://studio-host.lan:7881`), paired as a device | follow, chat, approve; with a passkey also push and change settings | its certificate on this computer; a bookmark per Studio; no previews |
| `studio pair <address>`, then `studio -connect <name> tui` or a command | the terminal UI and the computer commands | no web UI, no step-up |

So the parts exist. What is missing is one place that knows all of them, and a way that needs no
set-up in the browser.

## The idea

**Studio connects, not the browser.** The Studio in front of the user (the *near* one) keeps the
connection to each other Studio (a *far* one), and serves that Studio's own web UI at a local
address of its own:

```
browser ── http://studio-nas.localhost:7878 ──► near Studio ── SSH, or TLS as a paired device ──► far Studio
```

1. The far Studio sends its own pages, so its version may differ from the near one's.
2. Each far Studio is an origin of its own. A page of it can't call the near one's API, and the near
   one's login never goes there. Previews already work this way.
3. The browser never holds the far Studio's credential. The near one adds it to each request.
4. The address exists only on loopback. A phone paired with the near Studio doesn't reach the far
   one through it, and neither does an agent's computer: the gateway refuses the host's own
   addresses.

What it does to a request (the Host and Origin it presents, the login it adds) is what
`internal/inner` does for a Studio inside a computer, in the other direction. Three things come on
top:

- **The far address in headers.** An artifact's policy names the address that may frame it, so the
  near Studio puts its own address in the place of the far one's.
- **Requests from other sites.** The local address refuses what `Sec-Fetch-Site` calls cross-site,
  but for opening a page. WebKit on Linux sends the login along from any page on `localhost`.
- **Opening it.** Safari doesn't send a strict login cookie on the way from the near Studio's page
  to the far one's, as they are different sites. The switcher hands over with a one-time ticket, as
  a preview does.

### What the user sees

- **A switcher** at the top of the sidebar: this computer, then the others, each with a dot for
  reachable or not and the number of things that wait there. It leads to the far Studio in the same
  window; the same switcher leads back.
- **Home** gets a section *On other computers*: one line per Studio with what waits, such as "nas: 2
  approvals, 3 teammates working". A line opens that Studio's Home. Answering happens there, where
  the whole card shows.
- **Notifications** of a far Studio come from the near one, with its name, if turned on for it.
- **Settings → Other Studios** lists the connections: add, rename, notifications, disconnect.
- **The terminal** uses the same list: `studio -connect nas` works for a Studio added here.

### Two ways to connect

| | Over SSH | As a paired device |
|---|---|---|
| For | servers and any computer the owner already reaches with SSH | computers without an SSH server, such as most Windows PCs |
| Set-up | the SSH name, such as `nas` | remote access on there, the six words, a code, Allow there: as `studio pair` |
| What it may do | everything: whoever has that user's SSH login already owns that Studio | what a device may: follow, chat, approve, start and stop |
| Pushes, settings, deletes | yes | no: they need a passkey, which belongs to the far Studio's own address |
| Secret values, quitting it | yes, as at the computer itself | never |
| New trust | none | none: it is a device in the far Studio's list, and Revoke there ends it |
| Previews and DevTools | possible (stage 3) | no |

**SSH** runs the system's `ssh` with the user's own config, keys and known hosts, and never asks for
a password: a host that needs one says so. It forwards to the far Studio's loopback port and gets a
login with `studio login-url` there. The far Studio needs no new listener and no change. A host that
doesn't find `studio` is asked at the installer's place, `~/.local/bin/studio`; the connection can
name another path, as a Studio inside a Studio computer needs, where `studio` is the agent's own
command.

**Paired** uses `internal/remoteclient` as it is: the certificate pinned, the cookie in the keychain.

A paired connection that could do everything would need the near Studio to vouch for the user in
place of a passkey. I don't recommend it: a break-in on one computer would then own them all. Over
SSH that is so already, by the owner's own choice.

### What the near Studio asks a far one

For the switcher and Home: one small new endpoint, `GET /api/summary` (read tier), with the counts
and the names of the environments, asked every 10 seconds. An older Studio
without it shows only that it is reachable. Nothing of a far Studio is stored but its name, its
address and the last counts.

## Threats

| Threat | Answer |
|---|---|
| A far Studio is taken over | Its pages run on their own origin, without the near one's login. Its names and counts are shown as text. |
| The near computer is taken over | A paired connection gives what a device may, until revoked there. An SSH connection gives what the SSH key gave before. |
| A web page or a preview calls `studio-nas.localhost` | The address wants a login of its own (as a preview's does), and writes and sockets want its exact Origin. |
| An agent reaches a far Studio through the near one | The address is loopback only. Connections are the host's to make: their routes are local only. |
| A page on another `.localhost` name plants a login cookie for all of them, which Safari allows | It can only lock the user out: Studio refuses two cookies of one name. The near one takes the one it signed and ignores the rest. |
| The wrong computer answers | SSH checks the known host key; a paired one checks the pinned certificate. |

## Stages

1. **Over SSH** (about as large as the terminal's `-connect`): add by SSH name, the local address with
   the three points above, the switcher, reachable or not. Previews and DevTools came
   with stage 3.
2. **Counts, Home and notifications:** `GET /api/summary`, the Home section.
3. **Previews and DevTools over SSH.** Both use names of the far Studio's own. A preview's address names the computer by an ID that is random and so
   unique across Studios. The near Studio can send one it doesn't know to the far Studio that does.
   It works at once when both use port 7878; otherwise the far one has to be told the near one's
   port when it writes addresses.
4. **Paired connections** in the web UI, for computers without SSH.
5. Perhaps later: copying a teammate or a computer from one Studio to another in one step. Today it
   is an export there and an import here.

## As built: stage 1

`internal/connected` keeps the connections and serves the addresses; `internal/webauth/connected.go`
has the login at such an address; the table is `studios`.

- **Adding** (`POST /api/studios`) connects first and keeps the Studio only when that worked. The name
  makes its ID, which its address has: `studio-<id>.localhost`, on Studio's own port. Renaming leaves
  the address alone.
- **ssh** runs twice. One, for as long as the connection is up, forwards a socket in a folder that
  only the user reads (on Windows a free loopback port) to `127.0.0.1:7878` there. The other runs
  `studio login-url`: `studio`, then `~/.local/bin/studio`, or the command given. Both run with
  `BatchMode`, no shared connection (`ControlMaster`), no agent or X11 forwarding, and `--` before
  the name. The user's own forwards for that host stay as they are, also when one is taken.
- **The login there** is kept in memory only. When it ends, a read is sent again with a new one. A
  write isn't sent twice: it fails, and the next one works. Studio logs out there when it stops.
- **Staying connected:** Studio looks every 20 seconds whether the Studio there answers, as ssh stays
  up while it is stopped. It tries again after 5 seconds, then less often, up to every 5 minutes.
  The new login replaces the one of the connection before, so the list there doesn't fill up.
  After a refused key, an unknown host key or a missing `studio` it waits for the user, as each try
  may have the SSH agent ask something. Opening the Studio, or **Try again**, tries at once.
- **The login here** (`studio_connected`) is signed for the address and a login of the near Studio, and
  ends with it, streams and terminals included. It comes with a one-time ticket
  (`POST /api/studios/{id}/open`). A page opened without it goes by way of the near Studio's
  `/studios/<id>`, which connects if needed, and lands on the page that was asked for.
- **What a far page can't do:** log in or out there, or list the near Studio's connections. The near
  Studio answers `/api/auth/*` and `/api/studios` at the far address itself. `/api/auth/status` adds
  `connected: {name, home}`, from which the far page, if it is as new as this, shows whose it is and
  the way back. An older one works too, and the browser's Back leads back.
- **The far Studio's service worker** isn't served, or its pages would open without either Studio.
- **The app** opens a far Studio in the system browser: its window draws its own buttons, which only
  its own Studio's pages may press. That browser gets a login of the near Studio on the way, so the
  way back works there.
- **A Studio inside a Studio computer** can connect to others, but opens them only in a browser on that
  computer: through the outer Studio's preview, the address would lead to the outer one.
- **Routes** are local tier: a paired device sees no other Studios.

## As built: stage 2

- **`GET /api/summary`** has, for each environment, its name, how many requests wait, when the newest
  of them was made, and how many chats work. Requests are counted as Home counts them: suggested
  changes, next steps and what was refused while a teammate worked alone are left out.
- **The near Studio asks every 10 seconds**, in the check that also notices a stopped Studio
  (`internal/connected/summary.go`). It doesn't follow the event stream there: that counts as an open
  page, and a Studio with one keeps asking its computers what they do. The answer is cleaned, kept in
  memory only, and gone with the connection. It comes with `GET /api/studios` as `summary`.
- **Home** has **On other computers** with a line per Studio, and the switcher shows the count. A line
  opens the Home there on which most waits.
- **Notifications** are a switch per Studio in Settings → Other Studios, kept in the browser as the
  other notification settings are, and off at first. A new request is a higher count or a newer one;
  what waits when a page first hears of it isn't news. It says how many wait and, from a Studio new
  enough, the newest in its line.
  The messenger of [Also tell me in](../notifications.md) isn't told: each Studio has its own.

## As built: stage 3

- **The same names, at this Studio's port.** `3000-<computer>.localhost` and
  `devtools-<token>.localhost` of the far Studio are served by the near one
  (`internal/connected/opened.go`). It learns whose they are from the answer as a page of that Studio
  opens one, rather than by asking around, so an address nobody opened leads nowhere. The names are
  kept in memory: after a restart the preview is opened again, which its panel does by itself when it
  next renews the login. A computer of the near Studio's own stays its own, whatever a far one says.
- **The far Studio lets the browser in**, with its ticket and its cookie for that name, as at home. The
  near one adds no login, and passes no session cookie in either direction, no cookie for all of
  `localhost` and nothing that clears them. The connection's end ends them.
- **`Studio-Shown-At`** is a header the near Studio sets on what it passes: the address it shows the
  far one at. The far one then writes that port into addresses of previews and DevTools, and lets
  its page at that address steer the preview in its panel. It can name only a `studio-<id>.localhost`
  address, and never reaches the app in the computer. A far Studio from before it writes its own
  port, which works when both use the same one, but the panel's address bar doesn't follow the page.
- **Apps** with a program are previews, so they work as well.

## As built: part of this Studio's lists

- **`GET /api/summary` also has names:** each environment's teammates with what each does, in a chat or
  in a terminal (which is looked at every 10 s while another Studio asks), its newest
  20 requests, each in the line a [notification elsewhere](../notifications.md) has and with the page
  that answers it, and the 30 threads that changed last, without check-ins and scheduled runs. The
  near Studio cleans them (`Summary.clean`): IDs and pages go into addresses, so others are dropped,
  and texts are one line without characters that aren't seen. They are in memory only.
- **The sidebar** has a group for each Studio, `On nas`: up to six teammates, those who need you or work
  first. **Search** (⌘K) finds the Studios, their teammates and their threads. All open there, in the
  same window.
- **Home** lists up to three requests under each Studio's line. One is answered from here only when its
  line says all there is to know and an action waits now, which the far Studio marks with `once`: a
  held connection to a host and port. **Allow once** and **Deny** decide it there with the lifetime
  `once` (`POST /api/studios/{id}/environments/{env}/approvals/{approval}/answer`), so no rule is ever
  made from here; the near Studio refuses it for any other request. Such a line is never cut short: the
  end of an address says whose it is. The others open there, where the whole card shows. This is Q3, taken up again.
- **In the terminal** `studio -connect nas` takes a Studio added here, by its name, its address's or its
  SSH name (`internal/tui/through.go`). It signs in at this computer's Studio and goes on as a browser
  does, with a one-time ticket, so this Studio has to run, and the session may do everything. A
  pairing of the same name comes first.
- **A far Studio from before it** has the counts alone, and shows as before.

Not there yet, besides the later stage: an MCP server's
sign-in needs a cookie of the far Studio's in the browser, which the near one drops, so it has to be
done on the far computer.

## Checked

[S17](../spikes.md#s17--another-studio-over-ssh-2026-12-22) has the numbers.

- **It works and stays fast.** A key shows after 9 ms on the same machine and 21 ms on a server
  20 ms away, also during an upload. A page takes 1.5 s to open from that server.
- **Browsers.** Chromium, Firefox and Safari keep the logins apart. Safari on macOS 15 opens no
  `*.localhost` name at all, so there it takes macOS 26, or another browser.
- **`studio` over SSH.** Linux doesn't find `~/.local/bin/studio` by name; by its path it runs.
- **The SSH agent.** The service had it on the desktop tried. An agent that a shell starts is still
  missing there: the message and fix that commit signing has apply.

- **OpenSSH.** `TestOpenSSH` runs the connection through the system's own `ssh` and `sshd`.

Still to try: two real computers, and Windows on either side.

## Questions

| # | Question | Recommended |
|---|---|---|
| Q1 | What are the other computers: servers you reach by SSH, or desktops without it? | Answered 2026-12-22: SSH. Paired devices come after it, if at all |
| Q2 | Should a far Studio open in the same window, or as a frame inside the near one? | The same window: the back button, notifications and full height work as usual |
| Q3 | Answer simple approvals on the near Home, without opening the far Studio? | Answered 2026-12-24: only a held connection, for one time. The rest opens there |
| Q4 | Should Lead's day cover the other Studios too? | Later, once the summaries exist |
