# Connected Studios (concept)

Status: a concept, 2026-12-22. Nothing here is built. The way over SSH was tried the same day
([S17](../spikes.md#s17--another-studio-over-ssh-2026-12-22)) and works, also to a Studio inside a
Studio computer. It asks for a decision on the questions at the end. It builds on [remote access](remote-access.md), which is.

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
and the names of the environments, and the event stream to know when to ask again. An older Studio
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
   the three points above, the switcher, reachable or not. Previews and DevTools say they need
   stage 3.
2. **Counts, Home and notifications:** `GET /api/summary`, the Home section.
3. **Previews and DevTools over SSH.** Both use names of the far Studio's own. A preview's address names the computer by an ID that is random and so
   unique across Studios. The near Studio can send one it doesn't know to the far Studio that does.
   It works at once when both use port 7878; otherwise the far one has to be told the near one's
   port when it writes addresses.
4. **Paired connections** in the web UI, for computers without SSH.
5. Perhaps later: copying a teammate or a computer from one Studio to another in one step. Today it
   is an export there and an import here.

## Checked

[S17](../spikes.md#s17--another-studio-over-ssh-2026-12-22) has the numbers.

- **It works and stays fast.** A key shows after 9 ms on the same machine and 21 ms on a server
  20 ms away, also during an upload. A page takes 1.5 s to open from that server.
- **Browsers.** Chromium, Firefox and Safari keep the logins apart. Safari on macOS 15 opens no
  `*.localhost` name at all, so there it takes macOS 26, or another browser.
- **`studio` over SSH.** Linux doesn't find `~/.local/bin/studio` by name; by its path it runs.
- **The SSH agent.** The service had it on the desktop tried. An agent that a shell starts is still
  missing there: the message and fix that commit signing has apply.

Still to try: two real computers, and Windows as the far one.

## Questions

| # | Question | Recommended |
|---|---|---|
| Q1 | What are the other computers: servers you reach by SSH, or desktops without it? | Answered 2026-12-22: SSH. Paired devices come after it, if at all |
| Q2 | Should a far Studio open in the same window, or as a frame inside the near one? | The same window: the back button, notifications and full height work as usual |
| Q3 | Answer simple approvals on the near Home, without opening the far Studio? | Not at first: only the count and the way there |
| Q4 | Should Lead's day cover the other Studios too? | Later, once the summaries exist |
