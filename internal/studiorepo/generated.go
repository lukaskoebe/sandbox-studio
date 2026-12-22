package studiorepo

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/artifacts"
)

// Studio is the committer of what Studio writes: the generated files, and later the copies
// from the environment and the migrations.
var Studio = object.Signature{Name: "Studio", Email: "studio@studio.internal"}

// Branch is the repository's main branch.
const Branch = "main"

// Files are the files Studio generates for a teammate's repository, by path.
func Files(teammate string) map[string][]byte {
	files := map[string][]byte{
		"README.md":           []byte(rootReadme(teammate)),
		".gitignore":          []byte("# Written by Studio: live/ is in your checkout, never in history.\n/live/\n"),
		".studio/schema.yaml": []byte(fmt.Sprintf("# Written by Studio: the version of this repository's layout and formats.\nlayout: %d\n", SchemaVersion)),
	}
	for _, dir := range readmeDirs() {
		files[dir+"/README.md"] = []byte(dirReadme(dir))
	}
	return files
}

func rootReadme(teammate string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s's Studio repository\n\n", teammate)
	b.WriteString(`This repository is yours: notes, reports, projects and, once the user moves them here, your
memory, settings, tasks and schedules. Studio keeps it and checks every push before your branch moves.
Commit and push to keep something; a push Studio refuses says why, line by line, as
` + "`remote:`" + ` lines. ` + "`studio lint`" + ` runs the same checks before you commit, and the clone's
pre-push hook runs it for you. The user sees these files in Studio, reports rendered.

Studio writes this file. Every folder you write in has a README.md that says what goes there.

## Where things go

| Path | Who changes it | What |
|---|---|---|
`)
	for _, t := range Layout {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", t.Match, who(t.Class), t.About)
	}
	b.WriteString(`
` + "`<date>`" + ` is a day, yyyy-mm-dd; ` + "`<name>`" + ` a name of letters, digits, dots, dashes and
underscores. A path that isn't in the table has no place here: put work of your own in
` + "`projects/<name>/`" + `, a one-off result in ` + "`one-time/<yyyy-mm-dd>/`" + `.

## Pushing

- ` + "`git add -A && git commit -m \"…\" && git push`" + ` saves your work. Commit as yourself: Studio
  takes only commits authored with your own git identity.
- Studio commits here too. When main moved since you pulled and your push changes other files,
  Studio merges it (a merge commit by Studio); ` + "`git pull`" + ` brings that back. When both change
  the same file, the push is refused: ` + "`git pull --rebase`" + `, then push again.
- No branch is ever force-pushed or deleted. Branch names are lower case, and a push of several
  branches is all or nothing.
- Git says ` + "`* [new branch]`" + ` for every push: Studio doesn't show a push its branches, so that
  one behind main still reaches it. For that reason a commit pushed by its hash names the branch
  in full: ` + "`git push origin <commit>:refs/heads/main`" + `.
- At the end of each turn, what you changed and didn't push is saved to the branch
  ` + "`wip/<chat>`" + `, never to main. Commit and push to main what you mean to keep.
- Removing a file other files link to: push with ` + "`git push -o mark-stale`" + `, and Studio marks
  those links ` + "`\"stale since <commit>: … removed\"`" + ` instead of refusing. When a link
  check is wrong, ` + "`git push -o skip=link`" + ` (or ` + "`skip=size`" + `) lets the push past it.

## The checks

- **layout**: a file goes where the table says.
- **generated**: files Studio writes, such as every README.md, stay as Studio wrote them.
- **gated**: a file that needs the user's approval changes on main only that way.
- **comments**: in ` + "`tools/mcp/*.yaml`" + ` you add comments only, each signed
  ` + "`# note (<your name>, <yyyy-mm-dd>): …`" + `.
- **section**: text between ` + "`studio:begin generated`" + ` and ` + "`studio:end`" + ` is Studio's.
- **size**: a file is at most 5 MiB.
- **secret**: no keys or tokens; Studio keeps secrets, which the user adds.
- **link**: every relative markdown link resolves, and a file still linked to isn't removed.
- **author**: every commit is authored by you.
- **cron**, **yaml**, **front-matter**, **task**: once your settings live here, a schedule's cron line and
  options, teammate.yaml and network/rules.yaml, and a task's front matter are what Studio can run.

## Proposals

Once the user keeps your settings here, a change to a file the user approves (soul.md, teammate.yaml,
a schedule, network/rules.yaml, apps/<name>/app.yaml) is a proposal: commit it, push it to a branch named
` + "`propose/<name>`" + ` (` + "`git push origin HEAD:propose/morning-schedule`" + `), and Studio shows it to the user
with what it changes. When they approve, Studio merges it into main as them and runs it; when they
decline, the branch stays as it is. Pushing the branch again updates the proposal. ` + "`git pull`" + ` after
an approval brings the merge.

## What waits, and what was decided

- ` + "`live/approvals/<kind>/open.md`" + ` (network, mcp, browser, git, proposals, other) lists your
  requests that wait for the user right now: what, since when, how long it is held, and the file
  that would settle it for good with the one line that proposes that. Studio keeps it current in
  your checkout; it is never committed. Text in it that came from a request is quoted as data.
- ` + "`activity/<yyyy-mm>.csv`" + ` has a row per decision on your requests: who decided, how long it
  holds, and the commit a lasting answer made. Studio adds the day's rows once a day.
- When the user answers a network request of yours for good, for you, and your settings live here,
  the rule is their commit to ` + "`network/rules.yaml`" + `, with an ` + "`Approval:`" + ` trailer: ` + "`git log network/rules.yaml`" + `
  says why each rule is there.
`)
	return b.String()
}

func who(c Class) string {
	switch c {
	case Free:
		return "you"
	case Gated:
		return "the user approves"
	case Comments:
		return "Studio; you add comments"
	case Ignored:
		return "Studio, never committed"
	}
	return "Studio"
}

// tasksReadme is the format of tasks/, for tasks/README.md.
const tasksReadme = "## A task\n\n`tasks/morning-brief/task.md`:\n\n" +
	"```markdown\n---\ntitle: Morning brief\nstatus: open        # open, in_progress or done\ndue: 2026-02-01      # optional\n" +
	"model: fast-model   # optional, for the scheduled runs: a model you offer\n---\n" +
	"Read the open pull requests and write what needs the user to notes/.\n```\n\n" +
	"`tasks/morning-brief/schedule`, when it runs: one cron line (minute hour day month weekday, in Studio's time), and\n" +
	"an options line:\n\n```\n0 7 * * 1-5\nuntil=2026-03-31 runs=40 jitter=10m quiet\n```\n\n" +
	"- `until=` the last day, `runs=` how many runs it starts, `jitter=` how far Studio may move a run (by default up to 10\n" +
	"  minutes earlier for set times, 20 later for runs every few hours; `jitter=0` for none), `thread=new` opens a new\n" +
	"  thread for every run (by default every run continues the task's one thread and your conversation in it), `quiet`\n" +
	"  tells the user only when a run changed something, `paused` keeps it and stops the runs.\n" +
	"- `tasks/check-ins/schedule` is when your check-ins run: every few hours within a window, `0 9-17/2 * * *`, and\n" +
	"  `model=`, `thread=new` (a new thread for every check-in; by default they continue your check-in thread) and `quiet`\n" +
	"  on the options line. No file, no check-ins.\n" +
	"- A run's notes go in `tasks/<name>/notes/<yyyy-mm-dd>.md`. Link to other files with relative links; Studio checks\n" +
	"  that they resolve.\n\n" +
	"Once the user keeps your settings here, Studio runs what these files say: a push that adds or changes a task.md\n" +
	"adds or changes the task (a finished one is status: done; tasks aren't removed). A schedule, and the title and brief of a\n" +
	"task the user made, change only with the user's approval (its status and due, and your own tasks, are yours): push it to a branch\n" +
	"`propose/<name>` (`git push origin HEAD:propose/morning-brief`) and Studio shows it to them as a proposal; when they\n" +
	"approve, Studio merges it into main. Until then these files are notes, and tasks and schedules are `studio task …`.\n"

// appsReadme is the format of apps/, for apps/README.md.
var appsReadme = "An app is a small tool the user opens from Studio's Apps page: a page of this repository, or a program in your\n" +
	"computer that serves one. The user approves adding or changing an app; its page, its code and its job\n" +
	"are yours to improve at any time.\n\n" +
	"## An app that is a page\n\n`apps/price-watch/app.yaml`:\n\n" +
	"```yaml\ntitle: Price watch\nicon: chart\npage: projects/price-watch/index.html\n```\n\n" +
	"Studio shows the page as main has it, with the rules of an artifact (projects/README.md): no network, nothing kept.\n" +
	"Keep its data in a file beside it and push that; it needs no computer, so it opens at once, also on the user's phone.\n\n" +
	"## An app with a server\n\n" +
	"```yaml\ntitle: Price watch\nicon: chart\nserve:\n  job: price-watch       # jobs/price-watch.yaml\n" +
	"  start: on-open         # or keep: runs for as long as your computer does\n  idle-stop: 30m         # on-open: stops after this long without use\n```\n\n" +
	"`jobs/price-watch.yaml`, which needs no approval:\n\n" +
	"```yaml\ncommand: python3 serve.py\ndir: ~/studio/projects/price-watch\nport: 8000\nrestart: on-failure     # never, on-failure or always\nmax-retries: 5\n```\n\n" +
	"Opening it starts your computer and the job. Serve on 127.0.0.1, write data to a file so that a restart loses\n" +
	"nothing, and ask for no sign-in: only the user reaches it. `studio app list` says whether it runs, `studio job logs <job>`\n" +
	"what it printed. On the user's phone its scripts have no document.cookie and no service worker: use localStorage.\n\n" +
	"The icons: " + strings.Join(agentproto.AppIcons, ", ") + ".\n\n" +
	"Once the user keeps your settings here, Studio reads these files. Until then `studio app propose` is the way, and they are notes.\n"

// memoryReadme is the format of memory/ (internal/memfile), for memory/README.md.
const memoryReadme = "Once the user moves your memory here (your settings, Knowledge), these files are your memory:\n" +
	"Studio reads them after every push, search and your session's context come from them, and ~/memory\n" +
	"points here. Until then they are notes of your own, and your memory is the memory tools.\n\n" +
	"## A page\n\n`memory/project/shop-api.md`:\n\n" +
	"```markdown\n---\ntitle: Shop API\nkind: project        # person, project, topic, procedure or teammate-self\ncore: true           # in every session; core pages share 4000 characters\n---\n" +
	"The public API of the shop, in [the shop repository](../topic/shop-repo.md).\n\n" +
	"- Deploy with make ship <!-- kind=procedure source=verified observed=2026-01-31 -->\n" +
	"- The staging port is 8080 <!-- kind=fact context=staging -->\n\n" +
	"## Timeline\n\n- 2026-01-31: Moved to the new cluster.\n```\n\n" +
	"- The front matter has `title` and `kind`, and may have `core` and `source`.\n" +
	"- What holds now comes first, any markdown. A list item or a paragraph that ends in a mark,\n" +
	"  `<!-- key=value … -->`, is a fact. The keys: `kind` (preference, decision, fact, procedure, event),\n" +
	"  `source` (verified when you checked it; user is Studio's to give), `observed`, `valid-from` and\n" +
	"  `valid-until` (days), `context` (where it holds, quoted when it has a space), `entity`\n" +
	"  (comma-separated) and `attr`. A value left out is the default: kind=fact, today.\n" +
	"- `## Timeline` holds dated entries, `- 2026-01-31: what happened`, oldest first.\n" +
	"- Link pages with relative links, `[deploys](../topic/deploys.md)`; `[[topic/deploys]]` works too.\n\n" +
	"## The inbox\n\n`memory/inbox.md`: facts no page holds yet, one list item each, mark optional:\n\n" +
	"```sh\necho '- The office closes at six <!-- kind=fact -->' >> memory/inbox.md\n```\n\n" +
	"Removing a line forgets it; changing it corrects it; git keeps what it said. Studio Memory commits what\n" +
	"your sessions taught and what tidying changed, and files the inbox's facts onto a page once it has one.\n" +
	"`memory/shared/` is the memory every teammate shares, a copy Studio writes: `studio memory share` proposes\n" +
	"a fact for it.\n"

// artifactsReadme is what the READMEs of one-time/ and projects/ say about artifacts: how
// Studio shows them, and how to write a page for it.
func artifactsReadme() string {
	var b strings.Builder
	b.WriteString("## Artifacts\n\n" +
		"Studio shows the pages, markdown, SVG, pictures, CSV tables and JSON in one-time/ and projects/ rendered, as\n" +
		"artifacts the user opens beside the chat; every commit that changes one is a version they can compare.\n" +
		"Give a page a `<title>` (markdown a first heading): Studio lists it by that.\n\n" +
		"Write a page as one self-contained HTML file: no CDN and no other address on the internet, as the page\n" +
		"has no network. Keep its data in the file, or in a file beside it that it `fetch()`es by a relative path.\n" +
		"Its scripts run, but it can't reach the internet, Studio or your computer, nor keep anything; a link\n" +
		"out asks the user first. Studio serves its look and a few libraries to link, all optional:\n\n" +
		"```html\n" +
		"<link rel=\"stylesheet\" href=\"/_studio/theme.v1.css\">\n" +
		"<link rel=\"stylesheet\" href=\"/_studio/base.v1.css\">\n" +
		"<script src=\"/_studio/" + artifacts.Libraries[0].File + "\"></script>\n" +
		"<script src=\"/_studio/charts.v1.js\"></script>\n" +
		"```\n\n" +
		"- `theme.v1.css`: Studio's colours and fonts as variables, light and dark as the user's Studio is:\n" +
		"  `--bg`, `--fg`, `--muted-fg`, `--card`, `--muted`, `--border`, `--primary`, `--good`, `--warning`,\n" +
		"  `--critical`, `--chart-1` to `--chart-8` (series colours, in that order), `--font-sans`, `--font-mono`, `--radius`.\n" +
		"- `base.v1.css`: plain styles for headings, text, tables, code, details and form controls, and the classes\n" +
		"  `stats` with `stat` (number tiles: `<span>` label, `<b>` value, `<small>` note), `callout` (with `good`,\n" +
		"  `warning` or `critical`), `grid` and `chart` (a box with a height for a canvas).\n" +
		"- `charts.v1.js`, after a library: Chart.js's and Mermaid's colours, fonts and grid from the theme.\n")
	for _, l := range artifacts.Libraries {
		fmt.Fprintf(&b, "- `/_studio/%s`: %s %s (%s), `window.%s`: %s.\n", l.File, l.Name, l.Version, l.License, l.Global, l.About)
	}
	b.WriteString("\nThe push's link check reads a page's relative `href` and `src` too, and these `/_studio/` names.\n")
	return b.String()
}

func dirReadme(dir string) string {
	var b strings.Builder
	r := readmeOf(dir)
	fmt.Fprintf(&b, "# %s/\n\nStudio writes this file. %s\n\n", dir, r.Intro)
	for _, t := range Layout {
		if strings.HasPrefix(t.Match, dir+"/") && t.Match != "*/README.md" {
			fmt.Fprintf(&b, "- `%s` (%s): %s.\n", t.Match, who(t.Class), t.About)
		}
	}
	if r.More != "" {
		b.WriteString("\n" + r.More)
	}
	if dir == "one-time" || dir == "projects" {
		b.WriteString("\n" + artifactsReadme())
	}
	b.WriteString("\nSave with `git add -A && git commit -m \"…\" && git push`; `studio lint` checks first. README.md at the top has the rules.\n")
	return b.String()
}

// Init creates the bare repository at dir with Studio's first commit on main: the README.md
// files, .gitignore and .studio/schema.yaml. An existing repository at dir is left as it is.
func Init(dir, teammate string, now time.Time) (*git.Repository, error) {
	if r, err := git.PlainOpen(dir); err == nil {
		return r, nil
	} else if !errors.Is(err, git.ErrRepositoryNotExists) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	// Made beside its place and moved there whole, so a reader never finds half a repository.
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".init-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	r, err := git.PlainInit(tmp, true)
	if err != nil {
		return nil, err
	}
	if err := r.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName(Branch))); err != nil {
		return nil, err
	}
	sig := Studio
	sig.When = now
	h, err := CommitFiles(r.Storer, plumbing.ZeroHash, Files(teammate), sig, "Start the Studio repository")
	if err != nil {
		return nil, err
	}
	if err := r.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(Branch), h)); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return nil, err
	}
	return git.PlainOpen(dir)
}

// CommitFiles writes a commit of files (path → contents) on top of parent's tree (none when
// zero) as sig, and returns it. A nil content removes the file. A file it rewrites keeps its
// mode.
func CommitFiles(s storage.Storer, parent plumbing.Hash, files map[string][]byte, sig object.Signature, message string) (plumbing.Hash, error) {
	all := map[string]entry{}
	var parents []plumbing.Hash
	if !parent.IsZero() {
		c, err := object.GetCommit(s, parent)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		t, err := c.Tree()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		if all, err = flatten(t); err != nil {
			return plumbing.ZeroHash, err
		}
		parents = []plumbing.Hash{parent}
	}
	for p, content := range files {
		if content == nil {
			delete(all, p)
			continue
		}
		h, err := writeBlob(s, content)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		mode := filemode.Regular
		if e, ok := all[p]; ok && e.mode == filemode.Executable {
			mode = e.mode
		}
		all[p] = entry{h, mode}
	}
	root, err := writeTree(s, "", all)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return writeCommit(s, &object.Commit{Author: sig, Committer: sig, Message: message + "\n", TreeHash: root, ParentHashes: parents})
}

func writeBlob(s storage.Storer, content []byte) (plumbing.Hash, error) {
	obj := s.NewEncodedObject()
	obj.SetType(plumbing.BlobObject)
	w, err := obj.Writer()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if _, err := w.Write(content); err != nil {
		return plumbing.ZeroHash, err
	}
	if err := w.Close(); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.SetEncodedObject(obj)
}

func writeCommit(s storage.Storer, c *object.Commit) (plumbing.Hash, error) {
	obj := s.NewEncodedObject()
	if err := c.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.SetEncodedObject(obj)
}

// entry is a file of a tree: its blob, or a submodule's commit, and its mode.
type entry struct {
	hash plumbing.Hash
	mode filemode.FileMode
}

// flatten lists every file of t, folders left out, by path.
func flatten(t *object.Tree) (map[string]entry, error) {
	out := map[string]entry{}
	if t == nil {
		return out, nil
	}
	w := object.NewTreeWalker(t, true, nil)
	defer w.Close()
	for {
		name, e, err := w.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if e.Mode != filemode.Dir {
			out[name] = entry{e.Hash, e.Mode}
		}
	}
}

// writeTree writes the tree of folder dir ("" for the top) out of files under it.
func writeTree(s storage.Storer, dir string, files map[string]entry) (plumbing.Hash, error) {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	blobs := map[string]entry{}
	subdirs := map[string]bool{}
	for p, e := range files {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		if name, _, nested := strings.Cut(rest, "/"); nested {
			subdirs[name] = true
		} else {
			blobs[rest] = e
		}
	}
	var entries []object.TreeEntry
	for name, e := range blobs {
		entries = append(entries, object.TreeEntry{Name: name, Mode: e.mode, Hash: e.hash})
	}
	for name := range subdirs {
		h, err := writeTree(s, prefix+name, files)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: h})
	}
	// git's order: by name, a folder as if its name ended in a slash.
	key := func(e object.TreeEntry) string {
		if e.Mode == filemode.Dir {
			return e.Name + "/"
		}
		return e.Name
	}
	sort.Slice(entries, func(i, j int) bool { return key(entries[i]) < key(entries[j]) })
	entries = slices.Clip(entries)
	t := &object.Tree{Entries: entries}
	obj := s.NewEncodedObject()
	if err := t.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.SetEncodedObject(obj)
}
