package studiorepo

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func TestArtifactKind(t *testing.T) {
	for p, want := range map[string]string{
		"one-time/2026-12-12/disk.html":         KindHTML,
		"one-time/2026-12-12/sub/chart.SVG":     KindSVG,
		"projects/build/dashboard.htm":          KindHTML,
		"projects/build/data/builds.csv":        KindTable,
		"projects/build/data.json":              KindJSON,
		"projects/build/shot.webp":              KindImage,
		"tasks/brief/notes/2026-12-11.md":       KindMarkdown,
		"projects/build/scrape.py":              "",
		"one-time/README.md":                    "", // Studio's
		"memory/deploys.md":                     "", // memory isn't an artifact
		"tasks/brief/task.md":                   "",
		"one-time/not-a-day/x.html":             "", // no place in the layout
		"projects/../one-time/2026-12-12/x.svg": "",
	} {
		if got := ArtifactKind(p); got != want {
			t.Errorf("ArtifactKind(%q) = %q, want %q", p, got, want)
		}
	}
}

func TestTitle(t *testing.T) {
	for _, c := range []struct{ kind, head, want string }{
		{KindHTML, "<!doctype html><html><head><title> Disk use,\n December </title>", "Disk use, December"},
		{KindHTML, "<body><h1 class=x>Build <em>health</em></h1>", "Build health"},
		{KindHTML, "<title></title><h1>Fallback</h1>", "Fallback"},
		{KindHTML, "<p>no title</p>", ""},
		{KindSVG, `<svg><title>Network &amp; hosts</title></svg>`, "Network & hosts"},
		{KindMarkdown, "intro\n\n## Clearing the cache\n", "Clearing the cache"},
		{KindMarkdown, "---\ntitle: \"Nightly backup\"\n---\n# Other\n", "Nightly backup"},
		{KindMarkdown, "```\n# not a heading\n```\n# Real\n", "Real"},
	} {
		if got := Title(c.kind, []byte(c.head)); got != c.want {
			t.Errorf("Title(%s, %q) = %q, want %q", c.kind, c.head, got, c.want)
		}
	}
}

func TestArtifacts(t *testing.T) {
	tr := newRepo(t)
	at := func(min int) object.Signature {
		s := iris
		s.When = iris.When.Add(time.Duration(min) * time.Minute)
		return s
	}
	commit := func(parent plumbing.Hash, min int, msg string, files map[string]string) plumbing.Hash {
		t.Helper()
		content := map[string][]byte{}
		for p, c := range files {
			if c == "<deleted>" {
				content[p] = nil
			} else {
				content[p] = []byte(c)
			}
		}
		h, err := CommitFiles(tr.r.Storer, parent, content, at(min), msg)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	page := "one-time/2026-12-12/disk.html"
	v1 := commit(tr.tip, 1, "Disk report\n\nChat: c-1", map[string]string{
		page:                              "<title>Disk use</title>\n<p>a</p>\n<p>b</p>\n",
		"one-time/2026-12-12/sizes.csv":   "project,size\napi,3\n",
		"memory/disk.md":                  "# Disk\n",
		"projects/build/scrape.py":        "print(1)\n",
		"projects/old/gone.md":            "# Gone\n",
		"tasks/brief/notes/2026-12-11.md": "# Brief\n",
	})
	v2 := commit(v1, 2, "Disk report: day by day\n\nChat: c-2", map[string]string{
		page:                   "<title>Disk use, December</title>\n<p>a</p>\n<p>c</p>\n<p>d</p>\n",
		"projects/old/gone.md": "<deleted>",
	})
	// Studio's server-side merge of a push based on v1: the merge brings nothing of its own.
	side := commit(v1, 3, "Notes\n\nChat: c-3", map[string]string{"tasks/brief/notes/2026-12-12.md": "# Today\n"})
	merged, err := CommitFiles(tr.r.Storer, v2, map[string][]byte{"tasks/brief/notes/2026-12-12.md": []byte("# Today\n")}, at(4), "Merge")
	if err != nil {
		t.Fatal(err)
	}
	mc, _ := tr.r.CommitObject(merged)
	mc.ParentHashes = append(mc.ParentHashes, side)
	obj := tr.r.Storer.NewEncodedObject()
	if err := mc.Encode(obj); err != nil {
		t.Fatal(err)
	}
	merged, _ = tr.r.Storer.SetEncodedObject(obj)
	// An unpushed change on wip/c-4, and a page only there.
	wip := commit(merged, 5, "Work in progress at the end of a turn\n\nChat: c-4", map[string]string{
		page:                           "<title>Disk use, December</title>\n<p>a</p>\n<p>c</p>\n<p>d</p>\n<p>e</p>\n",
		"one-time/2026-12-12/draft.md": "# Draft\n",
	})
	for name, h := range map[string]plumbing.Hash{"main": merged, "wip/c-4": wip} {
		if err := tr.r.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(name), h)); err != nil {
			t.Fatal(err)
		}
	}

	list, truncated, err := Artifacts(tr.r)
	if err != nil || truncated {
		t.Fatalf("artifacts: %v %v", err, truncated)
	}
	byPath := map[string]ArtifactEntry{}
	var order []string
	for _, a := range list {
		byPath[a.Path] = a
		order = append(order, a.Path)
	}
	if len(list) != 5 {
		t.Fatalf("want 5 artifacts, got %v", order)
	}
	if order[0] != page && order[0] != "one-time/2026-12-12/draft.md" {
		t.Errorf("newest first: %v", order)
	}
	if _, ok := byPath["projects/old/gone.md"]; ok {
		t.Error("an artifact removed from main is listed")
	}
	d := byPath[page]
	if d.Kind != KindHTML || d.Title != "Disk use, December" || len(d.Versions) != 3 || d.Wip {
		t.Fatalf("the page: %+v", d)
	}
	newest, second, first := d.Versions[0], d.Versions[1], d.Versions[2]
	if newest.Branch != "wip/c-4" || newest.Chat != "c-4" || newest.N != 3 || newest.Added != 1 || newest.Deleted != 0 || !newest.Counted {
		t.Errorf("the wip version: %+v", newest)
	}
	if second.Hash != v2.String() || second.Chat != "c-2" || second.N != 2 || second.Added != 3 || second.Deleted != 2 || second.New {
		t.Errorf("v2: %+v", second)
	}
	if first.Hash != v1.String() || !first.New || first.N != 1 || first.Added != 3 || first.Subject != "Disk report" {
		t.Errorf("v1: %+v", first)
	}
	notes := byPath["tasks/brief/notes/2026-12-12.md"]
	if len(notes.Versions) != 1 || notes.Versions[0].Hash != side.String() || notes.Title != "Today" {
		t.Errorf("the merge counts as a version: %+v", notes.Versions)
	}
	if draft := byPath["one-time/2026-12-12/draft.md"]; !draft.Wip || draft.Versions[0].Branch != "wip/c-4" {
		t.Errorf("the draft: %+v", draft)
	}
	if csv := byPath["one-time/2026-12-12/sizes.csv"]; csv.Kind != KindTable || csv.Title != "sizes.csv" {
		t.Errorf("the table: %+v", csv)
	}
}

// Versions committed within a second stay in the order they were made, the newest first, as an
// Open shows it as the latest.
func TestArtifactVersionsOfOneSecond(t *testing.T) {
	tr := newRepo(t)
	const page = "one-time/2026-12-12/report.html"
	h := tr.tip
	var want []string
	for _, c := range []string{"one", "two", "three", "four"} {
		var err error
		if h, err = CommitFiles(tr.r.Storer, h, map[string][]byte{page: []byte("<p>" + c)}, iris, c); err != nil {
			t.Fatal(err)
		}
		branch := "main"
		if c == "four" {
			branch = "wip/c-1"
		}
		if err := tr.r.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(branch), h)); err != nil {
			t.Fatal(err)
		}
		want = append([]string{h.String()}, want...)
	}
	list, _, err := Artifacts(tr.r)
	if err != nil || len(list) != 1 {
		t.Fatalf("artifacts: %+v %v", list, err)
	}
	for i, v := range list[0].Versions {
		if v.Hash != want[i] || v.N != len(want)-i {
			t.Errorf("version %d: %s v%d, want %s", i, v.Subject, v.N, want[i])
		}
	}
}

func TestHTMLLinks(t *testing.T) {
	tr := newRepo(t)
	base := tr.commit(tr.tip, map[string]string{
		"one-time/2026-12-12/data.csv": "a,b\n",
		"one-time/2026-12-12/pic.png":  "png",
	})
	tr.land(base)
	page := strings.Join([]string{
		`<!doctype html><html><head>`,
		`<link rel="stylesheet" href="/_studio/theme.v1.css">`,
		`<script src="/_studio/lib/chart-9.9.9.min.js"></script>`,
		`<base href="nowhere/">`,
		`</head><body>`,
		`<img src="pic.png"> <img src="missing.png">`,
		`<a href="https://example.com/x">out</a> <a href="#top">top</a> <a href="mailto:a@example.com">mail</a>`,
		`<a href="../2026-12-05/old.html">last week</a>`,
		`<a href="/api/environments">abs</a> <a href="${x}.html">tpl</a>`,
		`<script>fetch("data.csv")</script>`,
		`<svg><use xlink:href="sprite.svg#a"/></svg>`,
		`</body></html>`,
	}, "\n")
	ds := tr.push(Branch, tr.commit(base, map[string]string{"one-time/2026-12-12/report.html": page}))
	expect(t, ds,
		"one-time/2026-12-12/report.html:3: error[link]: Studio serves no /_studio/lib/chart-9.9.9.min.js; it has /_studio/theme.v1.css",
		"one-time/2026-12-12/report.html:6: error[link]: missing.png does not exist",
		"one-time/2026-12-12/report.html:8: error[link]: ../2026-12-05/old.html does not exist",
		"one-time/2026-12-12/report.html:11: error[link]: sprite.svg#a does not exist",
		"one-time/2026-12-12/report.html:9: warning[link]: /api/environments is an absolute path",
	)

	// A page that links to a file the push removes: Studio marks only markdown, so it stays an
	// error with -o mark-stale.
	withPage := tr.commit(base, map[string]string{"one-time/2026-12-12/report.html": `<img src="pic.png">`})
	tr.land(withPage)
	gone := tr.commit(withPage, map[string]string{"one-time/2026-12-12/pic.png": "<deleted>"})
	in, err := PushInput(tr.r, Branch, withPage, gone, []plumbing.Hash{withPage})
	if err != nil {
		t.Fatal(err)
	}
	in.MarkStale = true
	expect(t, Check(in), "report.html:1: error[link]: links to one-time/2026-12-12/pic.png, which this push removes; Studio marks links only in markdown files")

	tip, _ := tr.r.CommitObject(withPage)
	tree, _ := tip.Tree()
	broken := BrokenLinks(TreeOf(tree), "one-time/2026-12-12/report.html", []byte(`<a href="nope.html">x</a><img src="pic.png">`))
	if len(broken) != 1 || !strings.Contains(broken[0].Message, "nope.html does not exist") {
		t.Errorf("broken links: %+v", broken)
	}
}

// Long links and many of them don't make the link check slow: suggestions look only at names
// that could be close, and a file's link problems stop at maxLinkProblems.
func TestBrokenLinksAreBounded(t *testing.T) {
	tr := newRepo(t)
	files := map[string]string{}
	for i := range 50 {
		files[fmt.Sprintf("one-time/2026-12-12/%s-%d.md", strings.Repeat("n", 200), i)] = "x"
	}
	base := tr.commit(tr.tip, files)
	tip, _ := tr.r.CommitObject(base)
	tree, _ := tip.Tree()
	var page strings.Builder
	page.WriteString("[long](" + strings.Repeat("a", 200<<10) + ".md)\n")
	for i := range 2000 {
		fmt.Fprintf(&page, "[l%d](%s%d.md)\n", i, strings.Repeat("n", 1000), i)
	}
	start := time.Now()
	broken := BrokenLinks(TreeOf(tree), "one-time/2026-12-12/report.md", []byte(page.String()))
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v", took)
	}
	if len(broken) != maxLinkProblems+1 {
		t.Fatalf("%d problems", len(broken))
	}
	if last := broken[len(broken)-1]; !strings.Contains(last.Message, "more links") {
		t.Errorf("the last one: %s", last)
	}
	// A short typo still gets its suggestion.
	tr2 := newRepo(t)
	b2 := tr2.commit(tr2.tip, map[string]string{"one-time/2026-12-12/deploys.md": "x"})
	tip2, _ := tr2.r.CommitObject(b2)
	tree2, _ := tip2.Tree()
	got := BrokenLinks(TreeOf(tree2), "one-time/2026-12-12/r.md", []byte("[d](deploy.md)\n"))
	if len(got) != 1 || !strings.Contains(got[0].Message, "did you mean deploys.md?") {
		t.Errorf("the typo: %v", got)
	}
}
