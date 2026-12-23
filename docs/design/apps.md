# Apps teammates keep (design, as built)

An app is a small tool a teammate writes for the user and keeps up to date: a page of prices, a
form that files receipts, a board of what is left to do. The user opens it from Studio's Apps page
or from the teammate's Home. A new app, or a change of what an app is, asks the user first; its
code, its page and its program are the teammate's to improve at any time.

## Two kinds

| | A page | A program |
|---|---|---|
| What it is | an artifact of the teammate's Studio repository, as main has it | a job of the teammate's computer that serves a port |
| Where it runs | Studio serves the file; no computer | the teammate's work computer |
| Network | none (the artifacts' sandbox and policy) | the computer's rules |
| Keeps data | no: its data is a file beside it, which the teammate pushes | in the computer's files |
| On a paired device | yes, through the artifact's address | once the user [says so](#on-paired-devices), per app |

A page is the better choice for anything the teammate can compute ahead: it opens at once, with
the computer off.

## The files

```
apps/<name>/app.yaml      gated    title, icon, and page or serve
jobs/<name>.yaml          free     command, dir, port, restart, max-retries
```

```yaml
# apps/price-watch/app.yaml
title: Price watch
icon: chart
serve:
  job: price-watch       # jobs/price-watch.yaml
  computer: iris-1       # absent: the teammate's latest
  start: on-open         # or keep
  idle-stop: 30m         # on-open; 1m to 24h
```

```yaml
# jobs/price-watch.yaml
command: python3 serve.py
dir: ~/studio/projects/price-watch
port: 8000
restart: on-failure
max-retries: 5
```

The module `apps` (`internal/studiorepo/apps.go`, [Modules](studio-repository.md#modules)) reads
them once the teammate's settings live in its repository:

- **The check** is strict: unknown keys are refused; a title has at most 60 printable characters,
  without the ones that turn text around; an icon is one of `agentproto.AppIcons`; a page is a file
  of `projects/` or `one-time/` in the pushed tree and of a kind Studio shows; a job has a command
  and a port; a teammate keeps at most 8 apps. A push that removes a page or a job an app still
  uses is refused.
- **`app.yaml` is gated** (operation `app.publish`), so it changes on main only by merging a
  `propose/` branch. The card shows the app, not its YAML (renderer `app`).
- **On landing**, `configrepo` makes the rows of the table `apps` (migration 127) what the files
  say. The app runs in the computer it was proposed from, unless it names another of the
  teammate's.

A teammate whose settings are in the database has no such files. `studio app propose` raises an
`app.publish` card instead, and the row is the app. Moving the settings into the repository writes
the files from the rows. The command is the same in both: where the settings live in the
repository it pushes the branch for the agent.

What needs no answer: a new `command`, `dir`, `port`, `restart` or `max-retries`, as the program
is the teammate's code anyway, and it could change what the command runs without touching the file.
The card says so. What asks: title, icon, the page, the kind, the computer and when it runs.

A card proposes against the app as it was. One that changed since can't be applied; the teammate
is asked to propose it again.

## Running one

`internal/apps/run.go` starts and stops; the program itself is a job
([jobs](../agent-cli.md#jobs)), so its output, its restarts and its end are a job's.

- **Opening** it starts the computer if that is off, then the job, then waits up to a minute for
  the port. The page says **Starting…** meanwhile. What fails on the way is kept as the app's
  reason and shown, with **Restart** and **Logs**; opening a failed app doesn't start it again, so
  a program that can't start isn't started over and over.
- **`on-open`** stops the program once nobody used its port for `idle-stop`. A use is a request or
  a WebSocket on its preview address, or the app showing in Studio. Only the program stops, never
  the computer, which the teammate may work in. The idle time starts over when Studio does.
- **`keep`** starts the program with its computer and lets it run for as long as that does. It does
  not keep the computer on: a computer the user stops, or that the machine's sleep ends, takes the
  app along until it starts again. Studio says so where it says when an app runs.
- **Failures** go to the chat the app was proposed in, as any job's: once, after the last restart.
- A program changed while it runs is started again the new way. One the user or the teammate
  stopped stays stopped until it is opened.

The states are `ready` (a page), `asleep`, `starting`, `running` and `failed`. They are computed
from the newest job of the app's name in its computer, so a program the teammate started by hand
under that name counts as the app's.

There is no `with-computer` next to `on-open` and `keep`: without Studio keeping a computer on, it
would be the same as `keep`.

## The frame

`/e/<env>/apps/<id>` shows the app under a bar of Studio's own with the title and **App by
<teammate>**, so a page that looks like Studio, or like another teammate's app, stands under the
name of who wrote it.

- A page is in the artifacts' frame: an opaque origin, `allow-scripts` only, no network, links out
  that ask first ([Artifacts](studio-repository.md#artifacts)).
- A program is in the previews' frame, on `<port>-<computer>.localhost`: an origin of its own, with
  the previews' sign-in. Studio's API refuses that origin, as it does every preview's.

A preview address opened in a tab of its own starts the app that belongs to it: the tab gets a
page that says Starting… and loads again until the port answers.

## On paired devices

A page works on a paired device as it does on the computer: its artifact address is of the
`read` tier.

A program needs the switch **Also on paired devices**, in the app's options on the computer
running Studio. It is off for every app. No file, proposal or agent sets it, and it is the host's
alone (`setAppDevices` is `local`). An app that is removed and added again, or turned into a page,
has it off again.

The app's page is written by an agent and counts as hostile. It must not reach Studio's API or
cookies, or another app. [Spike S16](../spikes.md#s16--app-previews-on-a-paired-phone-2026-12-07)
tested what keeps a page apart in a phone's browser; this is its second candidate
(`internal/remote/apps.go`):

- **An origin of its own.** Each app has a TLS port on every address the listener binds, from 7900
  to 7999 (`-addr`'s port + 22 on). An app keeps its port for good, and no other app ever gets it
  (table `app_ports`, migration 128): a page of the old app still open in a tab would be of the new
  one's origin. When all hundred were used, the switch says so.
- **Studio by name only.** A browser counts the ports of one host as one site and sends its cookies
  to all of them. So while an app is open to devices, the listener answers as Studio by its names
  only, and the address, another site, is the apps'. By the address it says where Studio is (421).
  Without a name to answer by, the switch is refused, and if the name is lost later the apps close.
- **The way in.** On the device, **Open** asks `openAppOnDevice` for a ticket: 256 bits, one use, a
  minute, for this device and this app. A new tab goes to `/__studio/app-login` with it, gets a
  `__Host-` cookie (HttpOnly, Secure, SameSite=Strict, named by the port, 8 hours) and goes on by a
  meta refresh, as a Strict cookie isn't sent on a redirect that another site began.
- **The gate**, before anything reaches the program: the exact Host; `Sec-Fetch-Site` must be
  `same-origin` or `none`, so other apps (`same-site`), other sites and browsers that don't say get
  403; upgrades and unsafe methods need the app's own Origin; service workers are refused; the
  session's device is checked on every request. A revoke, the switch and the session's end close
  what is open, WebSockets too. Streams count toward the device's 32.
- **No cookie crosses.** Nothing in the browser's `Cookie` header reaches the program. The cookies it
  sets stay in Studio, in a jar for this device and app of at most 100, and go back to it on the
  next request. A script empties `document.cookie`, so an app can't leave one where another reads it.
- **Its headers.** Studio sets `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy`,
  `Origin-Agent-Cluster`, `X-Frame-Options`, `frame-ancestors 'self'` and `no-store`, and drops
  `Clear-Site-Data`, `Alt-Svc`, `Strict-Transport-Security`, `Service-Worker-Allowed`, reporting,
  CORS grants and interim (1xx) answers.
- **The program** sees `localhost:<port>` as Host and Origin, and nothing of the device. Redirects to
  that address lead back to the app's.

What it doesn't keep apart: other web services of this computer, such as a home automation server
at `http://192.168.178.20:8123`, are on the same address, so a script that gets around the one
above can read cookies they set for scripts, and remove cookies at that address. Their HttpOnly
cookies it can't read. The switch's dialog says so. Apps that need `document.cookie` or a service
worker don't work on devices; local storage does.

The apps' own certificate is the listener's, for the address, signed by Studio's CA. A device that
opens Studio by a name of the owner's own certificate still needs the CA for apps.

### Previews

A paired device opens any port of a computer the same way (`internal/remote/previews.go`): on a TLS
port of its own, past the same gate, with a ticket, a session and a cookie jar. What differs:

- **One switch for all of them**, **Open previews on your devices** in Settings → Remote access
  (`setRemotePreviews`, `local`), off until the user turns it on. Studio answers by its names only for
  as long as it is on, also while no preview is open, so that the address doesn't change hands with
  each. Off closes what devices have open.
- **Its port** opens when a device asks for the preview (`openPreviewOnDevice`, `steer`) and closes
  once the last sign-in there is over, after 8 hours. After a restart of Studio, the device opens it
  from Studio again.
- **200 ports**, from 17900 on (`-addr`'s port + 10022). A computer's port keeps its own (table
  `device_previews`, migration 137), so the page keeps its storage. A preview that wasn't opened for
  30 days can lose its port to another, whose first visit on a device then sends `Clear-Site-Data:
  "storage"`. It never sends `"cookies"`, which would clear those of every port.
- **It opens in a tab**, never in Studio's page: its cookie is Strict and it can't be framed.
- **Not as on the computer:** a script that calls another port of the computer by `localhost` reaches
  the phone itself, a redirect to another port isn't followed to that one's preview, and scripts see
  no cookies and get no service worker.

There is no name per app (`prices.apps.example.home`): each would need a DNS server of the user's
with a wildcard, and flat names in one domain are one site again.

## The API

| Operation | Tier | |
|---|---|---|
| `listApps`, `getApp` | read | with the state, the reason and the last job |
| `openApp`, `stopApp`, `restartApp` | steer | open answers at once; an `apps` event says what became of it |
| `openAppOnDevice` | steer | a paired device's ticket into an app it may open |
| `openPreviewOnDevice` | steer | a paired device's ticket into the [preview](#previews) of a computer's port |
| `setAppDevices` | local | [on paired devices](#on-paired-devices) |
| `removeApp` | step-up | a commit of the user's where the files are in the repository |

Adding one is an approval of the kind `app.publish`, or a `studio.proposal`; a device answers both
after a passkey check. The limits (apps per teammate, sizes, proposals per hour) are the host's.
