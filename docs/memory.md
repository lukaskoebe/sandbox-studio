# Memory

What teammates remember, per environment: the store, search, embeddings,
API and UI, memory in agent sessions (hooks, tools, extraction) and consolidation (the
dream job and conflicts).

## Scopes

- `shared` is visible to every teammate; `teammate:<id>` only to that teammate.
- A new fact or page in `teammate:<id>`, and any write with an author teammate, must name a
  teammate of the same environment (422 otherwise). There is no foreign key, so the memory of
  a deleted teammate stays readable and editable.
- Nothing crosses environments: every table carries `environment_id`, and IDs from another
  environment are 404.

## Data

Tables live in the catalog database (`013_memory.sql`, all prefixed `memory_`):

- `sources`: kind (`user`, `verified`, `document`, `inferred`, `consolidation`), session
  ref, author teammate and a short evidence quote. Every fact write adds one.
- `facts`: kind (`preference`, `decision`, `fact`, `procedure`, `event`), entities,
  attribute, text, `observed_at`, validity, confidence, tier, support count, status
  (`active`, `superseded`, `disputed`, `retracted`), `supersedes`, author teammate and
  context (see [Search](#search)). Superseding marks the old fact `superseded` and ends its
  validity; a conflict marks both facts `disputed` in one scope, only the teammate's fact
  across scopes.
- `pages`: slug (unique per scope), title, kind, compiled truth, `always_load`, tier. Core
  (`always_load`) pages of one scope share 4000 characters; a write over that is refused
  with a list of the other core pages and how much room is left.
- `timeline`: dated entries per page, append-only (a trigger refuses updates).
- `conflicts`: two facts (one conflict per pair), verdict, the judge's reason, status and
  the inbox approval. Resolutions: `keep_a` or `keep_b` retracts the other fact;
  `keep_both` keeps both, and a fact the user rewrites with a qualifier becomes tier `user`
  with a `user` source; `edit` writes one new `user` fact that supersedes both;
  `forget_both` retracts both. Each adds a timeline entry. The user tier a resolution gives
  doesn't lock a fact or event: a newer state still replaces it (see
  [Consolidation](#consolidation), Apply). A fact that is retracted, superseded or deleted closes its open conflicts
  as `withdrawn`: the other fact is active again unless another conflict disputes it, and
  the conflict's approval is dismissed.
- `dream_runs` and `judgments` (`016_memory_dream.sql`): consolidation runs and cached
  verdicts, with the contexts the judge named (`029_memory_consolidation.sql`), and
  `judge_rejections`: how often the judge's answer to a pair was rejected.
- `chunks`: the searchable text of facts, pages (split at about 1200 characters) and
  timeline entries, indexed by FTS5 (`porter unicode61`) through triggers.
- `embeddings`: one int8 vector per chunk with its scale, dimensions and model name.

UI edits are tier `user`; editing an inferred fact raises it to `user`.

## Search

`GET /api/environments/{env}/memory/search?q=…&teammate=…`: shared only, or a teammate's
scope plus shared.

1. BM25 over FTS5 (terms ORed) and a brute-force int8 dot product over the vectors of the
   current model (similarity at least 0.2), up to 200 candidates each. Timeline hits count
   for their page.
2. Reciprocal-rank fusion, k = 60, of BM25's and the vectors' ranks, and at half weight
   (`0.5 / (60 + rank)`) of the pages the best match links to, in the order it links them:
   a page's links from its compiled truth and timeline, a fact's links and the pages of its
   entities other than the page that records it. The best match is the hit with the highest
   score before this step; a linked page the rankers missed joins the hits.
3. Times a tier boost (user 1.3, verified 1.2, document 1.1, inferred 1.0) and a recency
   boost `0.5 + 0.5 · 0.5^(age / half-life)`. Half-lives: preference 365 days, decision and
   procedure 180, fact 90, event 14, page 180.
4. Retracted facts never show; superseded and expired (`valid_until` past) facts only with
   `includeSuperseded`, marked. Disputed facts are marked. A fact with a context shows only
   when the query names every word of the context (words of three letters or more, without
   stopwords such as "the"), so "renart" surfaces a fact that holds in the renart repo and
   "api database" does not. Facts with a context are left out of the session-start pack and
   of the compiled truth of their page, which reach sessions without a query.
5. Shared wins: a teammate fact in an open conflict with a shared fact is marked
   `overriddenBy` and the shared fact is placed right above it (pulled in if search missed
   it) until the user resolves the conflict. A shared fact with a context does not win.

Every hit carries `why`: both ranks, the similarity, whether vectors were used
(`used`, `not_ready`, `not_embedded`), the RRF score, `linkRank` for a page the best match
links to, both boosts and a one-line summary.

Why links and not popularity: a question about a thing's relations ("who attended the Q1
board meeting?") names the thing, whose page links the answers. Search used to multiply a
page's score by `1 + 0.1 · log2(1 + backlinks)` instead. With k = 60 a rank-1 and a rank-20
hit differ by only 1.3×, so a page linked from seven others beat the exact match, while the
meeting's page, linked from nowhere, lifted none of its people. On BrainBench's world-v1 (240
pages, 216 queries, R@5) the change took keyword-only search from 73.5 to 84.3, and hybrid
search with embeddinggemma from 80.3 to 83.1: relational questions 81.4 → 85.2, an outsider's
79.8 → 85.1 (gbrain's hybrid search: 86.2), loosely worded ones 75.0 → 66.7 (gbrain: 46). A
wrong best match on a loose question links off-topic pages into the top five; gating the step
on the best match's ranks or its lead over the next one cost more than it won back
(2026-12-05).

## Retrieval eval

`internal/memory/testdata/eval/corpus.json` holds 27 facts and 4 pages, and 22 queries with
the items each should find. `TestRetrievalEval` (`internal/memory/eval_test.go`) runs the
queries through `Search` and reports recall@3 and MRR:

    go test ./internal/memory -run TestRetrievalEval -v

It measures the keyword side only. The eval never prepares an embedder, and unit tests do not
load the real model (a download and a native library), so the vector side is not in the
numbers. The keyword side
scores 0.909 on both today, and the test fails below 0.90 (`minRecallAt3`, `minMRR`). Two
queries miss on words alone: "postgres version" (the fact says PostgreSQL) and "which
relational engine holds our data", the paraphrase the vector side is for. When the corpus
changes, update the thresholds in the same commit and say why.

## Embeddings

- `memory.Embedder` has a production implementation (`Llama`: embeddinggemma-300m Q8_0
  through llama.cpp, loaded with yzma) and a deterministic `FakeEmbedder` for tests.
  `TestLlamaEmbeds` runs the real model in the test's process and `TestLlamaEmbedsChild` in
  a child process, as Studio does, when `STUDIO_EMBED_ASSETS` names a directory with the
  pinned assets, such as `~/.local/share/sandbox-studio/memory`; run them after changing
  `llama.go`, `embedchild.go` or the pinned build.
- The model runs in a child process, never in Studio's own (`embedchild.go`): llama.cpp is
  native code, and a fault in it ends the process it runs in (on Windows CI the test that
  embeds ended its process without a word about once in 15 runs). Studio downloads the
  assets, then starts its own binary with the hidden command `__memory-embed`, the library
  directory and the model's path, an environment with only what finds libraries (`PATH`,
  `LD_LIBRARY_PATH`, `NIX_LD*`, `DYLD_*`, the temp dirs), and ties it to itself: Pdeathsig on
  Linux, a job object that kills on close on Windows, and on every system the child ends when
  its stdin closes. The child says hello with the protocol's version at once (a binary
  replaced on disk speaks another, which makes the embedder unavailable until Studio
  restarts), loads the model and says its dimensions, then embeds one newline-delimited JSON
  request at a time (`{id, kind, title, text}` → `{id, vector | error}`). Starting (15 s),
  loading (3 min) and each embedding (2 min) have their own times. A child that crashes or
  doesn't answer fails the embedding in flight: the worker's chunk stays without a vector and
  the next sweep, a minute later, embeds it; a search embeds its query and falls back to
  BM25 (`not_ready`). The next embedding starts a new child after a backoff (1 s, doubling,
  at most 30 s). After 5 failures within 10 minutes the embedder is unavailable until Studio
  restarts, like a library that doesn't load. A text that ends the child (a crash or a hang,
  not a slow start) a second time is the text's fault: neither failure counts toward the 5,
  and the worker records the chunk in `memory_unembeddable` with the model's name, logs its
  ID (never its text) once, and goes on with the others. That chunk stays searchable by
  BM25 (`not_embedded`) and isn't tried again, also after a restart, until a new model. Each failure is logged with the exit status (on
  Windows the NTSTATUS, such as `0xC0000005`) and the last 8 KB of the child's stderr, where
  llama.cpp writes its errors. The model is loaded in the child alone: about 420 MB resident
  on Linux, 355 MB of it the mapped model and libraries, which the system reads from disk and
  drops when memory is short; Studio's process holds none of it. A child that embedded nothing
  for 5 minutes is ended, and the next embedding starts one again, in a second or two.
- A text costs about 1 MB a token while it is embedded: llama.cpp reserves and zeroes a score
  for each entry of the vocabulary (262,144 × 4 bytes) per token, which embedding never reads,
  and its context keeps the most it ever reserved. Up to v0.56.0 one text of 2,048 tokens left
  the child at 2.2 GB for good. Now a context that embedded more than 256 tokens is replaced
  after the answer (`llamaModel.trim`, about 0.2 s), and a query is cut to its first 512 tokens:
  it is compared with chunks of at most 1,200 characters, and 2,048 tokens take longer on a
  small CPU than a harness waits for its prompt hook. BM25 still searches all its words.
- A child ended by SIGTERM or SIGKILL from outside, as a host short of memory does, is no crash:
  it counts neither toward the 5 failures nor against the text. One found gone before an
  embedding is started again for it at once.
- embeddinggemma attends both ways, so llama.cpp gives its
  context no KV memory (`llama_get_memory` is NULL) and `embed` clears memory only when
  there is some. Up to v0.3.2 it cleared unconditionally, every embedding failed with
  "invalid memory handle", and search ran on BM25 alone.
- One background worker embeds new chunks from a bounded queue (256); when it overflows, or
  at startup, it sweeps for chunks without a vector of the current model. Writes never
  wait for it, and search uses BM25 alone until the model is ready.
- The e2e build downloads nothing (`embedAssets` in `cmd/studio/runtime_e2e.go`): its assets
  have no llama.cpp for any system, so the model never loads and memory searches by keywords
  there, as before the model is loaded. With the real assets each Studio of a run downloaded
  llama.cpp and the 334 MB model and, half a minute or so into its worker, switched to
  vectors, and the memory specs' timing came to depend on the host's load.
- A system with no prebuilt llama.cpp and no `STUDIO_LLAMA_LIB` makes the embedder
  unavailable until a restart: the worker logs it once, at the first chunk to embed, and
  doctor says so with the fix.
- The first chunk to embed activates the model: the worker downloads llama.cpp `b11429`
  for the platform and the GGUF at a pinned Hugging Face revision into
  `<data>/memory/`, verifying the pinned SHA-256 of each (about 335 MB in all). An unused
  memory downloads nothing.
- `STUDIO_LLAMA_LIB` names a directory with `libllama`, `libggml` and `libggml-base` of a
  compatible llama.cpp to load instead of the download, such as a system package's.
- The Linux build is Ubuntu's: it needs `libstdc++` and `libgomp` where the dynamic loader
  looks, which NixOS doesn't provide without `programs.nix-ld` (with `stdenv.cc.cc.lib` and
  `llvmPackages.openmp` in its libraries). A library that doesn't load, or a llama.cpp with
  no compute backend (ggml ignores a CPU backend that fails to open, reported through
  `ggml_backend_load_errors`), is logged once as an error with the fix, the Runtime settings
  and `/api/system/doctor` show it as the `embedder` warning, and search stays on BM25 until
  Studio restarts instead of retrying every minute. Other failures, such as a download, retry
  after a minute.
- Vectors record the model name. A new name (a new pin) makes the sweep re-embed
  everything in the background; old vectors are ignored meanwhile.

## API

All under `/api/environments/{env}/memory`, behind the usual guard:

| | |
|---|---|
| `GET scopes` | shared plus teammate scopes with data, with counts and core usage |
| `GET/POST facts`, `GET/PUT/DELETE facts/{id}`, `POST facts/{id}/retract` | facts; list filters `scope`, `status` |
| `GET/POST pages`, `GET/PUT/DELETE pages/{id}`, `POST pages/{id}/timeline` | pages, the list with `counts` (facts, linked from); `GET pages/{id}` adds the timeline, `links` and `linkedFrom` ([Links](#links)) |
| `GET index?scope=` | the scope's pages as one markdown catalog, generated on each call |
| `GET lint?scope=` | wanted pages, orphans and entities without a page ([Links](#links)) |
| `GET search` | hybrid search with `why` |
| `GET conflicts`, `GET conflicts/{id}`, `POST conflicts/{id}/resolve` | conflicts, open first; the detail adds both facts' sources and timeline |
| `POST dream`, `GET dreams?scope=` | start consolidating a scope (202, 409 while one runs); runs with stats |
| `POST facts/{id}/promote` | propose a teammate fact for shared memory (`memory.share` approval) |
| `GET suggestions?scope=`, `POST suggestions/{id}/accept`, `POST suggestions/{id}/dismiss` | open suggestions of a scope; accept or dismiss one ([Suggestions](#suggestions)) |
| `GET removals`, `POST removals/{teammate}` | teammates that removed many memories; bring them back or leave them removed ([Many memories removed](#many-memories-removed)) |
| `GET sessions?teammate=`, `GET sessions/{id}/log` | agent sessions and what memory did in each, with reasons |
| `GET usage` | today's extraction calls and spend against the daily budget, utility model per provider, and `sharedJudge`: whose utility model consolidates shared memory |
| `GET quality` | the quality numbers of the environment ([Quality](#quality)) |
| `GET export?scope=`, `POST import` | a scope as one markdown file, and a file read back into a scope ([Export and import](#export-and-import)) |

Settings → Shared memory shows the [quality](#quality) numbers and the memory panel
(`web/src/components/memory-panel.tsx`); a teammate's profile shows the same panel for its own
scope in its Memory sheet. The panel is an index and a reader, like the Files tab: the index
on the left stays a few dozen rows however many facts there are, and the reader on the right
shows the one picked. Its rows all look alike: an icon, the text, a meta line and actions.

- The header has the scope's counts and core usage ("always in prompts"), **Tidy now**, and a menu with Export and
  Import ([Export and import](#export-and-import)), the dream history, the extraction cost and
  a link to these docs.
- The index's filter (`/` focuses it) narrows the pages and the facts on no page as you type;
  Enter runs the ranked search and shows each hit with its `why` in the reader.
- **Needs you** (its count in amber when there are some): open conflicts (Resolve… opens the
  sheet with both facts side by side, sources, tiers and timeline; each conflict also has its
  own page, `/e/$env/memory/conflicts/$id`) and open [suggestions](#suggestions), with
  Promote or Make core, and Dismiss; then **Loose ends**, the scope's [lint](#links)
  findings, three at first, where a wanted page or an entity without a page has Create page,
  with the slug filled in.
- **This week**: pages updated and facts learned in the last 7 days, newest first.
- **Sessions**: the sessions and what memory did in each.
- **Pages**, folded by kind (projects, people, topics, procedures, the teammate's own),
  each with its fact count and a pin when it is core. Up to 12 pages show unfolded; the kind
  of the open page always does. **+** makes a new page.
- **Facts on no page**: facts whose subject has no page, as Preferences, Decisions,
  Procedures (only when there are some) and Facts and events. **+** adds a fact.

With nothing picked, the reader shows Needs you when something waits, else This week. The
open view is in the URL as `?open=` (`needs`, `week`, `sessions`, `page:<id>`,
`facts:<preference|decision|procedure|other>`), on Settings → Shared memory and in a
teammate's Memory sheet alike, so back and a link both work. Below about 42rem of width the
index is the first screen and a view opens over it with a back arrow.

A page opens in the reader: its title with its kind and core tags, Edit and its ⋯ menu; its
compiled truth as markdown, where `[[slug]]` opens the linked page and a wanted page reads
"(no page yet)" and creates it; the facts it records, newest first, ten at first with "Show
N more", with chips by kind and one for the retracted or replaced; Linked from; the timeline
with a field to add an entry; and the page's path in the sandboxes' folder. A fact's ⋯ menu
edits, promotes a teammate fact to shared, retracts and deletes.
`memory.conflict` approvals show on Home and in the top bar's approvals list with the same sheet.

## Links

Pages, timeline entries and facts link a page with `[[slug]]` or `[[slug|text]]`
(`internal/memory/links.go`). There is no links table: links are read from the text when a
page, a list or the lint is asked for, so editing the text is all it takes.

- A link resolves in the linking item's scope first, then in shared; a slug without `/` also
  tries `topic/<slug>`. A teammate scope's links can reach its own and shared pages, so a
  shared page is linked from every teammate.
- A fact whose entity is a page also links it ("its entity is …"). A fact the page records
  itself (its first entity, else its attribute's first part, names the page) counts among
  the page's facts, not its backlinks.
- `GET pages/{id}` returns `links` (in order, each `exists` or wanted, with the target's
  title and first sentence) and `linkedFrom` (pages and facts, newest first). The pages list
  returns `counts`.
- Search ranks the pages its best match links to (see [Search](#search)); `why` says
  "linked from the best match (#N)".
- Lint (`GET lint`): **wanted**, a slug linked but without a page, with up to three of the
  items that link it; **orphan**, a page that isn't core, has no backlinks and wasn't
  touched in 30 days; **unpaged**, an entity with at least 3 active facts and no page.

## Browsable memory

Each sandbox of a teammate whose memory is in the database has a read-only folder of what the teammate can read, in
`~/memory` (`internal/agentmem/folder.go`):

    ~/memory/
      index.md              the catalog: the teammate's pages by kind, then the shared ones
      pages/<slug>.md       a page: compiled truth, its facts, timeline, Linked from
      facts.md              the teammate's facts that no page holds, newest first
      shared/index.md, shared/pages/<slug>.md, shared/facts.md

`[[slug]]` becomes a relative markdown link, so `grep -r`, `cat` and an editor follow them; a
wanted page reads "slug (no page yet)". Linked from lists only the teammate's own and shared
items. The folder leaves out what a query would not surface: superseded and retracted facts,
facts that hold in a context only, and text that looks like a credential, which is redacted.
Limits: 64 KiB a page (cut with a note), 4 MiB and 4000 files in all; pages that don't fit are
counted in `index.md`, and `memory_get` reads them.

Studio sends the folder as one `home-dir` stream (`agentproto.HomeDir`). The guest writes it
into `~/.memory.studio-<random>` and swaps it in with `renameat2(RENAME_EXCHANGE)`
(`RENAME_NOREPLACE` the first time), then removes the old copy, so a deleted page disappears
and a reader never sees half a folder. Studio writes it when a session starts (`BrowseSoon`
wakes the loop) and every 15 seconds for each connected sandbox whose memory changed. A
sandbox that is not connected gets nothing until it is. A guest of another version answers
`ErrGuestOutdated`, and gets the two files of before, `shared.md` and `yours.md`, through the
home-file path. The managed instructions describe the folder.

## Memory in the repository

A teammate with a Studio repository can keep its memory there instead
(`teammates.memory_storage = repository`; design and internals in
[studio-repository.md, phase 2](design/studio-repository.md#phase-2)). Its pages are
`memory/<slug>.md` (front matter, what holds now, `## Timeline`), its loose facts
`memory/inbox.md`, a fact a line ending in `<!-- kind=… -->`. The rows stay what memory searches
and ranks: they are an index of the files, rebuilt per changed file after every push and every
commit Studio makes, and every write Studio makes goes through the push checker first.

- Writers (API, tools, extraction, the dream) write rows as before; `internal/memrepo` renders
  them into the files and commits them: the teammate for its tools, `Studio Memory` for an
  extraction or dream run (trailers `Session:` and `Source: inferred|consolidation`), the user for
  edits in the UI. A commit the checker refuses reverts the rows of the files it refused and
  fails the write; the other files are committed. A push that lands before Studio commits a
  write leaves the written rows be.
- A push's facts are `inferred` with the teammate as author; the user's commits are `user`; only
  the user may write `source=user`, and a push may not change a user fact's words or a user
  page's prose. A push may not commit as Studio or the user.
- `~/memory` links to `~/studio/memory`; the folder copy above is for database teammates.
- The move checks first: the retrieval eval runs against the database and a scratch index of the
  exported files, and the move happens only when the files' recall@5 is within 0.01 of the
  database's (MRR is shown beside it, but one near tie moves it too much to decide on). With fewer than 10 queries there is too little memory to
  compare, and the move may go. With the model loaded, both sides search with vectors too,
  and each query is embedded once for both. The check first embeds the teammate's chunks the
  worker hasn't got to yet, then the files', within half the time it has left: otherwise
  the database would be searched partly by keywords and the files wholly by meaning, which
  favours the move. When that runs out or the model fails, both sides search by keywords and
  the result says why (`keywordsWhy`, such as "10 of its chunks weren't embedded yet"). A
  check runs for at most 5 minutes
  (`memrepo.CheckTimeout`): on a busy host the model embeds one text at a time beside the
  background worker, and past that the check fails with 503 and says why. A check waiting for
  another one of the same teammate, or running, ends when its request does. The old rows stay
  archived for one release; moving back restores them.

## Suggestions

Consolidation proposes two things and never applies them. They are rows of `suggestions`
(`029_memory_consolidation.sql`), listed on the memory page of the scope they are about, and
the user accepts or dismisses each one. A fact has at most one suggestion of each kind, so a
decided one is never made again.

- **Promote** (teammate scopes only). A teammate fact that recurs: learned at least 3 times
  (`support_count`), or, when a dream first sees it, a near-duplicate in another teammate's
  scope. Not suggested when shared memory has a near-duplicate. Accepting proposes the fact
  through the `memory.share` approval of `POST facts/{id}/promote`, so the inbox still decides.
  The data model has no sandbox scope, so there is no sandbox-to-teammate suggestion.
- **Core page** (any scope). A fact that sessions had injected (a recall) in at least 5
  different sessions within 30 days, whose entity page exists and is not a core page yet.
  Accepting makes that page a core page if the scope's core budget has room; if not, the
  suggestion stays open and the response says why. Counts come from the session log, so
  they are what sessions actually received.

Dreams open suggestions: after new facts, nightly, or on "Tidy now" (the UI calls a dream tidying). Each run also notes
how many it opened (`suggested`).

## Many memories removed

A teammate corrects and forgets facts on its own, and, with its
[memory in the repository](#memory-in-the-repository), deletes lines and pages by a push. When
it removes much at once, Studio warns you: Home, and the teammate's Memory, say how many facts
and pages went and how many are left. **Review** lists them, with **Bring back** for one,
**Bring all back** and **Leave them removed**. The warning stays until you answer.

It takes 10 or more within 24 hours, or 5 or more when that is a quarter or more of the
teammate's memory (`internal/memory/removals.go`). What doesn't count:

- a fact said in other words, or two made one, in the commit that drops the old line, and a page
  moved to another name;
- a fact that is back, also as another with the same words;
- what the [dream](#consolidation) tidies, and what you remove yourself.

A removed fact is retracted, never deleted, so bringing it back makes its row active again, with
its age, support and tier. Of a removed page Studio keeps the row and its timeline, and a page
comes back with the facts that left with it, each where it stood; one that lives on elsewhere or
in other words doesn't. Nothing is read from the repository's history, where
a teammate could have written that something was your word. With memory in the repository, what
comes back is a commit by you; a fact whose page is gone goes to the inbox. Removals are kept for
90 days (`memory_removals`). After a move of the memory into the repository or back, the warning
covers only what was removed where the memory lives now.

## Export and import

A scope exports as one markdown file (`GET export?scope=`; the memory page downloads it).
It begins with front matter (`studio-memory: 1`, the scope and the export time). Then comes
a section per page, core pages first, and one per active fact. A section has front matter of
its own, and its body is given by a byte count (`bytes`), so text inside a body can never
pass for structure:

    ---
    studio-memory: 1
    scope: shared
    exported: 2026-10-13T09:00:00Z
    ---

    ## page project/api
    ---
    title: API
    kind: project
    core: true
    tier: user
    bytes: 26
    ---
    Deployed with make ship.

    ## fact
    ---
    kind: decision
    tier: user
    observed: 2026-09-02
    entities: ["project/api"]
    attribute: deploy.command
    context:
    bytes: 26
    ---
    Ship with make ship

Not exported: the timeline, superseded, retracted and disputed facts, and IDs.

`POST import` reads a file back into a scope (the memory page has an Import button), at most
2 MiB. The file must be for that scope. Everything is checked before anything is written: the
format version, every key (an unknown one refuses the file), every value, the slugs, kinds,
tiers, contexts and byte counts, and no text may follow a body that is not a section. What is
written gets tier `document` and the evidence "imported from a memory export"; the file's own
tiers are not trusted. A page the scope has under the same slug, or a fact whose text it has
already (ignoring case and spacing), is skipped. A core page that the core budget refuses comes
in as a plain page, and the result says so.

## Quality

`GET quality` counts what is stored, for the whole environment: facts per status, the live
facts that hold in a context, the cached judge verdicts per verdict, conflicts per status,
open suggestions per kind, the latest consolidation run of any scope, and for the last seven
days the agent sessions, the items put into them (context packs and recalls) and the facts
they wrote. The memory page shows them as one line under its header, in plain words ("Used
in prompts this week", "Checked by a second model", "Disagree with each other", "tidied 2 h
ago"), leaving out the zeros; a scope with nothing in it shows only "Nothing remembered yet"
and Teach a fact. The retrieval eval is a test, so
its score is not in the numbers; run it with `go test ./internal/memory -run TestRetrievalEval`.

## In agent sessions

Code: `internal/agentmem` (host), `internal/agentcall` and `internal/agenthook` (guest),
`cmd/studio-agent` (`hook`, `mcp`). Harness wiring is in docs/harnesses.md.

**Identity.** Hooks and tools run `studio-agent`, which sends a call through
`/run/studio-agent/call.sock` to the guest daemon and on over the sandbox's own vsock
channel (stream kind `call`, at most 8 at once, 1 MiB each; calls that can wait on the user,
a credential helper's or a browser action's, have 8 more slots of their own, so they never
hold up the others). Studio takes the sandbox,
environment and teammate from the channel, never from the payload. A teammate reads `shared`
and its own scope and writes only its own; tool arguments with unknown fields are refused.
A sandbox without a teammate gets no memory: hooks answer empty, tools fail.

**Hooks never block.** `studio-agent hook <event> --harness <h>` reads at most 1 MiB of
stdin, answers within 5 s (2.5 s at session end) and on any failure prints the neutral
answer (`{}`) and exits 0. The tool events, which carry no memory, read up to 16 MiB and
answer within 2 s ([host sleep notes](harnesses.md#host-sleep-notes)).

- *Session start* (also clear and compact) injects a context pack of at most 12 000
  characters inside `<studio-memory>` tags: first, when the teammate's check-ins are off and
  it has tasks without a schedule that aren't done, a "Your tasks" line saying nothing starts
  work on them by itself (`tasks.NoPickup`); core pages (teammate, then shared), "Pages in
  memory" (the other pages' slugs and titles, at most 1500 characters, then "and N more"), the project
  page for the repository's normalized git remote (`project/<host/owner/repo>`, then
  `project/<repo>`, teammate scope first), the summaries of the teammate's 3 latest other
  sessions with their date and sandbox, shared facts
  other teammates changed since the teammate's previous session (or the last 7 days, at most
  10), and up to 5 open conflicts that touch them or the teammate's own facts. The soul is not
  in it: it is in the harness's instructions file ([harnesses.md](harnesses.md#files)).
- *Resume* (Claude Code's `--resume`, Codex's resume, a chat coming back after it went idle)
  of a session that already got a pack sends only what changed since that pack, as a "Memory
  update" in the same tags: core and project pages edited since, pages created since, shared
  facts changed since, and sessions and open conflicts the session wasn't given yet; nothing
  when nothing changed. The pack is still in the resumed transcript, so sending it again only
  doubled it. When the session got that pack is the newest `context` row of its session log,
  so this holds across Studio restarts. A resume of a session with no pack in the log (it
  started before Studio knew it, or its log was pruned) gets the whole pack, and so does
  OpenCode's: its plugin keeps the pack in the system prompt, which a restarted OpenCode
  builds anew. Within one OpenCode process the pack stays the same from request to request,
  so the provider's prompt cache holds; it changes only after a compaction.
- *Prompt* runs hybrid search and injects at most 5 hits, about 500 tokens (2000
  characters), each with similarity ≥ 0.45 or at least 2 matching prompt words, and none
  already given to the session. Claude Code and Codex put it next to the prompt. OpenCode's
  plugin does too: on OpenCode 1.x as a synthetic text part of the user's message, on
  OpenCode 2 in the message's metadata, which the plugin's `context` hook adds to that
  message on every request. It used to go into the system prompt, where it changed the
  prompt with every prompt and was gone again by the next one.
- *Pre-compact, stop, session end* send the transcript delta for extraction. The guest
  keeps a per-session offset (`~/.local/state/studio-agent/transcripts.json`) that moves
  only when Studio accepted the delta. It reads only regular files under the harness's
  state dirs, only complete lines, at most 256 KiB at a time, and condenses them to user and
  assistant text (64 KiB), without tool calls or anything in `<studio-memory>` tags. A stop
  sends only after 2 minutes and 1 KiB of new text; pre-compact and session end always do.
  A stop without one still reaches Studio bare, for [host sleep notes](harnesses.md#host-sleep-notes),
  and stops there.
  A session that is one of the sandbox's chats sends nothing: Studio extracts the chat
  itself (below), since its ACP agent never ends a session the way a terminal does.

A teammate's *Learn from its chats* switch (Knowledge → Memory in its settings, `PUT
teammates/{id}/memory`, migration `064_teammate_memory.sql`) turns extraction off for its
sessions and chats alike: the delta is accepted and logged as skipped, not counted with the
failed runs. Facts it is asked to remember (the `remember` tool) and the ones the user adds
still land.

Every injection and write goes to the session log (migration `015_memory_sessions.sql`)
with the item, its score and why: the search explanation plus the threshold it passed, or
the extraction's model, tokens, cost and any rejection. The log keeps 90 days, and so do the
sessions, except each teammate's three newest with a summary, which its next session's
context still names; the judge's cached verdicts and rejections keep 90 days too, and only
those of the current prompt. `RunDreams` prunes them once an hour.

**Chats.** When a chat goes idle (a turn ended, or it came back from the terminal), Studio
waits 3 minutes; another turn moves that out. Then it condenses the chat's items after its
cursor (`chats.memory_seq`, migration `034_session_summaries.sql`) the way the guest condenses
a transcript: user and agent text, and one `[tool] <title>` line per tool call, without
thoughts or tool output, the last 64 KiB of at most the newest 500 items, so a long stretch
is read in bounded memory. Less than 200 characters waits for more if the user said
something, and is passed over otherwise. The memory session is the chat's harness session
(its hooks name it too), or `chat-<id>` before it has one. A check-in's or a scheduled run's
chat of its own is not extracted; a task's or the check-in thread is, without the runs' turns
([teammates](teammates.md#the-tasks-thread)).

**Catching up on chats.** The cursor moves once the turns were read: after the call, after
an answer that was rejected, or when there is nothing to read (no teammate, no provider or
utility model). It moves too when the answer came but a fact of it couldn't be saved: the
other facts are still saved, on their own 30-second deadline after the call's, and the log
names the failure; reading the turns again would learn the saved facts a second time. Only
Studio stopping while the answer is saved leaves the cursor, so its next start reads the turns
again rather than skip the facts it didn't get to.
What wasn't read is read later (`chats.memory_retry_at` and
`memory_attempts`, migration `041_chat_memory_retry.sql`):

- A failed call (an error, a timeout, a utility VM that didn't start) is tried again after 15
  minutes, then after an hour, and given up after the third failure: the cursor moves past
  those turns and the log says so.
- A run over the daily budget waits for the next UTC day and doesn't count as a failure.
- A stretch too short to extract waits 6 hours, or for the chat's next idle.
- A subscription's utility VM that is stopped isn't started while the host has less than
  1.5 GiB available (`MemAvailable`); the run is no call, isn't charged, and waits for the
  next sweep. A running utility VM still takes calls. A hook's transcript is dropped
  then, as on any failed call.

Every 15 minutes, and 3 minutes after Studio starts, a sweep picks up to 4 chats the timers
missed or that are due again: idle for 3 minutes, changed within the last 7 days, with items
after their cursor and not put off, the oldest first. They run on the one extraction worker
between hook jobs, so at most one extraction and one utility VM for it are in memory at a time.
A chat whose idle timer finds the queue full is left to the sweep.

**Session summaries.** Each extraction also returns `summary`: the session so far in at most
400 characters (cut at 600), updated from the previous summary, which the prompt includes.
It is stored on the session (`summary`, `summary_at`); one that looks like a credential is
dropped. Session-start packs show the latest ones, so a teammate knows what it did last and
where.

**Tools** (`studio-agent mcp`, a stdio MCP server): `memory_search`, `memory_get` (id or
slug), `remember(text, kind, entity?, scope, source?)`, `share(fact_id | text)`,
`correct(fact_id, text)` (a new fact supersedes the old), `forget(fact_id)` (retracts) and
`memory_page(slug, title?, kind?, compiled?, timeline?, scope?)`. The `correct` and `forget`
take only the teammate's own facts. A `remember` with `source: user` is stored as `inferred`:
an agent's word that the user said something proves nothing, and the user tier outranks the
rest. Extraction raises the fact to `user` once it finds the user's own words for it.
`memory_get` adds a page's links and up to 20 backlinks the teammate can read; a search hit
names its entity's page when there is one.

`memory_page` writes a page of the teammate's own scope directly, as tier `inferred` with the
teammate as author, and appends `timeline` as an entry. A shared page, or new compiled truth
for a page the user wrote, becomes a `memory.share` approval with the proposal (`page`: the
new and the previous compiled truth, and the entry), written when approved. Limits: 20
writes per session, compiled truth 8000 characters, an entry 2000; anything like a credential
is refused. `share`, and `remember` with scope
`shared`, create a pending `memory.share` approval with the author; approving it in the
inbox writes the fact to shared memory with that teammate as author, or reinforces a
duplicate. The approval is marked approved in the same transaction as the write: if the
write fails, the decision returns the error, the approval stays pending and can be approved
again. "Promote to shared" on the memory page creates the same approval.

**Extraction.** One host worker (queue of 64; a full queue fails the hook so the guest
resends) calls the provider's utility model directly with the real key from the vault,
which is never logged: `claude-haiku-4-5` for `anthropic_api`, `gpt-6-luna` for
`openai_api` (unconfirmed, S7), the endpoint's model for `openai_compatible`. A subscription's
utility model (`haiku` for a Claude subscription, `gpt-6-luna` for ChatGPT) runs as a one-shot
CLI call in the provider's utility VM instead ([teammates](teammates.md)). The answer must be `{"facts": [...], "summary": "…"}` with at most 20 facts of text,
kind, tier (`user` or `inferred`), entities, attribute and an evidence quote found in the
transcript; one bad fact, an unknown field or anything like a credential rejects the whole
answer. `user` tier stays only if the quote is from a user line. The prompt names the
session's sandbox: a lasting fact about that sandbox (where a repository lives, installed
tools, how to build or test, services and ports) says "In sandbox X, …", since the
teammate's other sandboxes don't have it; preferences, decisions and procedures name none.
The working state of a repository or task (the branch checked out, work committed but not
pushed, open pull requests, progress) is left to the session summary: two sessions' claims
about it contradict each other within hours. Studio drops a `fact` of reach `task` and one
whose text reads as working state (`WorkingState` in `extract.go`: "not pushed",
"uncommitted", "committed on branch …", "ahead of origin", "PR #12 is open", …).

Each fact also has a `reach` (`general`, `project` for its entities, or `task`) and
`reply_to`, the agent's question when the evidence answers one. The transcript keeps the
agent's questions and permission asks with the user's answers. A choice for the task at hand
is no preference: Studio drops a preference or decision of reach `task`, one whose evidence
says it holds for now ("this time", "for now", "today"), and one that answers the agent
(`reply_to`, or a user line right after an assistant line ending in a question) unless the
evidence states a rule ("always", "never", "from now on", "I prefer"); an answer about a
named project stays as a project decision. The prompt asks for such choices as events
instead ("The user chose to defer the fix of the flaky login test."). An answer without
`reach` is judged by its evidence alone. Agents get the same rule for `remember`. Facts go to the teammate's
scope; a fact with the same text, the same attribute and similarity ≥ 0.75, similarity
≥ 0.92 or word overlap ≥ 0.8 reinforces the existing one instead.

**Budget.** Per environment and UTC day: $1.00 for priced models (each call's cost is
estimated before it is made), 200 calls for unpriced ones. Skipped runs are counted. A model's
price is Studio's own (`utilityModelOf`), or the environment's model price when it has one
(`model_prices`, Settings → AI providers → Model prices, or `pricing.yaml` of its repository):
`agentmem.Priced` overlays it for an API's or an OpenAI-compatible endpoint's model, which then
counts by cost; a subscription's stays capped by calls. Lead's limit counts the same way. A
price is at least $0.01 per million tokens, a call with tokens costs at least one micro-dollar
(the cost is rounded up), and a priced model keeps a call cap as well, 20 times the unpriced one
(4,000 calls a day here, 1,200 for Lead): a price far too low, a typo, can't make calls free and
unlimited.

## Consolidation

Code: `internal/agentmem/dream.go` (the job) and `internal/memory/consolidate.go`
(merge, supersede, compiled truth).

**Triggers.** A scheduler checks every minute: a scope with 25 new facts since its last
finished run, a scope with new facts after 03:00 local time that has not run since, and
any interrupted run. Automatic runs of one scope are at least an hour apart. "Tidy now"
(`POST dream`) starts one at once. One dream per scope runs at a time (an in-process lock
plus a unique index on running rows). A teammate whose *Tidy every night* switch is off
gets no automatic runs, on either trigger; one already running finishes, and Tidy now still
works.

**A run** covers the facts created between the end of the last finished run and now (both
ends included); a teammate's run also takes new shared facts.

0. Tidy: every fact of kind `fact` in the scope that reads as working state (see
   extraction) is retracted, which closes its conflicts (the run's `forgotten` count). The
   tier doesn't keep one: what the user said in a session about a branch is just as stale an
   hour later, and nothing newer ever replaces it, since extraction drops such facts. Only a
   fact whose text the user wrote in Studio stays: one with a `user` source that has no
   session and no author (the memory page, or a conflict's `edit` or rewrite). An open
   conflict without an approval, as when a run stopped between the two writes, gets one.
1. Dedupe: near-duplicates in one scope (same normalized text, or the same kind with word
   overlap ≥ 0.8 for the same attribute, ≥ 0.9 otherwise) are merged into the older fact:
   sources and timeline move over, support adds up, the better tier stays.
2. Pairs: each new fact against up to 8 related active facts (same attribute or a shared
   entity) of its scope and shared; new shared facts against the teammate's facts. At most
   100 pairs per run; pairs with a conflict are skipped.
3. Judge: the teammate's utility model, as for extraction, including a subscription's
   through its utility VM. The judge sees each fact's context, if it has one. Shared memory uses the teammate that has had a
   utility model the longest. Studio does not record when a teammate's provider was set, so
   that is the oldest teammate whose provider has one (by creation time, then ID); there is
   no fallback to another teammate if its key or client fails. The run records the teammate,
   `GET usage` reports it as `sharedJudge`, and the memory page shows "Consolidated with
   <teammate>'s model" on the shared scope. Calls count against the environment's daily
   budget, which extraction shares; there is no per-teammate budget. The answer must be
   `{"verdict", "reason"}` with a verdict of `no_conflict`, `duplicate`, `supersedes`,
   `contradiction` or `context_dependent`; `supersedes` needs B observed after A. Only
   `context_dependent` may also carry `contextA` and `contextB`: the context each fact holds
   in, if one does (at least one is needed). The prompt says that a fact the user stated is
   superseded only when B says the thing itself changed (an upgrade, a move, a new value);
   B claiming otherwise is a contradiction. Anything else is counted as rejected and
   changes nothing. Valid verdicts are cached per pair (with the contexts the judge saw),
   model and prompt version. Rejections are counted the same way
   (`077_memory_judge_rejections.sql`): a later run asks again, as a malformed answer can be
   a one-off, but after two rejections the pair is left as it is and counted as cached,
   until the model, the prompt or one of the facts changes.
4. Apply: `duplicate` merges (same scope and context). `supersedes` applies by itself, with
   a timeline entry on the entity page, when B is in A's scope or shared (a teammate fact
   never replaces a shared one) and B may replace A (`replaces` in `dream.go`):
   - Facts and events say how things are or went, and things change. When both are facts
     or events, B replaces A whatever their tiers, so a port, a version or a host the user
     once mentioned doesn't come back to the user each time it changes.
   - Preferences, decisions and procedures say what the user wants and how work is done.
     B replaces A only with at least A's tier, so what the user said keeps winning over
     what an agent inferred; a newer inferred preference is a conflict
     (`temporal_supersession`) for the user.

   Otherwise, and for every `contradiction`, a conflict opens with a `memory.conflict`
   approval in the inbox. Dismissing the approval only hides it; the conflict stays open until resolved on the
   memory page. A fact that repeats a disputed one reinforces it, as for an active one,
   instead of adding a copy the judge would pair again. `context_dependent` opens nothing: both facts stay active, and each fact
   that holds in a context only gets that context (`context`, a timeline entry that names it
   but not the fact's text). A fact keeps a context it already has.
5. Suggestions: see [Suggestions](#suggestions).
6. Compiled truth: the touched entities' pages (`<entity>` or `topic/<entity>`, created at
   two facts) get a regenerated block between `<!-- studio:compiled -->` markers; text the
   user wrote outside it stays. A core page that would exceed the core budget keeps its old
   text and the run notes it.

Runs record their window, trigger, status (`running`, `done`, `stopped`, `failed`), stats
(facts, pairs, judged, cached, rejected, merged, superseded, conflicts, pages, tokens,
cost, model and teammate) and a note. An exhausted budget or the pair limit stops a run cleanly; the next run
covers the same window again, and cached verdicts make that cheap. A run interrupted by a
shutdown stays `running` and resumes; every step is idempotent.
