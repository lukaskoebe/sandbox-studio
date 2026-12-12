# The Studio repository (design)

Status: decided 2026-12-12; phase 0 (the spike) built behind a per-teammate switch, off by
default (section "Phase 0 as built"). The rest is a plan. Builds on the [git remote](../git-review.md) and finishes stage 5 of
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
| the teammate, with its own git identity | everything free, proposals | `Chat: <id>` from the clone's commit template |
| `Studio Memory` | automatic memory: one commit per extraction run and per dream, never per fact | `Session:`, `Source: inferred` or `consolidation` |
| the user (the host's git identity) | edits in the UI, merges of proposals, lasting answers to gates | `Approval: <id>` |
| `Studio` | generated files, copies from the environment, stale-link marks, the daily commits, migrations | `From: <environment commit>` |

Provenance becomes `git blame`. Every ref is fast-forward only and deletes are refused, so a
teammate's history is never rewritten from a computer. The one rewrite is the owner's purge of a
leaked secret, from Settings.

## The checker

Runs in the receive handler before the ref moves (no staging: the push is received into the bare
repository itself, and an object of a refused push is garbage for `git gc`). Class rules, sizes
and secrets look at every new commit against its first parent (a merge commit only at what
differs from all its parents); links look at the pushed tip. The answer is on the side band:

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

`git push -o skip=<code>` will be allowed for `link` and `size` (logged, shown in the file's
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
the home through the guest's run stream (as the clone into the workspace does) and writes the
hook, `studio/.git/hooks/pre-push`: `exec studio lint --pre-push "$@"`. A computer that has
`~/studio` already keeps it. The hook goes only to a guest of Studio's own version, which has
`studio lint`.

Later phases add the commit template (`Chat:`), a pull at session start when the tree is clean,
and the guest pushing a turn's uncommitted work to `wip/<chat>` (never `main`).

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

## Phase 0 as built

- `teammates.studio_repo` (migration 104), `PUT …/teammates/{id}/repository` (step-up, like the
  teammate's other settings), a switch under the teammate's Knowledge settings.
- `internal/studiorepo`: the layout and classes, the checks, the generated files and `Init`
  (the first commit, as `Studio`).
- `internal/gitreview/studio.go`: the forge kind's fetch (the host's `git upload-pack`, as for
  local forges), its receive (fast-forward only, deletes refused, `CheckAndSetReference`), the
  clone into a computer, and the `studio_lint` call.
- `internal/agentcall/lint.go`: `studio lint` and `--pre-push`.

Nothing reads the files yet: memory, tasks and schedules still live in the database.

Measured (2026-12-12, `TestPushLatency`, `BenchmarkPushCheck`, and the handler's log in
`TestStudioRepositoryPush`): reading and checking a usual push (4 commits, 7 pages) on a
repository with 2000 earlier commits and 300 linked pages takes 5 to 7 ms; on disk through the
handler, 3 to 5 ms per push, against 40 ms for the whole `git push`. The commit walk reads only
the commits near the tips, so it doesn't grow with the history.

Not built in phase 0: the per-type checks (`cron`, front matter, YAML schemas), `author`,
`-o skip=` and `-o mark-stale`, the server-side merge (a push behind main is refused with
"git pull --rebase"), the `wip/` rescue, objects of refused pushes kept out of the repository
(they wait for a `git gc` that nothing runs yet), and removing a deleted teammate's repository.
