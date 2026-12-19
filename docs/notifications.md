# Notifications

Studio tells the user that something waits for them in three places: the browser or the Studio
app while Studio's window isn't in front (`web/src/lib/notifications.ts`,
`components/approval-stack.tsx`), a paired phone while a Studio page is open on it
([remote access](design/remote-access.md)), and, if they set it up, a channel of their own
("Also tell me in", below). Settings → Notifications has both: the browser's part is kept by
the browser, the channel by the environment.

## Also tell me in

Studio calls one tool of an MCP server the user picked (a messenger, mail, a webhook: any
[MCP server Studio owns](mcp.md) in the environment) with what needs them in a line and a link
to it. Package `internal/notify`.

The channel only tells. Nothing that comes back from it is read: no reply is parsed, no answer
is taken from it, so anybody who can write into the channel can't approve anything. The user
decides in Studio or on a paired device, where the link leads.

Two things are told nowhere, in no place: a [next step](teammates.md#on-its-own) an agent proposes,
and what was refused while a teammate worked on its own. If the latter is asked again with the user
there, it is told as any request.

### Settings

Per environment, in the `settings` table under `notify.elsewhere.<env>`
(`notify.Settings`):

| Field | |
|---|---|
| `mcpId`, `tool` | the server and its tool; without them Studio tells nobody elsewhere |
| `arguments` | the tool's arguments as a template: a JSON object whose strings may say `{text}` and `{link}`; everything else goes as written, such as the chat to send to. `{text}` must appear somewhere |
| `what` | `needs` (requests that wait for the user's answer, the default), `proposals` (also the changes agents propose, [proposals](approvals.md#proposals)), `finished` (also a chat's turn that ended with its answer) |

The page builds the template with the tool's own form (`SchemaForm`, as the review card and
**Try** do, `components/settings/notify-elsewhere.tsx`): picking a tool fills its required
fields and puts `{text}` with `Open: {link}` under it in the field that reads as the message's
(`message`, `text`, `body`, `content`), or the first text field. Saving checks that the server
and tool are the environment's (404) and that the arguments are an object that says `{text}`
(422).

The settings aren't in the [environment file](export-import.md): it carries no MCP servers, so
a server ID would mean nothing in another Studio.

### The message

`{text}` is one line, `{link}` a URL; with the default template the message reads:

```
Iris (web-app) wants to push 3 commits to main on github/acme/web: “Fix coupon rounding”.
Open: https://studio.example:7881/e/<env>/git/reviews/<id>
```

The line is the summary the TUI's lists show for the approval (`api.ApprovalSummary`, shared
with `internal/tui`), led by who asked: the teammate with its computer in brackets, or the
computer (`api.NotifyLine`). A summary that starts with a verb ("Push", "Call", a browser
action) reads on after "wants to"; a network request is "wants to reach <host>"; a push adds its
newest commit's subject. It never carries a tool call's arguments, a diff, or a secret's value.
A finished turn reads `Iris (web-app) finished: “<chat title>”.` (`notify.FinishedLine`);
heartbeat check-ins aren't told; the user's own turns in a task's or the check-in thread are
([teammates](teammates.md#the-tasks-thread)).

The link starts with remote access's address while it is on, so it opens on the paired phone,
and with Studio's own address on this machine otherwise. It leads to a push's review page, a
Lead plan's page, a chat's thread, or the environment's Home, where every request waits.

### When it is sent

`notify.Service.Run` follows the `approvals` topic: on each change it lists the environment's
pending approvals and tells each one it hasn't told yet. Approvals that waited when Studio
started, or when the settings were last saved, aren't news. A repeated request raises the same
approval's attempts and isn't told again. Finished turns come from the chat service's
`OnTurnEnd` (a turn that ended with `end_turn`).

- **Batching.** An item waits 3 seconds for more; whatever came by then goes as one message:
  the first item's line and "2 more requests wait." (or "… more things to see." when finished
  work is among them), with Home's link.
- **Limit.** At most 6 messages a minute per environment, a test included. More wait for room
  and go together; the settings row says how many wait.
- **Failures.** A failed message is logged as a warning and tried once more after a minute, if
  the limit has room; then it is dropped, and the next message says what waits. The row shows
  "Last sent 14:02 · failed: <why>" (`notify.Status`, kept under
  `notify.elsewhere-status.<env>` across restarts). Each send or failure publishes on the
  `notify` topic.

### The call

It is Studio's own call, made the way the user's **Try** is (`mcp.Service.Notify`, beside
`TryTool`): no review, no computer's limits, whatever the tool's policy, as the user picked the
tool for it. A package server runs it in the user's own process (`mcp.UserComputer`). It is
logged in the server's call log with `decidedBy` `notify`, shown under Calls as "Studio
notifications", and counts toward the server's failed calls as any call does. A server that is
off or installing fails the message with words for the settings row.

### API

| Route | Tier | |
|---|---|---|
| `GET /api/environments/{env}/notifications/elsewhere` | read | the settings and the last message's status |
| `PUT /api/environments/{env}/notifications/elsewhere` | step-up | keeps the settings; without `mcpId` and `tool` it tells nobody elsewhere |
| `POST /api/environments/{env}/notifications/elsewhere/test` | step-up | sends a test line and Home's link with the settings in the body, kept or not; a call the server refused is 200 with `ok` false and `error`; past the limit 429 |

The setting and the test are step-up, as the MCP server's own settings and **Try** are: they
make Studio call a tool.

## Tests

`internal/notify` (template filling, batching, the limit, the retry, the test, finished work),
`internal/api/notify_test.go` (the line, the routes against a fake MCP server, the call log),
and `web/e2e/notify-elsewhere.spec.ts`, which picks the fake chat server's `send_message`,
sends a test and a held connection's line, and reads what the server got
(`GET /api/e2e/mcp/chat/calls`).
