# The Studio repository (design)

Status: decided 2026-12-12; phases 0 and 1 built behind a per-teammate switch, off by
default (section "As built"). The rest is a plan. Builds on the [git remote](../git-review.md) and finishes stage 5 of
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
tasks/<name>/task.md               free       front matter (status, model, thread) + the brief
tasks/<name>/schedule              gated      one cron line (+ an options line: until= runs= jitter=)
tasks/<name>/notes/<date>.md       free       a run's notes
tasks/check-ins/schedule           gated      check-ins as a routine
tools/shell/<command>.md           generated  docs of studio, job, browser, propose, lint …
tools/mcp/<server>.yaml            comments   generated tool blocks, gated policy and note keys, attributed comments
jobs/<name>.yaml                   free       permanent jobs (command, dir, port, restart, max-retries)
watches/<name>.yaml                free       lasting watches (the checker compiles gojq and enforces limits)
reminders/<date>-<slug>.md         free       due: and thread: in front matter; deleting one cancels it
secrets.md                         generated  names, variables and scopes, never values
chats/<yyyy-mm>/<chat>.md          generated  session summaries, committed daily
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

## Classes

- **free**: the teammate commits and pushes to `main`; the checker runs.
- **gated**: on `main` only through a merged proposal. A push to `main` that touches one is
  refused with the command that proposes it. Until phase 3 that is today's command
  (`studio soul propose`, `studio task schedule`, `studio suggest`); other branches take it.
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
| `link` | a relative markdown link in a changed file that doesn't resolve; a removed file still linked to | 0 |
| `cron`, `front-matter`, `yaml`, `page` | per type: cron syntax, task and page front matter, YAML against its schema, page sizes | 1–3 |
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
raw endpoint. HTML files show as source: rendering one is postponed (see below).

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
them for a repository teammate, and credential-like text too, before anything is written.

**Checks** (`internal/studiorepo/memory.go`): on main of a repository teammate the push checker
parses every changed memory file: `front-matter`, `page` (slug, reserved names) and `mark`
(unknown keys, bad days, a kind memory doesn't have) are errors no `-o skip` passes. A
teammate's push may not add or change a fact marked `source=user`: that is the user's word,
given only by an edit in Studio. Core pages share 4000 characters, as in the database. Before the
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
the teammate as author; `Session:` becomes the fact's session; (2) renders the rows into files
(`memfile.Reconcile`: facts and entries that read as memory has them keep their lines, the
others are rewritten, removed or added, and the prose changes only when the compiled truth did); (3) commits through `CommitChecked`; (4) catches up again. When the checks refuse the
commit, the rows are rebuilt from the files and the write returns `memory.ErrInvalid` with the
findings. More than 200 commits behind, or a history that doesn't reach the indexed commit,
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
   fact (its first four words of four letters or more that aren't stopwords) and per page title,
   at most 400, scoring the teammate's own hits in the top 10; with the embedder ready, vectors
   on both sides, else keywords on both. It holds when the files' recall@5 is at least the
   database's minus 0.01 and their MRR at least the database's minus 0.02, and nothing else is
   in the way: an open conflict on the teammate's facts, a page on a reserved slug, a file that
   wouldn't parse. Memory files no page of the teammate's is in are listed as removes (git keeps
   them). The result is stored and shown with both numbers and up to ten misses.
2. *Move*: runs the check again and stores it; when it doesn't hold, 409 with the numbers.
   Then, under the repository's lock, renders the export once more and commits it as Studio (dream-compiled blocks left out: the files are the truth now), then in one go sets
   `memory_storage`, renames the old scope to `archived:teammate:<id>` (untouched, and left out of
   every environment-wide query), indexes the files with carry, and records the commit. A failure
   rolls all of it back. Then the connected computers pull and link `~/memory`.
3. *Back*: restores the archived scope, forgets the index commit and flips the switch. Memory is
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
(`TestMoveGate`), the way back (`TestMoveBack`), the shared copy (`TestSharedCopy`), the API
(`TestMemoryStorageMove`) and e2e (`memory-repository.spec.ts`). On memory's eval fixture
(31 items, 22 queries, keywords) the files index scores as the database: recall@3 0.909,
recall@5 0.909, MRR 0.909 (`TestRetrievalEvalFiles`).

Postponed by the user: moving every teammate by default, and the token A/B run of the tools
against the files.

### Not built yet

- Rendering an HTML report (`one-time/<date>/report.html`): it needs a sandboxed frame on its own
  origin, a security posture for the user to decide. Until then it shows as source and downloads.
- The per-type checks (`cron`, YAML schemas) and everything of phases 3–5.
- Retiring the memory tools after their wrapper release, and the database rows of moved
  teammates after the release that keeps them.
- A page's fact lines are part of its compiled truth, so the memory panel shows them in the
  text and again under Facts.
