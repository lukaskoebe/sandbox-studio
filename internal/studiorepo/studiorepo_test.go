package studiorepo

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

var iris = object.Signature{Name: "Iris", Email: "iris@example.com", When: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}

// testRepo is a repository in memory with Studio's first commit on main.
type testRepo struct {
	t    testing.TB
	r    *git.Repository
	tip  plumbing.Hash
	tick time.Duration
}

func newRepo(t testing.TB) *testRepo {
	t.Helper()
	r, err := git.Init(memory.NewStorage(), nil)
	if err != nil {
		t.Fatal(err)
	}
	sig := Studio
	sig.When = iris.When.Add(-time.Hour)
	h, err := CommitFiles(r.Storer, plumbing.ZeroHash, Files("Iris"), sig, "Start")
	if err != nil {
		t.Fatal(err)
	}
	return &testRepo{t: t, r: r, tip: h}
}

// commit commits files on top of parent as Iris and returns the commit.
func (tr *testRepo) commit(parent plumbing.Hash, files map[string]string) plumbing.Hash {
	tr.t.Helper()
	tr.tick += time.Minute
	sig := iris
	sig.When = iris.When.Add(tr.tick)
	content := map[string][]byte{}
	for p, c := range files {
		if c == "<deleted>" {
			content[p] = nil
		} else {
			content[p] = []byte(c)
		}
	}
	h, err := CommitFiles(tr.r.Storer, parent, content, sig, "change")
	if err != nil {
		tr.t.Fatal(err)
	}
	return h
}

// land moves main to h, as an accepted push does.
func (tr *testRepo) land(h plumbing.Hash) { tr.tip = h }

// push checks a push of main from its tip to new.
func (tr *testRepo) push(branch string, new plumbing.Hash) []Diagnostic {
	tr.t.Helper()
	old := tr.tip
	if branch != Branch {
		old = plumbing.ZeroHash
	}
	in, err := PushInput(tr.r, branch, old, new, []plumbing.Hash{tr.tip})
	if err != nil {
		tr.t.Fatal(err)
	}
	in.Author = "Iris"
	return Check(in)
}

func lines(ds []Diagnostic) string {
	var out []string
	for _, d := range ds {
		out = append(out, d.String())
	}
	return strings.Join(out, "\n")
}

func expect(t *testing.T, ds []Diagnostic, want ...string) {
	t.Helper()
	got := lines(ds)
	if len(want) == 0 && len(ds) > 0 {
		t.Fatalf("want no problems, got:\n%s", got)
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("want %q in:\n%s", w, got)
		}
	}
	if len(want) > 0 && len(ds) != len(want) {
		t.Errorf("want %d problems, got %d:\n%s", len(want), len(ds), got)
	}
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, path string
		want          bool
	}{
		{"memory/*.md", "memory/deploys.md", true},
		{"memory/*.md", "memory/x/deploys.md", false},
		{"projects/**", "projects/app/src/main.go", true},
		{"projects/**", "projects", false},
		{"tasks/*/notes/*.md", "tasks/brief/notes/2026-12-11.md", true},
		{"tasks/<name>/notes/<date>.md", "tasks/brief/notes/2026-12-11.md", true},
		{"tasks/<name>/notes/<date>.md", "tasks/brief/notes/2026-02-30.md", false},
		{"tasks/<name>/notes/<date>.md", "tasks/brief/notes/today.md", false},
		{"tasks/<name>/notes/<date>.md", "tasks/.hidden/notes/2026-12-11.md", false},
		{"one-time/<date>/**", "one-time/2026-12-12/charts/a.png", true},
		{"one-time/<date>/**", "one-time/report.html", false},
		{"one-time/<date>/**", "one-time/12-12-2026/report.html", false},
		{"projects/<name>/**", "projects/price-watch/.gitignore", true},
		{"projects/<name>/**", "projects/notes.md", false},
		{"*/README.md", "memory/README.md", true},
		{"*/README.md", "projects/app/README.md", false},
	} {
		if got := Match(c.pattern, c.path); got != c.want {
			t.Errorf("Match(%q, %q) = %v", c.pattern, c.path, got)
		}
	}
	for p, want := range map[string]Class{
		"README.md": Generated, "memory/README.md": Generated, "projects/app/README.md": Free,
		"memory/deploys.md": Free, "memory/shared/team.md": Generated, "soul.md": Gated,
		"tasks/brief/schedule": Gated, "tasks/brief/task.md": Free, "tools/mcp/tickets.yaml": Comments,
		"live/index.md": Ignored, ".studio/schema.yaml": Generated,
	} {
		if ft, ok := TypeOf(p); !ok || ft.Class != want {
			t.Errorf("TypeOf(%q) = %v, %v; want %s", p, ft.Class, ok, want)
		}
	}
	if _, ok := TypeOf("notes.txt"); ok {
		t.Error("notes.txt has a place")
	}
}

func TestClasses(t *testing.T) {
	tr := newRepo(t)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/deploys.md": "# Deploys\n\nFridays are frozen.\n"})))
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"projects/app/main.go": "package main\n", "one-time/2026-12-12/report.html": "<p>hi</p>"})))

	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"README.md": "mine now\n"})),
		"README.md: error[generated]: Studio writes this file")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/README.md": "<deleted>"})),
		"memory/README.md: error[generated]")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"notes.txt": "x"})),
		"notes.txt: error[layout]")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"live/index.md": "x"})),
		"live/index.md: error[layout]: live/ is written by Studio")
	// What Studio never read has no place, and the refusal names the command that works.
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"reminders/call.md": "x"})),
		"reminders/call.md: error[layout]: Studio reads no reminders from files: `studio remind` sets one")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"secrets.md": "x"})),
		"secrets.md: error[layout]: nothing in the Studio repository goes here")

	soul := tr.commit(tr.tip, map[string]string{"soul.md": "Be brief.\n"})
	expect(t, tr.push(Branch, soul), "soul.md: error[gated]: this file changes on main only with the user's approval: `studio soul propose`")
	expect(t, tr.push("propose/brief", soul))
	expect(t, tr.push("wip/x", tr.commit(tr.tip, map[string]string{".studio/schema.yaml": "layout: 9\n"})),
		".studio/schema.yaml: error[generated]")

	big := strings.Repeat("a", MaxFileSize+1)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"projects/data/big.txt": big})),
		"projects/data/big.txt: error[size]")
}

func TestEveryCommitIsChecked(t *testing.T) {
	tr := newRepo(t)
	readme, _ := tr.r.CommitObject(tr.tip)
	tree, _ := readme.Tree()
	f, _ := tree.File("README.md")
	orig, _ := f.Contents()
	a := tr.commit(tr.tip, map[string]string{"README.md": "mine\n"})
	b := tr.commit(a, map[string]string{"README.md": orig, "memory/x.md": "x\n"})
	ds := tr.push(Branch, b)
	expect(t, ds, "README.md: error[generated]")
	if ds[0].Commit != a.String()[:10] {
		t.Errorf("the problem names commit %q, want %s", ds[0].Commit, a.String()[:10])
	}
}

func TestMergeCommitsCheckOnlyTheirOwn(t *testing.T) {
	tr := newRepo(t)
	// Studio lands a README change on main while the teammate works on a page.
	studio := Studio
	studio.When = iris.When
	readme, err := CommitFiles(tr.r.Storer, tr.tip, map[string][]byte{"memory/README.md": []byte("new words\n")}, studio, "Studio")
	if err != nil {
		t.Fatal(err)
	}
	mine := tr.commit(tr.tip, map[string]string{"memory/x.md": "x\n"})
	tr.land(readme)
	// A merge of main into the teammate's work brings Studio's change along: not the teammate's.
	c, _ := tr.r.CommitObject(mine)
	mc, _ := tr.r.CommitObject(readme)
	ct, _ := c.Tree()
	mt, _ := mc.Tree()
	merged := map[string][]byte{}
	_ = mt.Files().ForEach(func(f *object.File) error { s, _ := f.Contents(); merged[f.Name] = []byte(s); return nil })
	_ = ct.Files().ForEach(func(f *object.File) error {
		if f.Name == "memory/x.md" {
			s, _ := f.Contents()
			merged[f.Name] = []byte(s)
		}
		return nil
	})
	sig := iris
	sig.When = iris.When.Add(time.Hour)
	tree, err := CommitFiles(tr.r.Storer, plumbing.ZeroHash, merged, sig, "merge")
	if err != nil {
		t.Fatal(err)
	}
	tc, _ := tr.r.CommitObject(tree)
	m := &object.Commit{Author: sig, Committer: sig, Message: "Merge main\n", TreeHash: tc.TreeHash, ParentHashes: []plumbing.Hash{mine, readme}}
	obj := tr.r.Storer.NewEncodedObject()
	if err := m.Encode(obj); err != nil {
		t.Fatal(err)
	}
	mh, err := tr.r.Storer.SetEncodedObject(obj)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, tr.push(Branch, mh))
}

func TestComments(t *testing.T) {
	tr := newRepo(t)
	tools := "# studio:begin generated\n# Written by Studio.\n# studio:end\ntools:\n  create_ticket:\n    policy: ask\n    description: Creates a ticket\n"
	studio := Studio
	studio.When = iris.When
	base, err := CommitFiles(tr.r.Storer, tr.tip, map[string][]byte{"tools/mcp/tickets.yaml": []byte(tools)}, studio, "tools")
	if err != nil {
		t.Fatal(err)
	}
	tr.land(base)
	signed := strings.Replace(tools, "  create_ticket:\n", "  # note (Iris, 2026-12-12): always create tickets in English\n  create_ticket:\n", 1)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tools/mcp/tickets.yaml": signed})))
	trailing := strings.Replace(tools, "policy: ask\n", "policy: ask # note (iris, 2026-12-12): ask first\n", 1)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tools/mcp/tickets.yaml": trailing})))

	unsigned := strings.Replace(tools, "  create_ticket:\n", "  # always in English\n  create_ticket:\n", 1)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tools/mcp/tickets.yaml": unsigned})),
		"tools/mcp/tickets.yaml:5: error[comments]: a comment says who wrote it and when: `# note (Iris, ")
	other := strings.Replace(tools, "  create_ticket:\n", "  # note (Juno, 2026-12-12): hi\n  create_ticket:\n", 1)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tools/mcp/tickets.yaml": other})),
		`signed "Juno"; sign your own comments as Iris`)
	policy := strings.Replace(tools, "policy: ask", "policy: allow", 1)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tools/mcp/tickets.yaml": policy})),
		"tools/mcp/tickets.yaml: error[comments]: only comments may change here")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tools/mcp/new.yaml": "# note (Iris, 2026-12-12): x\n"})),
		"tools/mcp/new.yaml: error[comments]: Studio writes the tool definitions")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tools/mcp/tickets.yaml": "<deleted>"})),
		"tools/mcp/tickets.yaml: error[comments]")
	edited := strings.Replace(signed, "# Written by Studio.", "# Written by me.", 1)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tools/mcp/tickets.yaml": edited})),
		"tools/mcp/tickets.yaml:1: error[section]", "error[comments]: a comment says who wrote it")
}

func TestSections(t *testing.T) {
	tr := newRepo(t)
	page := "# Deploys\n\n<!-- studio:begin generated -->\nLinked from: nothing yet\n<!-- studio:end -->\n\nFridays are frozen.\n"
	studio := Studio
	studio.When = iris.When
	base, err := CommitFiles(tr.r.Storer, tr.tip, map[string][]byte{"memory/deploys.md": []byte(page)}, studio, "page")
	if err != nil {
		t.Fatal(err)
	}
	tr.land(base)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/deploys.md": page + "Mondays too.\n"})))
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/deploys.md": strings.Replace(page, "nothing yet", "everything", 1)})),
		"memory/deploys.md:3: error[section]: the text between studio:begin and studio:end is Studio's")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/deploys.md": "# Deploys\n"})),
		"memory/deploys.md:3: error[section]: a read-only section was removed")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/other.md": "<!-- studio:begin generated -->\nx\n<!-- studio:end -->\n"})),
		"memory/other.md:1: error[section]: only Studio adds a read-only section")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/deploys.md": strings.Replace(page, "<!-- studio:end -->\n", "", 1)})),
		"memory/deploys.md: error[section]: read-only section markers out of place")
}

func TestSecrets(t *testing.T) {
	tr := newRepo(t)
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/keys.md": "# Keys\n\nThe key is sk-abcdefghijklmnopqrstuv\n"})),
		"memory/keys.md:3: error[secret]: sk-abc… looks like a credential")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"projects/app/id": "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n"})),
		"projects/app/id:1: error[secret]")
	// A placeholder is a credential to Studio too: it stands for one.
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/x.md": "studio-0123456789abcdef0123456789abcdef\n"})),
		"memory/x.md:1: error[secret]")
	ds := tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/keys.md": "The key is sk-abcdefghijklmnopqrstuv\n"}))
	if strings.Contains(lines(ds), "abcdefghijklmnop") {
		t.Errorf("the answer repeats the secret:\n%s", lines(ds))
	}
}

func TestLinks(t *testing.T) {
	tr := newRepo(t)
	base := tr.commit(tr.tip, map[string]string{
		"memory/deploys.md":               "# Deploys\n",
		"memory/inbox.md":                 "- see [deploys](deploys.md)\n",
		"projects/app/README.md":          "# App\n",
		"tasks/brief/notes/2026-12-11.md": "Read [the page](../../../memory/deploys.md).\n",
	})
	tr.land(base)
	note := "# Notes\n\n" +
		"[ok](../../../memory/deploys.md) [dir](../../../projects/app) [anchor](#notes) [web](https://example.com/x)\n" +
		"[typo](../../../memory/deploy.md)\n" +
		"```\n[in code](nowhere.md)\n```\n" +
		"`[in a span](nowhere.md)` and [live](../../../live/forge/index.md)\n" +
		"[out](../../../../etc/passwd)\n" +
		"[ref]: ../../../memory/missing.md\n" +
		"[old](../../../memory/gone.md \"stale since 3f2a9c1: page removed\")\n" +
		"[^why]: It broke twice; see [that](../../../memory/lost.md).\n" // a footnote, whose links count
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"tasks/brief/notes/2026-12-12.md": note})),
		"tasks/brief/notes/2026-12-12.md:4: error[link]: ../../../memory/deploy.md does not exist; did you mean deploys.md?",
		"tasks/brief/notes/2026-12-12.md:9: error[link]: ../../../../etc/passwd leads out of the repository",
		"tasks/brief/notes/2026-12-12.md:10: error[link]: ../../../memory/missing.md does not exist",
		"tasks/brief/notes/2026-12-12.md:11: warning[link]",
		"tasks/brief/notes/2026-12-12.md:12: error[link]: ../../../memory/lost.md does not exist")

	// Removing a page that others link to names them; changing them in the same push is fine.
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/deploys.md": "<deleted>"})),
		"memory/inbox.md:1: error[link]: links to memory/deploys.md, which this push removes",
		"tasks/brief/notes/2026-12-11.md:1: error[link]: links to memory/deploys.md")
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{
		"memory/deploys.md": "<deleted>", "memory/inbox.md": "- deploys: see the wiki\n",
		"tasks/brief/notes/2026-12-11.md": "Read the page.\n",
	})))
}

func TestInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "env", "tm.git")
	r, err := Init(dir, "Iris", iris.When)
	if err != nil {
		t.Fatal(err)
	}
	head, err := r.Head()
	if err != nil || head.Name() != plumbing.NewBranchReferenceName(Branch) {
		t.Fatalf("HEAD %v, %v", head, err)
	}
	c, _ := r.CommitObject(head.Hash())
	if c.Author.Name != "Studio" || c.Committer.Email != Studio.Email {
		t.Errorf("first commit by %v", c.Author)
	}
	tree, _ := c.Tree()
	for p := range Files("Iris") {
		if _, err := tree.File(p); err != nil {
			t.Errorf("no %s: %v", p, err)
		}
	}
	f, _ := tree.File("README.md")
	s, _ := f.Contents()
	if !strings.Contains(s, "Iris's Studio repository") || !strings.Contains(s, "| `soul.md` | the user approves |") {
		t.Errorf("README.md:\n%s", s)
	}
	// Its own files pass its own checks, links and all.
	in, err := PushInput(r, Branch, plumbing.ZeroHash, head.Hash(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range in.Final {
		if strings.HasSuffix(ch.Path, ".md") {
			for _, l := range links(ch.New) {
				if d, bad := checkLink(ch.Path, l, in.Tip); bad {
					t.Errorf("%s", d)
				}
			}
		}
	}
	// A second Init leaves it as it is.
	again, err := Init(dir, "Juno", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := again.Head(); h.Hash() != head.Hash() {
		t.Error("Init made the repository again")
	}
}

func TestLintInput(t *testing.T) {
	tr := newRepo(t)
	base := tr.commit(tr.tip, map[string]string{"memory/deploys.md": "# Deploys\n", "memory/inbox.md": "[d](deploys.md)\n"})
	in, err := LintInput(tr.r, agentproto.LintRequest{Base: base.String(), Files: []agentproto.LintFile{
		{Path: "memory/new.md", Content: "[d](deploys.md) [n](nope.md)\n"},
		{Path: "soul.md", Content: "Be brief.\n"},
		{Path: "memory/deploys.md", Deleted: true},
		{Path: "projects/data/big.bin", Unread: true, Size: MaxFileSize + 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	in.Author = "Iris"
	expect(t, Check(in),
		"soul.md: error[gated]",
		"projects/data/big.bin: error[size]",
		"memory/new.md:1: error[link]: deploys.md does not exist",
		"memory/new.md:1: error[link]: nope.md does not exist",
		"memory/inbox.md:1: error[link]: links to memory/deploys.md, which this push removes")

	if _, err := LintInput(tr.r, agentproto.LintRequest{Base: strings.Repeat("ab", 20)}); err == nil {
		t.Error("an unknown base was taken")
	}
	if _, err := LintInput(tr.r, agentproto.LintRequest{Files: []agentproto.LintFile{{Path: "../x"}}}); err == nil {
		t.Error("a path out of the repository was taken")
	}
}

// TestPushLatency measures the checker on a usual push to a repository with a year's history:
// 300 pages, 2000 earlier commits; the push brings 3 commits changing 5 pages with links.
func TestPushLatency(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	tr, push := latencyRepo(t)
	start := time.Now()
	in, err := PushInput(tr.r, Branch, tr.tip, push, []plumbing.Hash{tr.tip})
	if err != nil {
		t.Fatal(err)
	}
	ds := Check(in)
	took := time.Since(start)
	if len(ds) > 0 {
		t.Fatalf("problems: %s", lines(ds))
	}
	t.Logf("checked a push of %d commits, %d files, in %s", len(in.Commits), len(in.Final), took)
	if took > 300*time.Millisecond {
		t.Errorf("the check took %s; its budget is 300 ms", took)
	}
}

func BenchmarkPushCheck(b *testing.B) {
	tr, push := latencyRepo(b)
	b.ResetTimer()
	for b.Loop() {
		in, err := PushInput(tr.r, Branch, tr.tip, push, []plumbing.Hash{tr.tip})
		if err != nil {
			b.Fatal(err)
		}
		if ds := Check(in); len(ds) > 0 {
			b.Fatal(lines(ds))
		}
	}
}

func latencyRepo(t testing.TB) (*testRepo, plumbing.Hash) {
	tr := newRepo(t)
	pages := map[string]string{}
	for i := range 300 {
		pages[fmt.Sprintf("memory/page-%03d.md", i)] = fmt.Sprintf("# Page %d\n\nSee [the next](page-%03d.md).\n\n%s", i, (i+1)%300, strings.Repeat("A line of what holds now.\n", 40))
	}
	h := tr.commit(tr.tip, pages)
	for i := range 2000 {
		h = tr.commit(h, map[string]string{fmt.Sprintf("tasks/t%d/notes/2026-01-%02d.md", i%20, i%28+1): fmt.Sprintf("Run %d: [page](../../../memory/page-%03d.md)\n", i, i%300)})
	}
	tr.land(h)
	for i := range 3 {
		h = tr.commit(h, map[string]string{
			fmt.Sprintf("memory/page-%03d.md", i*2):   fmt.Sprintf("# Page\n\n[next](page-%03d.md)\n", i*2+1),
			fmt.Sprintf("memory/page-%03d.md", i*2+1): "# Page\n\n[inbox](inbox.md)\n",
		})
	}
	h = tr.commit(h, map[string]string{"memory/inbox.md": "- a fact\n"})
	return tr, h
}
