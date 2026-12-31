package studiorepo

import (
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"
)

func TestScratchAreaLayout(t *testing.T) {
	tr := newRepo(t)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{
		"one-time/2026-12-12/report.md":           "# Report\n",
		"one-time/2026-12-12/charts/a.svg":        "<svg/>",
		"projects/price-watch/scrape.py":          "print(1)\n",
		"projects/price-watch/README.md":          "# Price watch\n",
		"tasks/morning-brief/notes/2026-12-12.md": "- done\n",
	})))
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"one-time/report.md": "x"})),
		"one-time/report.md: error[layout]: a one-off result goes in a folder per day: one-time/<yyyy-mm-dd>/report.md")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"one-time/2026-02-30/report.md": "x"})),
		"one-time/2026-02-30/report.md: error[layout]: 2026-02-30 is not a day")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"projects/notes.md": "x"})),
		"projects/notes.md: error[layout]: a project is a folder: projects/<name>/notes.md")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tasks/brief/notes/monday.md": "x"})),
		"tasks/brief/notes/monday.md: error[layout]: a run's notes are one file per day: tasks/brief/notes/<yyyy-mm-dd>.md")
	if h := layoutHint("one-time"); !strings.HasPrefix(h, "nothing in the Studio repository goes here") {
		t.Errorf("hint for one-time: %s", h)
	}
}

func TestReadmes(t *testing.T) {
	files := Files("Iris")
	for _, dir := range readmeDirs() {
		s := string(files[dir+"/README.md"])
		if !strings.Contains(s, "Studio writes this file.") || !strings.Contains(s, "git push") {
			t.Errorf("%s/README.md:\n%s", dir, s)
		}
	}
	if s := string(files["one-time/README.md"]); !strings.Contains(s, "`one-time/<date>/**` (you)") || !strings.Contains(s, "![Build times](build-times.png)") {
		t.Errorf("one-time/README.md:\n%s", s)
	}
	root := string(files["README.md"])
	for _, want := range []string{"-o mark-stale", "wip/<chat>", "**author**", "Studio merges it"} {
		if !strings.Contains(root, want) {
			t.Errorf("README.md lacks %q", want)
		}
	}
	// Generated files don't change by themselves: an upgrade commits only what a release changed.
	if string(Files("Iris")["tasks/README.md"]) != string(files["tasks/README.md"]) {
		t.Error("tasks/README.md changes from one call to the next")
	}
}

func TestUpgrade(t *testing.T) {
	r, err := git.Init(memory.NewStorage(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// A phase 0 repository: layout 1, an older README.
	old := Files("Iris")
	old[".studio/schema.yaml"] = []byte("layout: 1\n")
	old["one-time/README.md"] = []byte("# one-time/\n\nold words\n")
	first, err := CommitFiles(r.Storer, plumbing.ZeroHash, old, Studio, "Start")
	if err != nil {
		t.Fatal(err)
	}
	main := plumbing.NewBranchReferenceName(Branch)
	if err := r.Storer.SetReference(plumbing.NewHashReference(main, first)); err != nil {
		t.Fatal(err)
	}
	h, err := Upgrade(r, "Iris", iris.When)
	if err != nil || h.IsZero() {
		t.Fatalf("upgrade: %v, %v", h, err)
	}
	c, _ := r.CommitObject(h)
	if c.Author.Name != "Studio" || !strings.HasPrefix(c.Message, "Studio repository layout 8\n\nLayout 2: one-time/ takes a folder per day") || !strings.Contains(c.Message, "\n\nLayout 3: memory/") {
		t.Errorf("upgrade commit by %s:\n%s", c.Author.Name, c.Message)
	}
	ref, _ := r.Reference(main, false)
	if ref.Hash() != h {
		t.Error("main didn't move")
	}
	if again, err := Upgrade(r, "Iris", iris.When); err != nil || !again.IsZero() {
		t.Errorf("a second upgrade: %v, %v", again, err)
	}
	// A renamed teammate's README is rewritten, as an update.
	h, _ = Upgrade(r, "Juno", iris.When)
	c, _ = r.CommitObject(h)
	if !strings.HasPrefix(c.Message, "Update the files Studio writes\n\nREADME.md") {
		t.Errorf("rename:\n%s", c.Message)
	}
}

func TestAuthor(t *testing.T) {
	tr := newRepo(t)
	push := func(sig object.Signature, authors ...string) []Diagnostic {
		h, err := CommitFiles(tr.r.Storer, tr.tip, map[string][]byte{"memory/x.md": []byte("x\n")}, sig, "x")
		if err != nil {
			t.Fatal(err)
		}
		in, err := PushInput(tr.r, Branch, tr.tip, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		in.Author, in.Authors = "Iris", authors
		return Check(in)
	}
	expect(t, push(iris, "IRIS@example.com"))
	expect(t, push(iris))
	other := object.Signature{Name: "Ada", Email: "ada@example.com", When: iris.When}
	expect(t, push(other, "iris@example.com"),
		"error[author]: authored by Ada <ada@example.com>; commits here are Iris's own, as <iris@example.com>")
	// A teammate that commits as the user may.
	expect(t, push(other, "iris@example.com", "ada@example.com"))
	// It is never skipped.
	h, _ := CommitFiles(tr.r.Storer, tr.tip, map[string][]byte{"memory/x.md": []byte("x\n")}, other, "x")
	in, _ := PushInput(tr.r, Branch, tr.tip, h, nil)
	in.Authors, in.Skip = []string{"iris@example.com"}, []string{CodeAuthor, CodeLink}
	if Errors(Check(in)) != 1 {
		t.Error("skip=author let the push past")
	}
}

func TestSkip(t *testing.T) {
	tr := newRepo(t)
	h := tr.commit(tr.tip, map[string]string{"memory/x.md": "[a](nope.md)\n", "memory/key.md": "sk-abcdefghijklmnopqrstuv\n"})
	in, err := PushInput(tr.r, Branch, tr.tip, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	in.Skip = []string{CodeLink, CodeSecret}
	expect(t, Check(in),
		"memory/key.md:1: error[secret]",
		"memory/x.md:1: warning[link]: nope.md does not exist (pushed past it with -o skip=link)")
}

func TestMarkStale(t *testing.T) {
	tr := newRepo(t)
	tr.land(tr.commit(tr.tip, map[string]string{
		"memory/deploys.md":               "# Deploys\n",
		"memory/inbox.md":                 "- see [deploys](deploys.md) and [again](deploys.md#freeze 'old')\n- `[code](deploys.md)`\n\n[ref]: deploys.md\n",
		"tasks/brief/notes/2026-12-11.md": "Read [the page](../../../memory/deploys.md).\r\n",
	}))
	gone := tr.commit(tr.tip, map[string]string{"memory/deploys.md": "<deleted>", "memory/other.md": "[d](deploys.md)\n"})
	in, err := PushInput(tr.r, Branch, tr.tip, gone, nil)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, Check(in),
		"memory/other.md:1: error[link]: deploys.md does not exist",
		"memory/inbox.md:1: error[link]: links to memory/deploys.md, which this push removes; change the link in the same push, or push with -o mark-stale",
		"memory/inbox.md:4: error[link]",
		"tasks/brief/notes/2026-12-11.md:1: error[link]")
	in.MarkStale = true
	ds := Check(in)
	if Errors(ds) != 0 {
		t.Fatalf("mark-stale:\n%s", lines(ds))
	}
	if !strings.Contains(lines(ds), "memory/inbox.md:1: warning[link]: links to memory/deploys.md, which this push removes; Studio marks the link stale") {
		t.Errorf("mark-stale:\n%s", lines(ds))
	}
	removed := Removed(in, gone.String())
	if removed["memory/deploys.md"] != gone.String()[:10] {
		t.Errorf("removed: %v", removed)
	}
	marks := Relinks(in.Tip, removed)
	if got := RelinkPaths(marks); strings.Join(got, " ") != "memory/inbox.md memory/other.md tasks/brief/notes/2026-12-11.md" {
		t.Fatalf("marked %v", got)
	}
	short := gone.String()[:7]
	want := `- see [deploys](deploys.md "stale since ` + short + `: page removed") and [again](deploys.md#freeze "stale since ` + short + `: page removed")` + "\n- `[code](deploys.md)`\n\n" +
		`[ref]: deploys.md "stale since ` + short + `: page removed"` + "\n"
	if got := string(marks["memory/inbox.md"]); got != want {
		t.Errorf("inbox.md:\n%s\nwant:\n%s", got, want)
	}
	if got := string(marks["tasks/brief/notes/2026-12-11.md"]); !strings.HasSuffix(got, `: page removed").`+"\r\n") {
		t.Errorf("notes lost their line end: %q", got)
	}
	// Marked, the links are warnings, and the push that marks them passes its own checks.
	marked := tr.commitBytes(gone, marks)
	in, _ = PushInput(tr.r, Branch, gone, marked, nil)
	if ds := Check(in); Errors(ds) != 0 {
		t.Errorf("the marks:\n%s", lines(ds))
	}
	// The page is back: the marks come off.
	back := tr.commit(marked, map[string]string{"memory/deploys.md": "# Deploys again\n"})
	in, _ = PushInput(tr.r, Branch, marked, back, nil)
	unmarks := Relinks(in.Tip, nil)
	if got := string(unmarks["memory/inbox.md"]); !strings.HasPrefix(got, "- see [deploys](deploys.md) and [again](deploys.md#freeze)") ||
		!strings.Contains(got, "[ref]: deploys.md\n") {
		t.Errorf("unmarked inbox.md:\n%s", got)
	}
	if len(unmarks) != 3 {
		t.Errorf("unmarked %v", RelinkPaths(unmarks))
	}
}

// commitBytes commits files on top of parent as Iris.
func (tr *testRepo) commitBytes(parent plumbing.Hash, files map[string][]byte) plumbing.Hash {
	tr.t.Helper()
	tr.tick += time.Minute
	sig := iris
	sig.When = iris.When.Add(tr.tick)
	h, err := CommitFiles(tr.r.Storer, parent, files, sig, "change")
	if err != nil {
		tr.t.Fatal(err)
	}
	return h
}

func TestMerge(t *testing.T) {
	tr := newRepo(t)
	base := tr.commit(tr.tip, map[string]string{"memory/a.md": "a\n", "memory/b.md": "b\n", "projects/app/run.sh": "echo\n"})
	studio := Studio
	studio.When = iris.When.Add(time.Hour)
	theirs, err := CommitFiles(tr.r.Storer, base, map[string][]byte{"memory/a.md": []byte("a by Studio\n"), "memory/c.md": []byte("c\n")}, studio, "Memory")
	if err != nil {
		t.Fatal(err)
	}
	ours := tr.commit(base, map[string]string{"memory/b.md": "b by Iris\n", "one-time/2026-12-12/r.md": "[a](../../memory/a.md)\n"})
	m, err := MergeTrees(tr.r, theirs, ours)
	if err != nil || len(m.Overlap) > 0 || m.Tree.IsZero() || m.Base != base || len(m.Since) != 1 {
		t.Fatalf("merge: %+v, %v", m, err)
	}
	if Who(m.Since) != "Studio" {
		t.Errorf("who: %q", Who(m.Since))
	}
	tree, _ := object.GetTree(tr.r.Storer, m.Tree)
	for p, want := range map[string]string{"memory/a.md": "a by Studio\n", "memory/b.md": "b by Iris\n", "memory/c.md": "c\n", "one-time/2026-12-12/r.md": "[a](../../memory/a.md)\n"} {
		f, err := tree.File(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if s, _ := f.Contents(); s != want {
			t.Errorf("%s = %q", p, s)
		}
	}
	in, err := MergeInput(tr.r, Branch, theirs, ours, m.Tree, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Commits) != 1 || len(in.Final) != 2 {
		t.Errorf("merge input: %d commits, final %+v", len(in.Commits), in.Final)
	}
	expect(t, Check(in))
	mc, err := MergeCommit(tr.r, theirs, ours, m.Tree, studio, "Merge")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := tr.r.CommitObject(mc)
	if len(c.ParentHashes) != 2 || c.ParentHashes[0] != theirs {
		t.Errorf("parents %v", c.ParentHashes)
	}

	// The same file changed on both sides, differently: refused. The same change: merged.
	clash := tr.commit(base, map[string]string{"memory/a.md": "a by Iris\n", "memory/c.md": "c\n"})
	m, err = MergeTrees(tr.r, theirs, clash)
	if err != nil || strings.Join(m.Overlap, " ") != "memory/a.md" || !m.Tree.IsZero() {
		t.Fatalf("clash: %+v, %v", m, err)
	}
	// A file where the other side made a folder.
	folder := tr.commit(base, map[string]string{"memory/c.md/x.md": "x\n"})
	if m, _ = MergeTrees(tr.r, theirs, folder); strings.Join(m.Overlap, " ") != "memory/c.md" {
		t.Errorf("file and folder: %+v", m.Overlap)
	}
}

func TestBrowse(t *testing.T) {
	tr := newRepo(t)
	studio := Studio
	studio.When = iris.When.Add(-time.Minute)
	a := tr.commit(tr.tip, map[string]string{"one-time/2026-12-12/report.md": "# One\n"})
	b := tr.commit(a, map[string]string{"memory/x.md": "x\n"})
	sig := iris
	sig.When = iris.When.Add(time.Hour)
	c, err := CommitFiles(tr.r.Storer, b, map[string][]byte{"one-time/2026-12-12/report.md": []byte("# Two\n")}, sig, "Report\n\nMore words.\n\nChat: c-123")
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range map[string]plumbing.Hash{"main": c, "wip/c-123": b, "wip/session-9": a} {
		if err := tr.r.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(name), h)); err != nil {
			t.Fatal(err)
		}
	}
	tip, err := Resolve(tr.r, "")
	if err != nil || tip.Hash != c {
		t.Fatalf("resolve main: %v", err)
	}
	if _, err := Resolve(tr.r, "../x"); err == nil {
		t.Error("a bad ref resolved")
	}
	if at, err := Resolve(tr.r, a.String()); err != nil || at.Hash != a {
		t.Errorf("resolve a hash: %v", err)
	}
	files, truncated, err := List(tr.r.Storer, tip)
	if err != nil || truncated || len(files) != len(Files("Iris"))+2 {
		t.Fatalf("list: %d files, %v, %v", len(files), truncated, err)
	}
	content, size, err := ReadFile(tip, "one-time/2026-12-12/report.md", 1<<20)
	if err != nil || string(content) != "# Two\n" || size != 6 {
		t.Errorf("read: %q %d %v", content, size, err)
	}
	if content, size, _ := ReadFile(tip, "one-time/2026-12-12/report.md", 2); content != nil || size != 6 {
		t.Errorf("read past the limit: %q %d", content, size)
	}
	if _, _, err := ReadFile(tip, "../etc/passwd", 10); err == nil {
		t.Error("read a path out of the repository")
	}

	// A note on c, as a skip leaves.
	notes, old, err := Notes(tr.r.Storer, map[plumbing.Hash]string{c: "Pushed past: link"}, studio)
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.r.Storer.CheckAndSetReference(plumbing.NewHashReference(NotesRef, notes), old); err != nil {
		t.Fatal(err)
	}
	log, more, err := Log(tr.r, tip, "one-time/2026-12-12/report.md", 0, 10)
	if err != nil || more || len(log) != 2 {
		t.Fatalf("log: %+v %v %v", log, more, err)
	}
	if log[0].Hash != c.String() || log[0].Subject != "Report" || log[0].Body != "More words.\n\nChat: c-123" ||
		log[0].Chat != "c-123" || log[0].Note != "Pushed past: link" || log[1].Hash != a.String() {
		t.Errorf("log: %+v", log)
	}
	all, more, _ := Log(tr.r, tip, "", 1, 2)
	if len(all) != 2 || !more || all[0].Hash != b.String() {
		t.Errorf("log of everything: %+v %v", all, more)
	}
	branches, err := Branches(tr.r)
	if err != nil || len(branches) != 3 || branches[0].Name != "main" || branches[1].Chat != "c-123" || branches[1].Ahead != 0 ||
		branches[2].Name != "wip/session-9" || branches[2].Chat != "" {
		t.Errorf("branches: %+v %v", branches, err)
	}
	if Trailer("x\n\nChat: a\nChat: b\n", "chat") != "b" || Trailer("Chat: a", "Chat") != "" {
		t.Error("trailers")
	}
}
