# The Studio repository (design)

Status: decided 2026-12-12; phases 0 to 4 built behind per-teammate switches, phase 5 behind a
per-environment switch, on by default (docs/git-review.md, "Git by default"; section "As built"). Builds on the [git remote](../git-review.md) and finishes stage 5 of
[gates and grants](gates-and-grants.md).

A teammate's durable state becomes a git repository it works in with the tools it already knows:
`echo … >> memory/deploys.md && git commit -am … && git push`. Memory, notes, schedules, the tools
it is given, its own projects and one-off reports are files. Whoever changes something is a
committer. Nothing is force-pushed. What needs the user's word arrives as a pull request. A
checker on the host answers every push before the branch moves, and prints its errors as the
push's answer.

## Topology

- One repository **per teammate**: its home (memory, notes, tasks, schedules, projects, reports)
  and copies of what the environment gives it. It never holds another teammate's files, which
  keeps a teammate's scope private ([memory](../memory.md)).
- One **environment repository** for the user (phase 5): the manifest proper. Environment files a
  teammate may read are copied verbatim into its repository by the committer `Studio`, in a
  commit that names the environment commit they came from. A merged proposal against a copy is
  applied to the environment repository and comes back as the copy.
- **Lead** has no computer: its repository is committed by Studio only, with `orders/<name>.md`
  (gated) and `plans/<id>.md` (a plan's approval is a pull request).
- Several computers of one teammate clone the same repository and meet in `main`.

Bare repositories live in Studio's data directory, `<data>/studio-repos/<environment>/<teammate>.git`,
and are served at the existing remote as `https://git.studio.internal/studio/teammate.git`: the
sandbox names no teammate, Studio knows it from the channel (an `Authorization` header is never
read). The forge name `studio` is reserved: a new forge can't take it, and one named so
before is shadowed only for teammates whose switch is on.

## Layout

A teammate's repository, cloned at `~/studio`:

```
README.md                          generated
soul.md                            gated      (today's instructions)
teammate.yaml                      gated      models, security level, browser switches, memory, git identity, computer defaults
memory/<slug>.md                   free       a page: front matter, what holds now, dated entries
memory/inbox.md                    free       facts no page holds yet
memory/shared/…                    generated  copy of shared memory; a change is a proposal
tasks/<name>/task.md               free       front matter (status, model, thread) + the brief; a task the user made: title and brief gated
tasks/<name>/schedule              gated      one cron line (+ an options line: until= runs= jitter= thread=)
tasks/<name>/notes/<date>.md       free       a run's notes
tasks/check-ins/schedule           gated      check-ins as a routine
tools/mcp/<server>.yaml            comments   generated tool blocks, gated policy and note keys, attributed comments
apps/<name>/app.yaml               gated      an app the teammate keeps: a page, or a port of its computer ([apps.md](apps.md))
jobs/<name>.yaml                   free       an app's program (command, dir, port, restart, max-retries)
activity/<yyyy-mm>.csv             generated  one row per decision, committed daily
network/rules.yaml                 gated
browser/sites/<domain>.md          free
projects/<name>/…                  free       long-lived work, code allowed
one-time/<date>/…                  free       one-off reports, such as an HTML visualisation
live/                              ignored    open approvals, ~/forge, index.md; in the checkout, never in history
.studio/                           generated  schema versions, link-check state
```

`live/` is for what changes from outside and often: it is in the checkout, so `grep` and relative
links reach it, but in `.gitignore`. A path that matches no line above is refused
(`error[layout]`), with the places where anything goes: `projects/` and `one-time/`.

Layout 8 took out `reminders/`, `watches/`, `secrets.md`, `chats/` and `tools/shell/`: they were
planned here and listed in the README, and Studio never read or wrote them. A push of a reminder
or a watch is refused with the command that sets one.

## Classes

- **free**: the teammate commits and pushes to `main`; the checker runs.
- **gated**: on `main` only through a merged proposal. A push to `main` that touches one is
  refused with the way to propose it: for a teammate whose settings live in the repository a
  branch `propose/<name>` (phase 3), for the others today's command (`studio soul propose`,
  `studio task schedule`, `studio suggest`); other branches take it.
- **generated**: only Studio commits it: every `README.md`, `.studio/`, `.gitignore`, the tool
  docs and definitions, the copies from the environment, the daily logs.
- **comments** (`tools/mcp/*.yaml`): old and new are parsed with yaml.v3's node API, comments
  dropped, and the rest must be equal. A comment the teammate adds carries its author and date:
  `# note (Iris, 2026-12-12): always create tickets in English`. Comments stay private to the
  teammate's repository: they are never copied to the environment or to another teammate. The
  user's `note:` key stays gated and is what Studio adds to the tool's description.
- **read-only sections** in a free file: `<!-- studio:begin generated -->` … `<!-- studio:end -->`
  in markdown, `# studio:begin generated` … `# studio:end` in YAML and schedule files. The bytes
  between the markers must stay what Studio last wrote, and only Studio adds a section.

Generated and comments rules, sections, sizes and secrets hold on every branch; gated files only
on `main`.

### The user's tasks

A task.md is free, but for a task the user made (`created_by` user) its **title and brief** are
the user's, as the user wrote them: a teammate whose settings live in the repository changes
them on `main` only through a merged proposal, so that a task it runs unattended on a schedule
does what the user asked. A push to `main` that changes either is refused (`error[gated]`) with
the way to propose it; its status and due, and the whole of the teammate's own tasks, stay free.
The checker knows which folders those are from Studio (`Facts.UserTasks`), and `Proposable`
counts such a task.md as a file a proposal changes, so its card shows it, with its diff, and
`ProposalPayload.UserTasks` names it.

**Always approve** (`teammates.always_approve_tasks`, teammate.yaml's `tasks: always-approve:`,
off by default) lets such pushes land at once. teammate.yaml is gated, so only the user turns it
on: in the teammate's settings under Tasks, or with **Always approve** on such a proposal's card,
which merges it and turns the setting on (option `alwaysApproveTasks`). Every change it lets
through is still recorded: Studio raises a `studio.proposal` card already approved, with
`decided: always`, the push's commit as its head and main before it as its base, so the card
shows the diff, Activity lists it as "Always approved", and the activity log commits it as it
does the user's answers.

## Committers

| Committer | Writes | Trailers |
|---|---|---|
| the teammate, with its own git identity | everything free, proposals | `Chat: <id>` from the clone's `prepare-commit-msg` hook |
| `Studio Memory` | automatic memory: one commit per extraction run and per dream, never per fact | `Session:`, `Source: inferred` or `consolidation` |
| the user (the host's git identity) | edits in the UI, merges of proposals, lasting answers to gates | `Approval: <id>` |
| `Studio` | generated files, copies from the environment, stale-link marks, the daily commits, migrations | `From: <environment commit>` |

Provenance becomes `git blame`. Every ref is fast-forward only and deletes are refused, so a
teammate's history is never rewritten from a computer. The one rewrite is the owner's purge of a
leaked secret, from Settings.

## The checker

Runs in the receive handler before the ref moves. The push's objects are received into a
quarantine beside the bare repository and move into it only when a ref is accepted, so a refused
push leaves nothing behind. Class rules, sizes and secrets look at every new commit against
its first parent (a merge commit only at what differs from all its parents) and at the push's
net change, from the branch's old tip to the new one (or to the tree a server-side merge
leaves): a merge's second parent can be any old commit, so what a merge commit's own changes
hide still answers to the rules. Links look at the pushed tip. The answer is on the side band:

```
remote: Sandbox Studio: push refused, 3 problems
remote: tasks/morning-brief/schedule:1: error[cron]: 6 fields; a schedule has 5 (minute hour day month weekday)
remote: memory/README.md: error[generated]: Studio writes this file. Put your text in memory/<page>.md.
remote: tasks/brief/notes/2026-12-11.md:14: error[link]: ../../../memory/deploy.md does not exist; did you mean deploys.md?
remote: Fix these and push again. `studio lint` runs the same checks before you commit.
```

Each problem has a code:

| Code | What | Phase |
|---|---|---|
| `layout` | the path matches no file type | 0 |
| `generated` | a file only Studio writes | 0 |
| `gated` | a gated file on `main` | 0 |
| `comments` | more than comments changed in a comments file, or a comment without `(author, date)` | 0 |
| `section` | a read-only section changed, or added | 0 |
| `size` | a file over 5 MiB (the push stays at most 100 MiB) | 0 |
| `secret` | credential-shaped text (`memory.CredentialLike`, private key blocks) | 0 |
| `link` | a relative link in a changed markdown, HTML or SVG file that doesn't resolve (in a page its `href`, `src`, `poster` and `data` too, and `/_studio/` names); a removed file still linked to | 0 |
| `cron`, `front-matter`, `yaml`, `page` | per type: cron syntax, task and page front matter, YAML against its schema, page sizes | 1–3 |
| `task` | a task folder's files: a schedule without its task.md, a removed task.md, a model not offered | 3 |
| `author` | a commit not authored by the pushing teammate's identity | 1 |

`git push -o skip=<code>` is allowed for `link` and `size` (logged, shown in the file's
history), never for `generated`, `gated`, `secret` or `author`. A deliberately removed page is
pushed with `-o mark-stale`: Studio marks each referrer in place instead of refusing,
`[deploys](deploys.md "stale since 3f2a9c1: page removed")`. Budget: 300 ms for a usual push.

### `studio lint`

The same checks before a commit. The guest sends what changed (paths, and the new contents of the
files that fit in one call) and the base commit to the host over the call channel
(`studio_lint`); the host checks them against its own copy of the base and answers with the same
lines. Without arguments it checks the working tree, untracked files included, against
`origin/main`; with `--pre-push` it reads git's pre-push lines and checks what each ref would
send. The clone's `pre-push` hook is that one call, so it never changes with a guest's version.

## Versions and migration

Only the **host's** Studio checks, generates and migrates formats. A computer's clone is plain
git; an old guest's `studio lint` sends the diff and prints today's rules. Formats carry a version
in `.studio/schema.yaml`. A release that changes a format commits the migration (rewritten files,
regenerated READMEs and tool docs) as `Studio`, with the release's changelog lines for those
formats as the message, so `git log -p -- '*README.md'` shows what changed and when. A push from
an old clone with old-format files is migrated on receive where that is mechanical, and otherwise
refused naming the migration.

## The clone

When a computer of a teammate with the switch on starts, or the switch is turned on while it
runs, Studio runs `git clone -c pull.rebase=true -c rebase.autoStash=true -- <remote> studio` in
the home through the guest's run stream (as the clone into the workspace does) and writes two
hooks: `studio/.git/hooks/pre-push`, `exec studio lint --pre-push "$@"`, and
`prepare-commit-msg`, which adds `Chat: $STUDIO_CHAT` as a trailer when a chat's agent commits.
A computer that has `~/studio` already keeps it. The hooks go only to a guest of Studio's own
version, which has `studio lint` and sets `STUDIO_CHAT`.

The agent's hooks keep the clone: at session start a clean clone on `main` is fast-forwarded to
`origin/main`, and one with changes is left alone while the agent is told what waits; at the end
of each turn what the turn left uncommitted or unpushed goes to `wip/<chat>` (never `main`).

## Phases

| Phase | What | Needs |
|---|---|---|
| 0 | The spike: the `studio` forge kind (a bare repository per teammate, received without staging, checked in the handler), the clone at `~/studio`, classes and the checks above with `remote:` answers, `studio lint`, the switch. Measure push latency and how the harnesses cope with a refused push. | nothing |
| 1 | The scratch area and notes: `one-time/`, `projects/`, `tasks/<name>/notes/`, READMEs per directory, stale-link marks, server-side merge of non-overlapping pushes, `wip/` rescue, the Files view and report viewer, the `author` check. Additive: nothing migrates. | 0 |
| 2 | Memory in the repository: pages and inbox as files, the committers, the indexer (FTS, embeddings, links rebuilt per changed file), the memory tools as wrappers for a release, automatic memory and the dream as committers, migration checked with the retrieval eval, `~/memory` retired. Kinds, validity and source as front matter and inline marks, checked with a CommonMark parser. | 1 |
| 3 | Proposals as pull requests: gated files, `propose/*` branches, a renderer per file type with the diff as fallback, `studio suggest` and friends as wrappers, cron evaluation. The module interface is written here: a module declares its file types (match, class, check, renderer, what to do when a change lands, README part). | 2 |
| 4 | `live/approvals`, the activity CSV, lasting answers to gates as commits by the user. | 3 |
| 5 | The environment repository: the whole manifest as files, plan and apply by push, copies into the teammates' repositories with their source commit. | 3 |

Per teammate one switch (`studioRepo` today; `storage: database | repository` from phase 2),
off for existing teammates until their import is checked. The old rows stay untouched for one
release as the way back.

## What stays in SQLite

| Stays | Why |
|---|---|
| Secrets, provider keys, forge tokens, the CA | sealed; never in a repository |
| Runtime state: sandboxes, VMs, leases, chats and items, turns, sessions, job and watch state, pending holds, timed and session grants | changes by the second, or isn't configuration |
| Telemetry: connections, MCP calls, usage, session spans | high volume, queried by time |
| Indexes derived from the repository: FTS, embeddings, links and backlinks, next runs | rebuilt from the files, never edited |
| Memory statistics files can't carry: support and recall counts, the judge's cached verdicts | ranking only; lost on a rebuild without harm |
| Remote access, passkeys, web sessions | not the environment's configuration |

Gates stay the decision API: a held connection or MCP call can't wait for a pull request. What
changes is that an answer that leaves a lasting grant is written as a commit by the user.

## As built

Phases 0 to 2, behind the switches. Memory reads the files for a teammate whose memory moved
(phase 2); tasks and schedules still live in the database.

### Phase 0

- `teammates.studio_repo` (migration 104), `PUT …/teammates/{id}/repository` (step-up, like the
  teammate's other settings), a switch under the teammate's Knowledge settings.
- `internal/studiorepo`: the layout and classes, the checks, the generated files and `Init`
  (the first commit, as `Studio`).
- `internal/gitreview/studio.go`: the forge kind's fetch (the host's `git upload-pack`, as for
  local forges), its receive, the clone into a computer, and the `studio_lint` call.
- `internal/agentcall/lint.go`: `studio lint` and `--pre-push`, listed in `studio --help`.

Measured (2026-12-12, `TestPushLatency`, `BenchmarkPushCheck`, and the handler's log in
`TestStudioRepositoryPush`): reading and checking a usual push (4 commits, 7 pages) on a
repository with 2000 earlier commits and 300 linked pages takes 5 to 7 ms; on disk through the
handler, 3 to 5 ms per push, against 40 ms for the whole `git push`. The commit walk reads only
the commits near the tips, so it doesn't grow with the history.

### Phase 1

**Layout 2** (`.studio/schema.yaml`): `tasks/<name>/notes/<date>.md`, `projects/<name>/…` and
`one-time/<date>/…`, where `<date>` is a real day (yyyy-mm-dd) and `<name>` a name of letters,
digits, dots, dashes and underscores. A path that misses says where it would go
(`a one-off result goes in a folder per day: one-time/<yyyy-mm-dd>/report.md`). The root README
lists the layout, the pushing rules and the checks; `memory/`, `tasks/`, `projects/` and
`one-time/` have a README each with an example. Every request that opens a repository runs
`studiorepo.Upgrade`: when the files Studio writes differ from main's, Studio commits the new
ones, with the layout's changelog as the message (`Studio repository layout 2`), so older
repositories move to layout 2 the first time they are used.

**Receive** (`internal/gitreview/studio_push.go`):

- *Quarantine*: objects land in `<repo>.git/quarantine-<random>/`; checks and merges read it
  layered over the repository. When a ref is accepted the loose objects and packs move in (each
  `.idx` before its `.pack`); a refused push removes the directory. Leftovers older than an hour
  go when the repository is next opened. Chosen over a `git gc` schedule: nothing accumulates,
  and there is no gc to run or to race with a push.
- *Hidden branches*: the receive advertisement lists no branch, only their tips as `.have`
  lines (git's `receive.hideRefs`). git then sends every push, also one behind its branch, and
  Studio merges or refuses it with its own answer instead of git's "fetch first". The costs:
  git prints `* [new branch]` for every push, a push by hash names the branch in full
  (`git push origin <commit>:refs/heads/main`), and a client-side delete fails with "remote ref
  does not exist" before Studio sees it (deletes were refused anyway). The root README says so.
- *Server-side merge*, on every branch: a push whose branch moved since it was based merges when
  the files each side changed since their merge base don't overlap. Identical changes on both
  sides are not an overlap; a file one side changes into a folder the other writes in is. The
  merge commit is Studio's, parents the branch's tip then the push, message `Merge <teammate>'s
  push into main` with the commits it brought. The answer says so: "main had 1 newer commit by
  Studio; Studio merged your push with them. git pull to get them." An overlap is refused naming
  the files and who changed them, with `git pull --rebase`. No merge base, or several, is
  refused the same way. A push main already contains is accepted without moving anything ("main
  has these commits already").
- *Push options*: `-o mark-stale` turns "links to a file this push removes" into a warning, and
  Studio commits the marks on top of the push as `Studio`:
  `[deploys](deploys.md "stale since 3f2a9c1: page removed")` (`file removed` outside
  `memory/`), the commit the one that removed it, an existing title replaced. A push that adds a
  file takes the marks off links whose file is back, also without the option. `-o skip=link`
  and `-o skip=size` turn those errors into warnings ending "(pushed past it with
  -o skip=link)"; the push is logged and a git note in `refs/notes/studio` on its tip names what
  was skipped, which the history shows. Any other skip, or an unknown option, refuses the whole
  push, naming the options there are. At most 16 options.
- *Author*: every new commit's author email must be the teammate's git email, compared without
  case, or the host's when the teammate commits as the host. A teammate without a git email
  isn't checked. The message gives both commands that mend it (`--amend --reset-author` for the
  last commit, `rebase -r --exec` for all). `studio lint` can't check it: it sends files, not
  commits.
- *Secrets*: every byte a push brings is scanned, text or not: a file with a NUL byte or that
  isn't UTF-8 as it is, one too large to read whole (over 5 MiB, pushed with `-o skip=size`)
  a megabyte at a time with an overlap. A file that can't be read for the scan is refused.
  `skip=size` skips no scan.
- *Marks*: `-o mark-stale` and the unmarking rewrite only the teammate's free files. A link to a
  removed file from a gated, generated or comments file, such as `soul.md`, stays an error
  ("Studio marks links only in your own files"), which `-o skip=link` lets past unmarked.
- *All or nothing*: when one branch of a push is refused, none moves ("main not updated: a push
  is all or nothing, and another branch of it was refused") and none of its objects stays.
- *Portable names*: a path a clone on Windows couldn't check out is a `layout` error: a part
  named as a device (CON, PRN, AUX, NUL, COM0–9, LPT0–9, with any extension), one ending in a
  dot or a space, or one with `<>:"\|?*` or a control character. Removing one is fine.
- *Branch names* are lower case (`[a-z0-9][a-z0-9._-]*`, separated by `/`): on a disk that
  ignores case `refs/heads/Main` would be `main`'s file. A new branch named like an existing one
  in another case, or in a folder another branch has in another case (`wip/y` beside `Wip/x`),
  is refused too.
- *Refs* are written as git writes them: under `<ref>.lock`, whole, then renamed into place, so
  a fetch at the same time never sees one empty; a ref that exists where the push saw none is
  refused rather than overwritten.
- The commit walk paints what the old tips reach a little past the point where it could stop
  (to an hour older than the oldest commit taken as new), so commits of one second, or behind a
  skewed clock, aren't taken as new.

**Clone and hooks** (`internal/agentcall/studiohook.go`, `internal/gitreview/studio.go`):

- `STUDIO_CHAT` is in a chat agent's environment beside the git header; the clone's
  `prepare-commit-msg` hook adds `Chat: <id>` with `git interpret-trailers --if-exists
  addIfDifferent`, so `-m` commits get it too (a commit template would miss those) and an amend
  doesn't repeat it.
- Session start: in parallel with Studio's answer, a clean clone on `main` fetches and
  fast-forwards; changes, unpushed commits or a diverged main become a line of the agent's
  context. A clone on another branch is left alone.
- End of turn: when `~/studio` has changes or commits no `origin/*` has, the stop hook writes
  the working tree (untracked files too, ignored ones not) through an index of its own, commits
  it as the teammate with parents `HEAD` and the branch's last rescue, and pushes it to
  `wip/<chat>` with `--no-verify` (`wip/session-<id>` for a session started by hand). The
  clone's index, working tree and HEAD are untouched, a second rescue of the same state pushes
  nothing, and a branch moved elsewhere is fetched and pushed on once more. The checks run on
  wip branches as on any other (gated files aside); a rescue they refuse stays in the clone.
  Quick git commands have 3 seconds each; `add`, `fetch` and `push` have what is left of the
  stop hook's 12 seconds (the harnesses allow 15). A rescue that fails, or doesn't finish,
  leaves a note in the clone's git folder that the next session start tells the agent, once.
- Removing a teammate removes its repository; removing an environment removes all of them.
  Every request closes the repository's storage when done, and object sizes are read without
  go-git's `EncodedObjectSize`, which leaves a loose object's file open until the garbage
  collector runs: on Windows an open file keeps the folder from being removed. A removal there
  tries again for a few seconds, for an upload-pack still running.

**Files view** (`internal/api/studio_repo.go`, `web/src/components/teammate/repository.tsx`):
`GET …/teammates/{id}/repository` (tree and branches, `?ref=` a branch or a full commit),
`…/repository/file`, `…/repository/log` (a path's or the branch's history, 50 at a time, each
commit marked as the teammate's, Studio's, the user's or another's, with its `Chat:` trailer and
note), and `…/repository/raw` (pictures inline, everything else as an attachment, under
`default-src 'none'`). All are Read-tier. The teammate's profile has a Studio repository sheet
(`?profile=repository&open=<path>`), opened from the settings row: the tree, a branch picker
for `wip/` branches with the chat they came from, a file rendered (markdown) or highlighted, its
source and history. A report's relative links open the files they name, a stale-marked one
shows its title, and one whose file is gone is struck through; relative pictures show from the
raw endpoint. Pages, SVG, tables and JSON show through the artifact viewer (below).

### Artifacts

Like Claude's artifacts: the pages, markdown, SVG, pictures, CSV/TSV tables and JSON a teammate
writes in its Studio repository, rendered beside the chat, each with its versions. Nothing new is
stored: the repository is the record.

**What the agent is told** (`internal/harness/harness.go`): the always-loaded instructions say what
an artifact is here, where it goes, that a push shows it to the user, and not to serve it, open it
in its browser or use other artifact tools; a teammate without a repository hears that artifacts
need one. Without that line agents read "artifact" as claude.ai's, and served pages to show them
(a report of 2026-12-18). Claude Code's own artifact and document tools are denied in its settings
(`claudeAccountTools`), as what they make lands on claude.ai.

**What counts** (`internal/studiorepo/artifacts.go`): a file Studio renders (by extension:
`.html`/`.htm`, `.md`, `.svg`, `.png`/`.jpg`/`.gif`/`.webp`, `.csv`/`.tsv`, `.json`) under
`one-time/`, `projects/` or `tasks/<name>/notes/`, Studio's READMEs aside, that is on main's tip
or a `wip/` branch's tip. A version is a commit that changed it: on main, one whose file differs
from every parent's (history simplified as `git log -- <path>` does, so a merge that only brings
a branch's version in isn't one; Studio's stale-mark commits are). Commits only on `wip/<chat>`
(found against main, `newCommits`) are versions too, marked unpushed. Each version has its `Chat:`
trailer, its author class (teammate, Studio, you, other) and `+added −deleted` lines (texts up to
512 KiB, 32 MiB a listing); its number counts from the oldest. A listing walks at most 3000 of
main's commits and says when it stopped (`truncated`). The title is a page's `<title>` or first
`<h1>`, markdown's front-matter `title` or first heading, else the file's name.

**API** (`internal/api/artifacts.go`, all Read-tier):

- `GET …/teammates/{id}/artifacts[?chat=]`: newest first; with a chat, only the artifacts with a
  version from it, and each such version names the chat's turn it came from: the last turn started
  at or before the commit's time, else the first (git keeps whole seconds, so a turn's start counts
  by its second). The chat must be the teammate's.
- `GET …/teammates/{id}/artifact?path=&ref=`: one file at a branch or full commit: title, commit,
  size, its links that don't resolve (the push's own link check on that tree), and `base`/`src`,
  the address its version is served at. 422 for a file Studio doesn't render.
- `GET …/teammates/{id}/artifact/download?path=&ref=`: one file (below).
- `GET /a/{token}/{path...}`: the version's files, and `GET /_studio/{name...}`: Studio's files
  for pages. Both are plain routes in the Read tier (`plainTiers`), outside `/api`.

**Isolation: an opaque origin on Studio's own host.** No second host or port: Studio serves a
version's files under `/a/<token>/`, and every answer there carries

```
Content-Security-Policy: sandbox allow-scripts; default-src 'none';
  script-src <origin>/a/<token>/ <origin>/_studio/ 'unsafe-inline'; style-src (same);
  img-src (same) data: blob:; font-src (same) data:; media-src (same) data: blob:;
  connect-src <origin>/a/<token>/; form-action 'none'; base-uri 'none'; frame-ancestors <origin>;
  webrtc 'block'
X-Content-Type-Options: nosniff; Referrer-Policy: no-referrer; Access-Control-Allow-Origin: *
Allow-CSP-From: <origin>; Cache-Control: private, no-cache; ETag: <commit, path, token, look>
```

The `sandbox` directive gives the document an opaque origin whether it is framed or opened as a
tab of its own, so it has no cookies and no storage (both throw), and the browser sends no cookie
with what it requests from Studio as a cross-origin page; the frame has `sandbox="allow-scripts"`
as well. No popups: Studio opens a link the user agreed to itself, from its own page. The sources name Studio's origin and the token
path rather than `'self'`, which for an opaque origin would match nothing in some browsers and the
whole host in others: a page loads and `fetch()`es only its own version's files and Studio's
`/_studio/` files. `Access-Control-Allow-Origin: *` is what lets an opaque origin read those (no
credentials, nothing else served there). The API stays out of reach three ways: `connect-src`
doesn't name `/api`; the session cookie is `SameSite=Strict` and an opaque origin's requests are
cross-site, so `/api` answers 401; and the API's Origin guard refuses unsafe methods whose
`Origin` is foreign or `null`. The internet is out by `default-src 'none'` and the missing
`connect-src` hosts (and `webrtc 'block'`, where a browser knows it, for peer connections).
`frame-ancestors` keeps the page out of other sites' frames. The browser asks again each time
it uses an address (`no-cache`, answered 304 by the ETag), so a page isn't served from its cache
once its grant ended.

What the policy can't stop is a page moving its own frame to another address
(`location = "https://elsewhere/?d=…"`), which would carry what the page knows out and could show
a page of someone else's inside Studio. Studio's frame works against it two ways. The iframe has
a `csp` attribute (CSP Embedded Enforcement, Chromium) with the address's policy, which Studio's
answers accept by `Allow-CSP-From`; an address elsewhere doesn't, so Chromium doesn't load it.
And Studio's frame script says hello as each page loads: a load without one is a page that left,
and the frame shows "This page tried to leave for another address" with **Show it again** instead.
In browsers without the attribute the first request of such a navigation still goes out, with
what the page put in its address; the notice comes after. A page opened by **Open in new tab** is
a page of its own in the browser, with the same policy but nobody watching its navigation.

The token is a grant for (teammate, commit): 20 random bytes, the same token for the same session
or paired device, environment, teammate and commit, so the browser's cache works across views.
Grants live in memory (at most 4096, the oldest quarter dropped past that), each tied to the web
session or paired device that asked: it ends with it (logout, expiry, unpairing), and a restart
ends all; the viewer asks for a fresh one. A dead token answers 404 "This address has expired".
A token pins a commit, so the page a link shows can't change under it, and a path is looked up
in that commit's tree alone, so `..` leads nowhere else (the mux cleans such paths first). The
token is no credential: it opens nothing but those files.

**Studio's files for pages** (`internal/artifacts`, embedded, under `/_studio/`, immutable, gzip):
`theme.v1.css` (Studio's colours and fonts as variables: `--bg`, `--fg`, `--muted-fg`, `--card`,
`--border`, `--primary`, `--good`/`--warning`/`--critical`, `--chart-1`…`--chart-8`, fonts and
radius; light and dark from the system, or what the viewer asks for; Pixel or Quiet), `base.v1.css`
(element styles, and the classes `stats`/`stat` number tiles, `callout` with `good`/`warning`/
`critical`, `grid`, `chart`, `muted`, `num`), `charts.v1.js` (Chart.js and Mermaid defaults from
the theme: series colours in their fixed order, grid, fonts), the libraries, their licences and
the two fonts. Versioned names never change; a new look is `theme.v2.css`. Nothing is forced:
Studio adds only `frame.v1.js` to an HTML page it serves (right after `<head>`), which says hello
to Studio's frame, sets `data-studio-theme`/`data-studio-style` on `<html>` from the viewer's
`?theme=&style=` and, in
Studio's frame, hands link clicks to Studio. The series colours were checked with the dataviz
validator against both surfaces (light `#008ba0 #f47230 #257de0 #f2a600 #ee7fac #008a17 #6a4ce2
#ec4647` on white; dark `#2aa5b6 #e76624 #338ced #d28e05 #e24d8b #0aac23 #9887ef #eb6263` on
`#151b1e`). The READMEs of `one-time/` and `projects/` tell the agent all this: one self-contained
file, no CDN, the link lines, the variables and classes, the libraries.

| Library | Version | Licence | Why |
|---|---|---|---|
| Chart.js (`lib/chart-4.6.3.min.js`) | 4.6.3 | MIT | the charts an agent reaches for first; canvas, small, no dependencies |
| D3 (`lib/d3-7.9.2.min.js`) | 7.9.2 | ISC | anything Chart.js doesn't draw: maps, trees, custom SVG |
| Mermaid, tiny build (`lib/mermaid-12.4.1.tiny.js`) | 12.4.1 | MIT | diagrams from text, which agents write well; the tiny build (3.0 MB, 840 KB gzipped, against 5.7 MB) leaves out mindmap, architecture and KaTeX |
| Papa Parse (`lib/papaparse-5.7.1.min.js`) | 5.7.1 | MIT | CSV a page fetches beside it, quoted fields and all |

Their hashes are pinned in a test (`TestLibrariesArePinned`); they came from the npm tarballs.

**Links** (`frame.v1.js`, `web/src/components/artifacts/viewer.tsx`): a click on a link to a file
of the same version opens that file in the viewer (a link to a file not in the version says so);
any other link asks each time, showing the address, and opens in a new tab without opener or
referrer. The page's own handlers run first, and one that prevents the default keeps its click.
Markdown's relative links work the same way. The push's `link` check reads pages' and SVGs'
`href`, `src`, `xlink:href`, `poster` and `data`: a relative one that doesn't resolve is an error,
an unknown `/_studio/` name too, any other absolute path a warning (it resolves nowhere useful);
the viewer shows a version's remaining ones as "N links don't resolve".

**Download**: an HTML artifact downloads as one plain HTML file (`artifacts.Download`): its
stylesheets and scripts (Studio's and its own) written in, CSS `url()`s and pictures as `data:`
addresses, and the version's files its scripts name by a quoted relative path (CSV, JSON, text,
pictures…) up to 1 MB each and 16 MB in all, served to its `fetch()` and `XMLHttpRequest` from
blob URLs by a small shim; larger ones are named in a comment at the top. Each file is written
in once (a second `<script>` or stylesheet of the same file is dropped), and everything taken in,
Studio's files too, counts against the 16 MB, so a download stays under 24 MB. The file carries a
`<meta http-equiv="Content-Security-Policy">` first in its `<head>` (`default-src 'none'`, inline
scripts and styles, `data:` and `blob:` for what is written in): opened from the disk it reaches no
network either. Other artifacts download as they are. No zip.

**UI** (`web/src/components/artifacts/`): the computer screen has an Artifacts tab for a teammate
with a Studio repository, while the computer is off too (`?tab=artifacts&artifact=<path>
&version=<commit>&compare=<commit>&artifacts=all`). It lists this chat's artifacts or all the
teammate's, by day; an artifact opens with a version picker (unpushed ones marked), Rendered or
Source, Compare, Full view and a menu (Download, Open in new tab, Copy path, Show in the
repository, Open its chat). Compare puts two pages, SVGs or pictures side by side (flipped one at
a time when the panel is narrower than 44 rem, as on a phone), markdown as a word diff, tables by
row and cell (rows matched by a unique first column, else by position), JSON and every source as
a line diff. The full view adds the versions' rail; shift-click compares. In the chat, a turn
whose push or end-of-turn rescue made a version shows a card per artifact under it: kind, title,
file, `new` or `vN · +a −d`, Open; a page, SVG or picture shows a live preview, the artifact
itself laid out at 1024 px and scaled, in the same sandbox (`allow-scripts` only), loaded when
the card nears the view, inert. The thread reads the chat's artifacts again as each turn ends.
On a phone the screen is the full-screen sheet it already is. The repository sheet shows pages,
SVG, tables and JSON through the same viewer, with Source.

**Decisions taken here**: no environment-wide artifacts page and no postMessage from a page to the
composer (the user's call, 2026-12-12); no stored thumbnails, the preview is live; grants in
memory rather than signed tokens, so a restart or logout ends them without a key to manage;
SVG gets no frame script (it has no `<head>`), so its links aren't routed through Studio and its
frame isn't watched for leaving (the `csp` attribute still applies). A page's messages count only
right after the user used its frame (it has the focus and the browser counts a recent click or
key), once a second at most; while a link is asked about, its address is fixed and other asks are
dropped, and the focus doesn't go back to the frame after, so asking again takes another click.
Only `http:`, `https:` and `mailto:` links are asked about. The line under a page says "sandboxed ·
can't reach Studio", which is what holds: no cookies, storage, Studio or subresources from the
internet; its tooltip names the navigation limit above. The link check suggests a name only for
links and names of at most 255 bytes, and stops at 200 problems a file.

### Phase 2

Memory in the repository, per teammate: `teammates.memory_storage` is `database` (the default,
and what every existing teammate keeps) or `repository`, which needs `studio_repo` on. Migration
105 adds it, `memory_facts.repo_path` (the file a fact is written in), `memory_repo_index` (per
teammate, the commit memory last indexed) and `memory_storage_checks` (the checks of a move).

**The files** (`internal/memfile`, layout 3): `memory/<slug>.md` is a page, `memory/inbox.md`
the facts no page holds. A page is YAML front matter (`title`, `kind`, optional `core` and
`source`), then what holds now, then `## Timeline` with `- yyyy-mm-dd: …` entries. A list item
or paragraph ending in a mark, `<!-- kind=… source=… observed=… valid-from=… valid-until=…
context=… entity=… attr=… -->`, is a fact; in the inbox every list item is one. Parsed with
goldmark (v1.8.7, MIT), so code blocks and HTML are not taken for facts. Relative links are
canonical; `[[slug]]` is still read, and memory keeps both as `[[slug|label]]` in the page's
compiled truth, which is the page's body without front matter, timeline and marks (its fact
lines included). `inbox`, `readme`, `shared` and `shared/*` are reserved slugs; memory refuses
them for a repository teammate, and credential-like text too (`memory.SecretLike`, the checker's
patterns: API keys, tokens, private keys), before anything is written, on every path: facts,
pages, timeline entries, merges, conflict resolutions and reasons.

**Checks** (`internal/studiorepo/memory.go`): on main of a repository teammate the push checker
parses every changed memory file: `front-matter`, `page` (slug, reserved names) and `mark`
(unknown keys, bad days, a kind memory doesn't have) are errors no `-o skip` passes. A
teammate's push may not add a fact marked `source=user` or change one's words (compared as
written: case and link targets count; only `observed` may change): that is the user's word,
given only by an edit in Studio. A page whose front matter says `source: user` keeps it, and a
push may neither change its prose nor remove it. Core pages share 4000 characters, as in the
database. No commit of a push may be made as Studio, Studio Memory or the user
(`user@studio.internal`, and the host's email unless the teammate commits as the host), as
author or committer. Before the
move these files are free notes and nothing parses them.

**One commit function** (`studiorepo.CommitChecked`): every write Studio makes to a repository
goes through it. It skips files that didn't change, runs the push checker on the result as
`Studio` would push it (generated files allowed only with `Generated`), marks links the commit
breaks as stale in a second commit by Studio, and sets the ref under the repository's lock only
if main is still where it read it. A commit the checks refuse returns `Refused` with the
findings. `gitreview.WriteStudioRepo` opens the repository, locks it and hands out this function.

**Committers** (`internal/memrepo/committer.go`):

| Who | Commits | Trailers |
|---|---|---|
| the teammate | its pushes; its memory tools (`remember`, `correct`, `forget`, `memory_page`), written host-side as the teammate, one commit per call | `Session:` |
| `Studio Memory <memory@studio.internal>` | one commit per extraction run and per dream run | `Session:`, `Source: inferred` or `Source: consolidation` |
| the user (`user@studio.internal`) | edits in the UI: memory panel and the Files view | |
| `Studio` | the export of the move, generated files (`memory/shared/`, READMEs), stale marks | |

A request carries `WithCommitter(ByUser)` from the API middleware; extraction and the dream open
a `Batch`, so a run is one commit however many facts it writes.

**Write-through, reindex** (`internal/memrepo`): writers keep writing memory's rows. After its
transaction commits, `memory.Service` calls `RepoHook.Touched` for a repository teammate, and
memrepo, under the repository's lock: (1) catches up, indexing the commits since
`memory_repo_index` one at a time, oldest first, only the memory files each changed (from the
diff), each with its author's tier: Studio and Studio Memory are `inferred`, the user (or the
host identity when the teammate doesn't commit as the host) `user`, the teammate `inferred` with
the teammate as author; `Session:` becomes the fact's session. Only single-parent commits of
Studio, Studio Memory or the user are trusted: in any other commit (the teammate's, a merge) a
line marked `source=user` stays the user's only if a user fact said exactly that before, and a
page stays the user's only if it was and its title and prose didn't change; (2) renders the rows into files
(`memfile.Reconcile`: facts and entries that read as memory has them keep their lines, the
others are rewritten, removed or added, and the prose changes only when the compiled truth did); (3) commits through `CommitChecked`; (4) catches up again. When the checks refuse the
commit, the files they found nothing in are committed alone, the rows of the others go back to
what main's files say (the facts Studio placed into them leave), and the write returns
`memory.ErrInvalid` with the findings; what other writers wrote elsewhere stays.

What Studio writes into a repository teammate's rows is pending until its commit
(`memory_repo_pending`, filled by triggers, cleared by the flush up to what it rendered): a
push indexed meanwhile leaves those rows as Studio wrote them and doesn't bring back the line a
pending edit replaced, so the edit is committed over the push, not lost to it. More than 200 commits behind, or a history that doesn't reach the indexed commit,
rebuilds the teammate's index from main whole. A push that updates main calls
`gitreview.Service.Landed`, which catches up the same way. Statistics (support, recall, use) and
the judge's cache stay in rows, keyed by the fact, and survive a reindex of an unchanged line
(`Carry`, by normalized text and page).

A fact keeps the file it was written in (`repo_path`); a new one goes to the page its entity
names when that page exists and the core budget allows, else to the inbox.

**Tools as wrappers**: the memory tools and `studio memory …` work as before for one release and
say which file they committed (`file`, `committed`). `memory_search` stays. `~/memory` is a link to
`~/studio/memory` in a repository teammate's computers (`LinkStudioMemory`, at clone and after a
move, after a `git pull`); the generated folder copy is not written for them. Pages point agents
at `~/studio/memory/<slug>.md`.

**Shared memory**: `memory/shared/<slug>.md` and `memory/shared/inbox.md` are a copy Studio writes
(generated, `RefreshShared`, when the copy's digest changes). A teammate's change to shared
memory stays a proposal (`studio memory share`), as before.

**The move** (`memrepo.Check`, `Move`, `MoveBack`; `GET/PUT …/teammates/{id}/memory/storage`,
`POST …/memory/storage/check`, step-up):

1. *Check*: renders the export into a tree without committing, indexes it into a scratch
   database (`store.Open(":memory:")`), and runs the retrieval eval against both: a query per
   fact (a few of its words of four letters or more that aren't stopwords: every other one from
   the second when it has four or more, at most three, so the query isn't the fact) and per page title,
   at most 400, scoring the teammate's own hits in the top 10; with the embedder ready, vectors
   on both sides, else keywords on both. It holds when the files' recall@5 is at least the
   database's minus 0.01 (MRR is shown, not gated: one near tie that swaps ranks 1 and 2 moves it
   by about 0.04 at 25 queries), and nothing else is
   in the way: an open conflict on the teammate's facts, a page on a reserved slug, a file that
   wouldn't parse. Under 10 queries the check says there is too little memory to compare and
   lets the move go when nothing else is in the way, showing no scores. Facts that look like
   credentials are named in a note: the files don't keep them, so they stay archived.
   Memory files no page of the teammate's is in are listed as removes (git keeps
   them). The result is stored and shown with both numbers and up to ten misses.
2. *Move*: one at a time per teammate, and moving where it already is changes nothing. Runs
   the check again and stores it; when it doesn't hold, 409 with the numbers.
   Then, under the repository's lock, renders the export once more and commits it as Studio (dream-compiled blocks left out: the files are the truth now), then in one go sets
   `memory_storage`, renames the old scope to `archived:teammate:<id>` (untouched, and left out of
   every environment-wide query), indexes the files with carry, and records the commit. A failure
   rolls all of it back. Then the connected computers pull and link `~/memory`.
3. *Back*: under the repository's lock (a flush can't write into the files meanwhile), flips
   the switch, restores the archived scope and forgets the index commit. Memory is
   what it was at the move; what the teammate learned since stays in the files and their
   history, which become notes again.

**UI**: Knowledge → Memory → *Where it lives* runs the check, shows recall@5 and MRR for the
database and the files, and offers **Move memory into the repository** when it holds, and
**Move back to the database** after. The memory panel reads the index either way and says where
a page's file is; its edits are commits by the user. The Files view renders a memory file as
memory (front matter as title and tags, marks as kind and source) and edits one on main
(`PUT …/repository/file` with the blob it was read at; 409 when main moved, 422 with the
checker's findings).

Verified: round trip database → files → database (`TestMoveRoundTrip`), per-file reindex of a
push (`TestPushReindexesChangedFiles`), committers and trailers (`TestCommitters`,
`TestToolsAndExtractionCommit`), refused commits reverting (`TestRefusedCommitReverts`), the
checker (`TestMemoryChecks`, `TestCommitChecked`), the gate holding and not
(`TestMoveGate`, `TestCheckTooLittle`), the way back (`TestMoveBack`), the shared copy
(`TestSharedCopy`), the user's words (`TestUserWordsStayTheUsers`,
`TestTeammateCantKeepUserWords`, `TestCommitTrust`, `TestStudioPushReservedAuthor`), races
(`TestConcurrentMoves`, `TestMoveBackWaitsForFlush`, `TestStudioPushReadsStorageUnderLock`,
`TestPushKeepsStudioWrites`), refusals (`TestRefusalRevertsOnlyItsFiles`,
`TestWritesCheckedFirst`), the API
(`TestMemoryStorageMove`) and e2e (`memory-repository.spec.ts`). On memory's eval fixture
(31 items, 22 queries, keywords) the files index scores as the database: recall@3 0.909,
recall@5 0.909, MRR 0.909 (`TestRetrievalEvalFiles`).

Postponed by the user: moving every teammate by default, and the token A/B run of the tools
against the files.

### Phase 3

Settings in the repository and proposals as pull requests, per teammate:
`teammates.settings_storage` is `database` (the default, and what every existing teammate
keeps) or `repository`, which needs `studio_repo` on. It is its own switch, apart from
`memory_storage`: moving memory runs a retrieval check first, moving settings needs none, and
either may move without the other. Migration 106 adds it, `teammate_tasks.repo_name`, the
folder a task has under `tasks/` (unique per teammate, never renamed), and
`settings_repo_applied`, what Studio last applied of a teammate's files. Layout 4.

#### Modules

`internal/studiorepo/module.go`. A module is a part of Studio that keeps files in a teammate's
repository. It declares its file types; the layout is the modules' types in order, and the first
that matches a path is its type.

```go
type FileType struct {
	Match     string            // slash pattern: * one segment, ** any, <date>, <name>
	Class     Class             // Free, Gated, Generated, Comments, Ignored
	About     string            // what goes here: READMEs and the checker's answers
	Propose   string            // a gated file's legacy command, for teammates in the database
	What      string            // a word or two for a proposal's card: Schedule, Instructions
	Check     func(Input, Change) []Diagnostic        // per file, its contents
	Render    func(RenderInput) *approvals.ProposedFile // a proposal's view; nil: the diff
	Operation string            // the settings operation (tiers.go) a change stands for
}

type Module struct {
	Name      string
	Types     []FileType
	Readme    map[string]Readme      // its part of each folder's README.md
	Active    func(Input) bool       // whether it reads its files for this push; nil: always
	CheckPush func(Input) []Diagnostic // across its files, once per push
	Lands     bool                   // Studio applies its files when they change on main
}
```

The modules: `repository`, `soul`, `settings`, `memory`, `tasks`, `tools`, `apps`, `jobs`, `secrets`,
`logs`, `network`, `browser`, `projects`, `one-time`, `live`. Memory is active with
`Input.Memory` (its checks moved onto `CheckPush`); soul, settings, tasks, apps and network with
`Input.Settings`, so a teammate whose settings live in the database gets exactly the checks it
got before. The READMEs are written from the modules' `Readme` parts. On-land needs the
database, which `studiorepo` doesn't know: `internal/configrepo` does it for the modules marked
`Lands`, and `studiorepo.Lands`/`Proposable` say which files those are.

| Type | Class | Check (codes) | Renderer | Operation |
|---|---|---|---|---|
| `soul.md` | gated | `teammates.CheckSoul` (`page`) | `text`: a word diff | `updateTeammate` |
| `teammate.yaml` | gated | strict YAML, every value as the settings page checks it (`yaml`) | `settings`: the changed settings | `updateTeammate` |
| `tasks/check-ins/schedule` | gated | a window of hours, options `model=`, `thread=` and `quiet` only (`cron`) | `schedule` | `setTeammateHeartbeat` |
| `tasks/<name>/schedule` | gated | cron line and options (`cron`); a task.md beside it (`task`) | `schedule`: a sentence, the cron line, the next three runs | `task.schedule` |
| `tasks/<name>/task.md` | free; gated title and brief for a task the user made | front matter (`front-matter`); never removed (`task`); its model offered and only with a schedule; a user's task's title and brief on main (`gated`) | diff | `updateTeammateTask` |
| `network/rules.yaml` | gated | strict YAML, each rule as the Rules page checks it, no duplicates (`yaml`) | `rules`: the list, added and removed marked | `createRule` |
| `apps/<name>/app.yaml` | gated | strict YAML; its page or its job is there; at most 8 apps (`yaml`) | `app`: what it shows, its program and when that runs | `app.publish` |
| `jobs/<name>.yaml` | free | strict YAML, for an app's job (`yaml`) | diff | none |
| anything else | its class | as before | `diff` (`approvals.Patch`) | none |

#### Settings as files

| File | Holds |
|---|---|
| `soul.md` | the instructions, as written |
| `teammate.yaml` | `role`, `model`, `models`, `security`, `browser` (`stealth`, `share-pages`, `own-tab`, `own-localhost`, `webgpu`, only while on), `memory` (`learn`, `dream`), `git` (`name`, `email`, `host-identity`), `tasks` (`always-approve`, only while on), `on-its-own` (`suggests` or `acts`, left out while off) |
| `tasks/<name>/task.md` | front matter `title`, `status` (open, in_progress, done), `due`, `model` (the scheduled runs' model), then the brief |
| `tasks/<name>/schedule` | line 1 a cron line (minute hour day month weekday, names and ranges and steps; no `@daily`); line 2 options: `until=YYYY-MM-DD`, `runs=N` (1–1000), `jitter=Nm` (0–60), `thread=same` (the default: every run continues the task's one thread) or `thread=new` (every run opens its own), `quiet`, `paused`. `#` lines are comments |
| `tasks/check-ins/schedule` | `0 <from>-<to>/<every> * * *` (or one hour); options `model=`, `thread=same` (the default: every check-in continues the check-in thread) or `thread=new` (every check-in opens its own), and `quiet`; absent: check-ins off |
| `network/rules.yaml` | `rules:` each with `host`, `ports` (`[443]`, `8000-8100`), `action` (allow, the default, or deny), `method`, `path`, `browser-only`, `note` |

What stays in the UI and the database: the name and avatar, the harness and provider, the
approval scope, the switches themselves, turns a day. Rules of one computer, the environment's,
proxy and Caddy rules, rules that expire, and the grants an answer to a card leaves (origin
`approval` or `reviewer`) stay in the Rules page: the file keeps only the teammate's lasting
allow and deny rules written in Studio (origin `manual`). `tools/mcp/<server>.yaml`'s `policy`
and `note` are the environment's settings, not one teammate's: they become files with the
environment repository (phase 5), and `studio mcp request` stays as it is.

**Cron** (`internal/cron`): five fields, names, ranges, steps, lists, 7 as Sunday; macros are
refused with the five fields they stand for, and a day no month has (`31 2`) too. `Next` works in
minutes in Studio's local time; a time a DST change skips runs at the shifted time.
`Describe` words it: "at 07:30 on Monday to Friday", "every 2 hours from 09:00 to 17:00". A cron
schedule is `repeat: cron` in the task's row (`schedule.cron`, `schedule.jitterMinutes`, and
`schedule.text`, the words, read-only). Today's jitter rules hold: a line that runs more than once
a day starts up to 20 minutes late, one that runs at most daily up to 10 minutes early, the same
offset every time per task; `jitter=` sets the most, `jitter=0` none. A file's schedule that
says what the task dialog can (one day, weekdays at a time, every N hours in a window) becomes
that kind; anything else stays a cron line, which the task dialog shows read-only with the file
to edit.

**The move** (`configrepo.Move`, `PUT …/teammates/{id}/settings/storage`, step-up): under the
repository's lock, Studio writes the settings as the files above (`Export`: tasks get their
folder name, a slug of the title, `-2` on a clash) in one commit by Studio, then flips the switch.
**The way back** (`MoveBack`) flips it: the rows are what the files said when they last landed,
so nothing is copied, and the files stay as notes. That is the way back for one release.

**On land** (`configrepo.Landed`, beside memory's, on every change of main: a push, a merged
proposal, an edit in the Files view): the rows become what main's files say, for the files that
changed since the commit Studio last applied (`settings_repo_applied`; before the first, since
main's previous tip), so what Studio changed in a row itself (a task a run started) stays. A
file that doesn't apply (a schedule past the limit of scheduled tasks, a store error) is
recorded with why, and applied again with every later land, before every edit and at Studio's
start (`CatchUp`), so a crash or a refusal never leaves the rows behind main for good. The
settings section says which files wait and why (`GET …/settings/applied`). Soul and settings are one write (`SetTeammateRepoSettings`);
check-ins `SetHeartbeat`; rules are reconciled (a rule that stays keeps its ID and counts, a
changed note is updated, others added or removed) and the network engine settles; a new task
folder is a new task, a changed one is updated through the task service, which computes the next
run. A merged proposal's schedule is the teammate's, pinned to the computer it came from, as an
allowed `task.schedule` card leaves it; only the tasks whose schedule file the proposal
changed.

**Write-through** (`configrepo.Edit`): the settings pages, the task dialog and the task tools
write their rows inside `Edit`, which holds the teammate's repository lock throughout: it
applies what main has that the rows don't yet, renders the files, runs the write, renders them
again and commits only the files the write changed, through `CommitChecked`, as whoever wrote (the
user from the API, the teammate from its task tools). No push lands and no other edit commits
between a write and its commit, and rows that differ from main for another reason are never
committed over main by someone else's edit. A write that changes two teammates' rules locks both,
in the order of their IDs. `WithLanding` marks Studio's own writes, so applying a change never
commits it back, and a write inside an `Edit` of the same teammate doesn't lock again. The user's
commit may change gated files; the teammate's holds only free ones (a task.md), and should its
write have changed a gated file's rows, those rows go back to what main says. A commit the checks
refuse puts the rows the write changed back and answers 422 with the findings. An answer to an
older `teammate.soul` or `task.schedule` card is decided and committed inside one `Edit`.

#### Proposals

A branch `propose/<name>` that changes a gated file, or the title or brief of a task the user
made, is a proposal (`gitreview/studio_propose.go`).
Its push is checked as any branch is (with the settings checks, since `Input.Settings` holds on
every branch), and once its objects are stored Studio raises or replaces a `studio.proposal`
card: the branch, its commit and merge base, the commit's title and the rest of its message as
the reason, the `Chat:` trailer, the gated files it changes and the others the merge would bring.
A branch with no gated file is told to push to main. One card per branch: a newer push of it
replaces the card. A push Studio couldn't store raises none, and a new `propose/` branch while 10
of the teammate's proposals wait is refused, as the wrappers are.

The card (`RepoProposalDecision`) shows each file as its type renders it, against main as it is
now, with its diff behind a disclosure; while main changed one of its files since, or the branch
moved, it says so (`Stale`) and Merge is refused with 409.

**Merge** (Allow): the branch must still be where the card shows it; main and the branch merge
file by file from their merge base (a fast-forward tree when main didn't move); the merge may
change no gated file the card doesn't list (main may have moved so that the branch now changes
more than it did against the base it was pushed on, which its card and its step-up didn't
cover: 409, propose it again); the checks run
again on what main would be, as the user's commit (gated allowed); then a merge commit by the
user, `Merge propose/<name>: <title>` with `Approval: <id>`, moves main, and on-land applies it.
**Decline** (Deny) records the user's note; Ignore (Dismiss) closes it without one. A declined
branch stays: no branch of the repository is ever deleted or moved back, and the history keeps
what was proposed; a new proposal goes on a new branch.

**Step-up**: a paired device may merge a proposal only after a passkey check, and only when
every file's operation is one a device may do at all (`proposalOperations`, `TierOf`):
proposals may relax what they change, so even a Steer operation asks for the check.

**The commands as wrappers**, for a repository teammate: `studio soul propose` commits soul.md on
`propose/soul`; `studio task schedule` and `studio task create` with a schedule commit the task's
schedule file (and its model in task.md) on `propose/<task>`; `studio suggest rule-add`,
`rule-change` and `rule-delete` for the teammate's own lasting allow or deny rule commit
`network/rules.yaml` on `propose/rule-<host>`. Each is a commit by the teammate on top of main,
checked before its branch exists, on a fresh branch (`-2`, `-3` … when the name is taken), and a
newer one closes the older card of the same name, as the old cards did. At most 10 wait per
teammate. A suggested rule for one computer or the environment stays a suggestion card, and so
do tool policies and notes. `studio lint` checks settings files as a push does.

**UI**: Knowledge → Studio repository → *Its settings* moves them in and back. Home shows the
proposal card. The task dialog shows a cron schedule read-only, and Routines and the agent's
answers say it in words.

Verified: the cron parser, next runs and words (`internal/cron`), the jitter of a cron schedule
(`TestCronSchedule`), the formats and their round trips (`TestScheduleRoundTrip`,
`TestSettingsRoundTrip`, `TestSettingsChecks`, `TestGatedByTheUser`, `TestRenderers`), the move,
export, write-through and land (`internal/configrepo`: `TestExportAndMove`, `TestEdit`,
`TestTeammateEditLeavesOthersRows`, `TestLandFailureRetries`, `TestLand`, `TestLandProposal`),
proposals end to end with real git (`TestProposalApprove`, `TestProposalDecline`,
`TestProposalChecksAgainOnMerge`, `TestProposalStale`, `TestProposalMergesOnlyWhatItShows`,
`TestProposalPushLimit`, `TestProposalNotRaisedWhenNotStored`, `TestProposalNeedsGatedFiles`,
`TestProposeWrapper`, `TestWrappersPropose`, `TestLintSettings`), a handler's panic answered as
a failed call (`TestHubCalls`), the API and step-up (`TestSettingsStorage`,
`TestDeviceMayDecide`) and e2e
(`settings-repository.spec.ts`: the move, a soul merged, a schedule declined and then merged,
Routines and the task dialog reading the file).

Postponed by the user: the repository as the default for every teammate, phase 5.

### Phase 4

Layout version 5. Three things, for a teammate whose repository is on.

#### live/approvals

`live/approvals/<kind>/open.md`, one file per kind: `network`, `mcp`, `browser`, `git`,
`proposals` and `other` (`studiorepo.LiveKindOf`). Each lists the teammate's requests that wait
for the user, oldest first, at most 50: what (in a code span, its backticks escaped), the
approval's id for `studio wait`, the computer, since when and how often it was asked, whether
something is held for the answer and until when (`approvals.Waiters.HeldUntil`), and for good:
for a network request a relative link to `network/rules.yaml` (when the teammate's settings are
in the repository) and the `studio suggest rule-add` line that proposes the lasting answer; for
a tool the `studio suggest tool-policy` line; for a proposal its gated files and a word that a
newer push of the branch replaces the card. A kind with nothing waiting says so, so a file never
stays stale. Notices that wait for nothing (chat reminders, ended jobs, signing, watches) are
left out. The header says the entries quote what the teammate's tools asked: text from a
request is cleaned (`untrusted.Text`), and command words outside `[A-Za-z0-9._:/@*-]` are left
out of the lines it may run.

Studio writes them through the guest channel as home files (`gitreview/studio_live.go`), never
into the repository: `live/` is in `.gitignore`, and a push that has it is refused
(`error[layout]`), as a Studio commit without the generated flag is. The first write follows the
clone; then a change of the approvals or teammates writes the computers of that environment two
seconds later, and every 30 seconds all of them are compared again (for holds that ran out). A
computer is written only when what it would get differs from the last write (a digest per
computer), and one that is off is skipped and written again when its clone is checked on
connect. Every request that waits counts, oldest first. Each environment is written on its own,
eight computers at a time with 20 seconds each, so one that hangs holds up no other; one whose
write fails is tried again after 30 seconds, then twice as long each time up to 10 minutes, and
logged when the error changes. When the repository is turned off, the computers get files that
say so, once.

#### The activity log

`activity/<yyyy-mm>.csv`: `time,kind,subject,computer,decision,lifetime,scope,by,note,approval,commit`,
one row per decision on one of the teammate's requests, in the host's local month. RFC 4180 via
`encoding/csv`, LF line endings. A cell is cleaned (`untrusted.Text`), on one line, at most 500
characters, a secret-shaped word becomes `[redacted]`, and a cell that starts with `= + - @`, a
tab or a carriage return gets an apostrophe in front, so a spreadsheet takes it for text.
`decision` is `approved`, `denied` or `dismissed` (with ` once` for a one-off answer); `lifetime`
is `once`, `session`, `always` or a duration; `scope` is said for a lasting or timed network
answer; `by` is `user`, `device` (a paired device), or `studio` (the security level, the
reviewer, an expiry); `commit` is the user's commit of a lasting answer. A month past 4 MiB goes
on in `<yyyy-mm>-2.csv`.

Rows come from SQLite triggers on `approvals` (migration 108, `activity_pending`): every way a
request is decided writes one at once, with the computer's name, so a row survives the computer
being removed. The answer's handler adds who, lifetime, scope, note and commit
(`Store.NoteActivityDecision`, which marks the row noted). Studio commits the rows as Studio with
the generated flag (`Activity of <day>`), once a day: an hourly check commits a teammate's rows
when the oldest is from before today; and all of them when Studio stops. A row not noted yet
waits up to two minutes for its answer's note, so a commit doesn't come between. Turning the
repository off commits what waits, notes or not, and flips the switch under the repository's
lock. A row whose time and approval a file of its month has already (a commit whose rows weren't
cleared before a crash) isn't added again. A teammate whose repository is off has no log: its
rows are dropped. The download reads main and the rows waiting under the lock. A teammate's push to
`activity/` is refused (`error[generated]`), so it can't forge a row; the rows a teammate sees
come only from the database.

Environment → Activity has **Download CSV**: per repository teammate this month or the last, from
`GET /api/environments/{env}/teammates/{id}/activity?month=yyyy-mm` (Read tier): main's files of
the month plus the rows not committed yet, as an attachment with `Content-Security-Policy:
default-src 'none'` and `nosniff`.

#### Lasting answers as commits

A network answer on a card that lasts (allow or deny, no expiry) and is for the teammate
(`scope: teammate`) is written to `network/rules.yaml` when the teammate's settings are in the
repository: the rule is made under the repository lock through `configrepo.Edit`, and the commit
is the user's, `Allow <host:port>` or `Deny …` with the changed files in the body and an
`Approval: <id>` trailer (`studiorepo.WithAnswer`; a merged proposal hands its merge commit back
the same way). The rule's origin `approval` is the file's now (`studiorepo.Kept` no longer keeps
it in the database); the reviewer's rules, timed answers and answers for one computer or the
environment stay grants in the database. The rule is made without settling anything
(`policy.DeferSettle`); only once the commit took it are the card and what the rule covers
settled. If the checks refuse the commit (422) or it fails (500), the rule goes and the card still
waits. Revoking such a rule under Standing answers, or changing it on the Rules page, is the
user's commit of its own (`Revoke allow <host>`).

Answers given before phase 4, or kept as rows for any other reason, aren't lost: a landing of
`network/rules.yaml` removes a kept rule only when the file has had it (listed it, and for an
answer listed it after the row was made, across main's history); one it never had stays. At
start and before every edit Studio commits those into the file, as Studio, `Lasting answers
moved into the file`, so the file decides about them from then on. A tool or credential answer for the environment is a commit
of the environment repository while its switch is on (phase 5); a paired device's answers keep
their step-up rules.

Verified: the file formats (`TestActivityFile`, `TestLiveFiles`, `TestLiveKindOf`), refused
pushes (`TestActivityAndLiveRefused`, and with real git `TestPushRefusesActivityAndLive`), the
rows (`TestActivityRows`), the writer (`TestLiveApprovals`: first write after the clone, only
the teammate's own, held until, no rewrite without a change, off computers skipped, the event
debounce, the off note; `TestLiveWrites`: a hanging computer, the back-off, more than 500
requests), the daily commit (`TestActivityCommits`: the note's wait, no row twice, turning off),
the answer's commit (`TestAnswerCommit`, `TestExportAndMove`), answers the file never had
(`TestKeptAnswersNotInTheFile`, `TestEditAdoptsKeptAnswers`), the API
(`TestLastingAnswerCommits`: commit, trailer, rows, download and a revoke;
`TestLastingAnswerNotTaken`: refused and failed commits)
and e2e (`studio-live.spec.ts`: open.md appearing and clearing on the fake guest, the lasting
answer as a commit by the user, the Activity download).

### Phase 5

The environment repository: an environment's settings as files of a repository of its own,
`<repos>/<environment>/environment.git`, beside its teammates'. One switch per environment,
`environments.settings_storage` (`database | repository`, migration 109), off by default, turned
on and off only on the host (`setEnvironmentSettingsStorage` is local only).

#### Layout

`studiorepo.EnvLayout`, schema 1 (`.studio/schema.yaml`), with the module interface of phase 3
(`EnvModules`): every file the user writes is gated, and a file outside the layout is refused
with the layout's hint. Strict YAML, each file with a header Studio writes:

| File | Holds | Leaves in the database |
|---|---|---|
| `network/settings.yaml` | level, unknown (`ask`/`deny`), block-trackers, curated-off | |
| `network/rules.yaml` | the environment's lasting allow and deny rules (`studiorepo.Kept(r, "")`) | timed rules, a computer's or a teammate's, proxy and Caddy rules, the reviewer's |
| `network/private-hosts.yaml` | the local network list and the host ports | |
| `mcp/<slug>.yaml` | title, source, target, `server` (the server.json), non-secret fields, the secret each secret field takes by name (only the environment's secrets for everyone: not Studio's own, a computer's, a browser login or one only some teammates see), placeholders, computers (`all` or names), off, scripting, limits, stop-idle, tools: policy, note, treat-as-read; `extras` and `companions` | sign-ins, a tool allowed for a time (exported as its lasting policy) |
| `forges.yaml` | name, kind, URL, user, auth, API kind and URL | tokens, keys, host keys |
| `secrets.yaml` | names, hosts, teammates, kind, note; lasting teammate grants of credentials | values; Studio's own secrets, a computer's, browser logins; timed or per-computer grants |
| `notify.yaml` | server slug, tool, arguments, what | |
| `templates/<name>/template.yaml` | a saved template's spec, as written (`template_sources.spec`, migration 110) | the templates built from it, its builds |
| `templates/<name>/setup.sh` | its setup script, when it is a file of its own instead of `setup:` | |
| `pricing.yaml` | `currency: USD`, and by model `input-per-million` and `output-per-million` (`model_prices`) | |

A secret's value is refused wherever it would sit: a value-shaped key in `secrets.yaml`
(`value`, `token`, `password`, …, code `secret`), and a value for a field the server.json marks
secret.

A template's folder is named by the template: lower-case letters, digits and dashes, at most 40
(`TemplateName`); it holds `template.yaml` and `setup.sh` alone, each checked as text (a link
there isn't read, and is refused), and the module's push check (`checkEnvTemplates`) reads the
pair as the push leaves it: a `setup.sh` needs a `template.yaml` beside it, the setup is in one
of them, the build source (`templatespec.Source`) is at most 64 KiB, and an environment keeps at
most 64 templates. `template.yaml` is checked by the build's own parser. Prices are at least 0.01
and at most 1000 US dollars per million tokens (less is a typo, and would make calls all but
free; a call with tokens costs at least one micro-dollar, and priced models keep a call cap of
20 times the unpriced one besides), a model's ID has no spaces, and `currency` is
`USD` alone: Studio counts every cost in USD × 10^6.

#### Plan and apply

`studiorepo.PlanFile` is what a file's change does, item by item, each marked when it lets more
through: a more open level, unknown back to ask, trackers off, a curated entry on again, an added
allow or removed deny rule, a private host or port added, a new or changed forge, a secret's hosts
or teammates widened, a new secret or grant, a notify target changed, a new server, its setup,
fields or secrets changed, turned on, scripting on, limits raised, computers widened, a tool's
policy opened or treated as a read, a template's resource raised, a tool or apt package added,
a setup script added or changed, a model's price lowered, added or taken away (Studio's own
applies again, or a cap on calls). A template's every change ends with a line saying it needs a
build; a change of comments or spacing alone, which builds the same template, has no plan. A
server's fields show by name with their values (a file
holds no secret field's value), its secret fields by the secret they take, and a placeholder's
hosts by name, a host more marked as letting more through. The user's push is answered with the plan, the Files view
shows it before the commit (`planEnvironmentRepositoryFile`). There a price for a model none of
the environment's providers calls (`agentmem.PricedModels`) is marked as matching no model of a
provider, and as letting nothing more through (`studiorepo.MarkUnusedPrices`); the file keeps
it, and the prices page marks it too. A push's answer doesn't mark it yet.

Applying (`internal/envrepo`, the files' meaning in `api.EnvFiles`) is per file, from the version
Studio last applied to main's (`settings_repo_applied` with teammate `''`): what the change adds,
changes or removes, nothing else, so a row the file never had stays. A file that doesn't apply
(a new secret, which needs its value; a forge that needs a token; a server whose `server:` or
target changed; a tool the server hasn't listed yet) is recorded with why and its base commit
(`bases`), shown under **Not applied**, and tried again from that base with every change and at
start (`CatchUp`). A new MCP server in a file is set up from its `server:` as one pasted in Studio
is; a removed file deletes the server.

A template's file sets that part of its source (the spec or the script) as the file now has it,
and a removed one takes it away; the source goes with its last part (`SetTemplateSpec`,
`SetTemplateSetup`). Its two files apply each on its own, `setup.sh` before `template.yaml`, so a
source may hold a script without a spec for a moment. Applying never builds: the source is marked
as needing a build (its status is worked out from the templates and builds of its canonical
spec, [template builds](../template-builds.md#saved-templates)), and the user starts it, as after
an edit on the page. A saved template whose files on main are under **Not applied** isn't built
(`buildTemplateSource` answers 409 naming the file), so a build is never of a source main no
longer says. The settings page checks a spec for credential-shaped text in either storage
(`studiorepo.CheckSecretText`), so what the database keeps can always move; a row written past
that check stops the move with an error naming its file. `pricing.yaml` sets the prices it adds or changes and takes away those it
removes; a price it never had stays. A price takes the place of Studio's own for an API's or an
OpenAI-compatible endpoint's model (`agentmem.Priced`), in memory's budget and Lead's limit.

#### Who writes

- **Studio**: the move (`Move`, as Studio, then the switch, under the repository's lock) and the
  copies. Nothing else: while Studio applies a landed change, the writes it makes are marked
  (`studiorepo.WithLanding`) and never commit back.
- **The user, in Studio**: a settings page's change is the user's commit of the files it changed
  (`envrepo.Edit`, under the lock: main applied first, the files exported before and after the
  write, only those that changed and differ from main committed). The routes that use
  `settingsEdit` (rules, answers to cards, standing-answer revokes) get it there, the environment's
  lock before the teammates'; the others (`envEditOps`: levels, unknown, trackers, curated,
  private hosts and ports, MCP servers, assignments, tool policies and notes, forges, secrets,
  notify, revokes, saved templates, model prices) through a middleware that holds the route's answer back until the commit is
  made. A commit the checks refuse, or one that fails, puts the rows back as main's files say and
  answers 422 (or 500); so does a write that fails, or a route that wrote and then answered an
  error: nothing is reported done that the files don't hold. A route of `envEditOps` gets 90 s
  under the lock (`envEditBound`), as setting up an MCP server connects to it first: a server that
  hangs doesn't hold every other edit up. A lasting answer to a card (network, MCP tool,
  credential) commits with `Approval: <id>`; one whose commit doesn't happen puts the card back
  as it was, pending (`store.ReopenApproval`), and answers 422 or 500.
- **The user, in the Files view**: `editEnvironmentRepositoryFile` (an empty base creates the file)
  and `deleteEnvironmentRepositoryFile`, checked as a push, 409 on a stale base. **New file** offers
  the files the layout knows that aren't there, such as `pricing.yaml` or a template's `setup.sh`,
  and takes any other path; **Delete…** shows what goes away. Both show the plan before the commit.
  A path the layout doesn't know is refused, and so is deleting README.md. Deleting
  `network/settings.yaml` leaves the level and the switches as they are. A file needs the tier of the routes that change what it holds (`envFileOps`):
  `network/private-hosts.yaml` is local only, as `setPrivateHosts` and `setHostPorts` are; the
  others step-up on a paired device (`setCurated` is step-up too now; `templates/` as
  `setTemplateSource` and `deleteTemplateSource`, `pricing.yaml` as `setModelPrices`).
  Building a saved template (`buildTemplateSource`) is step-up, as `submitBuildJob` is, and
  changes no file.
- **The user's clone**: `GET /api/environments/{env}/settings/repository/remote` (local only)
  gives `http://<Studio's address>/git/environments/<env>/environment.git` and a `git clone` that
  sets up Studio's credential helper (`studio git-credential <repos folder>`, with
  `credential.useHttpPath`): the password is random, one per environment, kept in
  `<repos>/<env>/clone-password` (0600), and never in the clone, so a clone a computer can read
  gives it nothing to sign in with. `rotateEnvironmentRepositoryPassword` (local only) makes a new
  one; clones with the helper take it by themselves. The UI says to clone outside the folders
  shared with computers, since one that can write a clone's `.git/config` can change what git
  runs; Studio doesn't see where the clone goes, so it can't refuse one there. The git route is on
  Studio's own listener with no tier, so a paired device never reaches it;
  `gitreview.ServeEnvironmentGit` serves upload-pack and takes pushes to main alone (no deletes,
  no push options): quarantined, fast-forward or merged when the files don't overlap, checked
  with `Environment` and `Gated`, Studio's and Memory's identities reserved, answered with the
  plan, landed, then applied (`EnvLanded`) before the answer says what applied. The switch is
  read again under the repository's lock, by the push, `Edit`, `EditFile`, `Proposal` and
  `Landed`: what waited for the lock while the settings moved back applies nothing.
- **Computers**: never. The virtual remote routes a computer only to its own teammate's
  repository (`studio/teammate.git`), and a local forge's repository is opened where its
  symlinks lead (`localRepo`): one that is, is in, or holds one of Studio's folders (its data,
  repositories, staging and pictures, `Service.protected`) is refused, so a link a computer
  writes into a shared forge folder leads nowhere.

#### Copies and proposals

A teammate with a Studio repository gets, committed by Studio with `From: <environment commit>`:
`network/environment/rules.yaml` and `network/environment/settings.yaml` (generated: they apply
to its computers), and `tools/mcp/<slug>.yaml` for each server one of its computers has, or all
have: of a server's file its title and tools alone (`studiorepo.EnvMCPCopy`), never its setup,
field values, secrets, placeholders or computers. The local network list, forges, secrets,
notify, the templates and the prices are the user's and aren't copied: a template is what the
user builds and runs, and the prices are the user's budget; shared memory stays memory's (`memory/shared/`). A copy starts with a header naming its source, and
keeps the comments the teammate signed in it (`# note (<name>, <date>): …`, `CarryComments`);
other comments go with the next copy. Teammate layout 6.

While the environment's switch is on, a `propose/` branch that changes `tools/mcp/<slug>.yaml` is
a proposal (also for a teammate whose own settings are in the database) of its tools' policies,
notes and treat-as-read: a key other than title and tools, a changed title, or a new copy (a new
server) is refused at the push, and asking for a new server stays `studio mcp request`. One that
mixes it with other files is kept but not made a proposal, and the
push says to propose the environment's files on a branch of their own. Merging it doesn't merge the
teammate's branch: the copy's title and tools are compared with the environment's file's (stale:
409), the proposal's tools go into the environment's file, the rest of it as it is
(`studiorepo.MergeEnvMCPCopy`), committed there as the user with the card's `Approval:` trailer,
applied, and copied back (`envrepo.Proposal`). The card's operation is `updateMCPServer`, step-up on a device.
`studio mcp request` stays the `mcp.connect` card; its answer is the user's commit of the server's
computers.

Verified: formats, the secret refusals, the plan and comments (`TestEnvFormatsRoundTrip`,
`TestEnvSecretValuesRefused`, `TestEnvPlan`, `TestCarryComments`, `TestEnvLayout`); the remote
with real git (`TestEnvironmentRepositoryHostPush`: plan, apply, a secret's value, main alone,
the switch off; `TestEnvironmentRepositoryNotForComputers`: five paths a computer might try,
the local forge among them; `TestLocalForgeSymlinkToStudioRepos`: links in a forge folder to
Studio's repositories; `TestEnvironmentPushAfterMoveBack`; `TestGitCredential`); `internal/envrepo` (`TestMove`, `TestEdit` with no commit back during
a landing, `TestEditRefused`, `TestEditWriteFails`, `TestLandedPending`, `TestLandedAfterMoveBack`,
`TestProposal` with copies holding no field and a new server refused); `TestEnvMCPCopy` and
`TestEnvPlanMCPDetail`; the API
(`TestEnvironmentSettingsRepository`: move, a page's commit, a plan, an edit applying only what
it changed, a stale base, a secret's value, a generated file, the clone route's password and a
new one, the way back; `TestEnvironmentFileTiers`, `TestMCPFileSecretNames`,
`TestDecideUncommittedWaits`, `TestEnvEditBounded`); e2e (`environment-repository.spec.ts`: the move, an edit with its plan, a teammate's
proposal applied and copied back, the clone command and a new password, the way back).

The second slice, templates and prices: formats, refusals and plans
(`TestEnvTemplatesAndPricingRoundTrip`, `TestEnvTemplatesAndPricingRefused`: names, other files,
an unknown key, a setup in both places, a script alone, a link, a currency, prices out of range;
`TestEnvPlanTemplatesAndPricing`; `TestSource`), the API (`TestTemplateSourcesAndPrices`: the
database's checks, the move, a page's commit, a file's edit applying what it changed with rows
the files never had kept, needing a build and building nothing, `setup.sh` beside the spec, a
setup in both refused from a file and from the page, a delete committing the folder away, the way
back; `TestEnvironmentFileTiers`), prices in what calls cost (`TestCallEnvironmentPrice`), and e2e
(`environment-templates.spec.ts`: a saved template and a new one kept under a name, the prices,
the move, a template's edit in Files with its plan, the prices saved as a commit, the way back).

### A copy off this computer

The repositories lie on one disk, the copies beside the database's backups (docs/updates.md) are on it too, and an export doesn't hold them. So the
user can name a private repository on one of the environment's forges (**Settings → Name and file → A
copy elsewhere**, `PUT …/settings/repository/copy`, only on this computer), and Studio pushes to it
(`gitreview/studio_copy.go`, migration 135):

- **One repository per environment, a branch per repository:** `environment` for the environment's
  own while its settings live in one, `teammate/<name>` for each teammate's that is on. Only `main`:
  `wip/` and `propose/` branches stay here. A branch keeps its name when the teammate is renamed, and a
  new teammate with a name another had gets `teammate/<name>-2`.
- **When:** once a minute Studio compares each `main` with the commit it last pushed. That covers every
  way `main` moves, also Studio's own commits. After a failure it waits 5 minutes, then twice as long
  each time, up to an hour; **Copy now** doesn't wait.
- **One way, never by force.** A branch with commits this Studio doesn't have is left as it is, and the
  settings say so. An `environment` branch like that refuses the repository from the start: it is
  another Studio's copy.
- **Private.** Studio asks the forge's API before every push, not only the first, and pushes nothing to
  a repository others may read (internal ones on GitHub and GitLab included). A forge without an API
  can't be asked: there the user confirms it.
- **No computer reaches it.** The copy holds what a computer may not read here: the environment's
  settings and the other teammates' memory. The virtual remote, `~/forge` and the pull request tools
  refuse it, for every environment, and through any forge entry that leads to the same host and path
  (`isCopy`). A token given to a computer in another way, such as an MCP server's, isn't covered: it
  shouldn't reach that repository.
- **What it says when it fails:** the settings page per repository, and the doctor after an hour. The
  forge can't be removed while the copy goes there.

### Start from the copy

A new computer, or a second Studio, sets an environment up from the copy (**Settings → Name and file →
Set up from a copy**, `POST …/settings/repository/setup`, only on this computer).

- **The branch `setup`.** The repositories don't say everything: a teammate's name, avatar and agent, the
  providers, rules without a file and the names of the secrets are rows. So the copy has a fourth kind of
  branch with one file, `studio.json`: the environment file of an export, plus which branch is whose and what
  lives in it (`Server.CopySetup`). Studio commits it to `<repos>/<env>/setup.git` when it changes and
  pushes it last, since it names the others' branches. It is scanned for credentials like a push; one in a
  proxy rule fails this branch alone, and the settings say so.
- **Reading it** (`gitreview/studio_setup.go`): every branch is fetched whole into a folder beside the
  repositories. A layout newer than this Studio's is refused. Looking stops there.
- **Making it** (`api/repocopy_setup.go`): each branch becomes a bare repository with its history, then the
  rows come in one transaction as an import's do, then the storage switches flip and `Adopt` of
  `configrepo`, `memrepo` and `envrepo` applies main. Before the rows, a failure removes what was made;
  after them, what doesn't apply is told and waits like any landed file. Memory is read commit by
  commit, up to 200, so a fact keeps the trust of who committed it.
- **Two Studios.** Schedules start paused unless the user says otherwise (a commit of Studio's on top). The
  new environment has no copy set up. Pointed at the same repository it goes on, as it has every commit
  there; the other Studio's next push is then refused, as ever.
- **What waits stays listed.** A settings page writes a whole file from rows, and a secret without a value has
  no row. `EnvFiles.Keep` puts such secrets and forges back into what an edit commits.
- **A copy without `setup`,** from before it existed, gives the names in the READMEs; agent and provider are
  chosen again.

### Browser rules, companions and extras

- **`browser/rules.yaml`** (layout 9, gated) holds the teammate's browser patterns without an end: `site`,
  `action` (left out: every one), `role`, `label` and `answer`. Without a rule there is no file. The answer
  on a card, the browser's settings and a revoke are `configrepo` edits, so each is the user's commit. Rows
  the file never listed go into it at start and before an edit (`adoptBrowser`); a row the last applied
  commit listed and main doesn't was removed through the file, and goes.
- **`mcp/<slug>.yaml`** (environment layout 2) has `extras` and `companions`. A variable whose secret only
  Studio has reads `(set in Studio)`: it keeps the secret the server has, and waits where there is none.
  Older files get both keys from the rows at start, added at their end so that comments stay
  (`FillEnvMCP`).
- **No `thread:` in task.md.** The schedule's `thread=same|new` says it; which chat the runs continue is an
  ID of this Studio, which means nothing in another.

### Not built yet

- Phase 5: forge tokens and SSH host keys from a file; moving the environment's settings back
  retired after a release.
- Retiring the memory tools after their wrapper release, and the database rows of moved
  teammates after the release that keeps them.

## What comes next (proposal, 2026-12-22)

Every phase is built, and since v0.60.0 everything moves there by default. So the next steps are using it and settling on
it, not more file formats. In this order:

1. **Say only what works.** Done, layout 8: the README listed `reminders/`, `watches/`, `secrets.md`,
   `chats/` and `tools/shell/` as if Studio acted on them. Reminders and watches belong to one chat
   and pass quickly, so they get no files.
2. **A copy off this computer.** Done: [below](#a-copy-off-this-computer).
3. **Start from that copy.** Done: [above](#start-from-the-copy). A new computer, or a second Studio, sets an environment up from it:
   settings, teammates, tasks and memory, with a list of the secrets and sign-ins still to enter.
   With this, Studio as code is real. **M**
4. **Measure, then make it the default.** The default is built, for new and existing ones
   (`internal/gitdefault`), and each memory is checked before it moves. The memory
   tools against files, estimated on memory's eval fixture (31 items, 22 questions, 4 characters a token,
   a keyword ranking standing in for the search): a search answers with about 165 tokens, a `grep` for the
   question's words over the files with about 90, and both find what is asked. A search stops at 8 hits
   while a `grep` grows with the memory, so files are cheaper up to some 55 items and the search beyond:
   it stays when its wrappers go. No agent ran for this; how many steps each way takes one is not measured.
5. **One storage.** Settings and memory each have two homes now, the database and the files, so every
   feature that touches them is built and tested twice. Once the default has held for a release, move
   the rest and remove the database as a home (the rows stay as an index), then the memory tools'
   wrappers. **L**, and it makes everything after it smaller.

Not now: Lead's own repository, forge tokens from a file, and rules with an end. None of them is in anyone's way.
