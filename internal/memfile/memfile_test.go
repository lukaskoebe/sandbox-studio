package memfile

import (
	"strings"
	"testing"
	"time"
)

const apiPage = `---
title: API
kind: project
core: true
---

The public API of the shop. See [deploys](../topic/deploys.md) and [[topic/billing]].

- Deploy with make ship <!-- kind=procedure source=user observed=2026-09-02 attr=deploy.command -->
- An unmarked item is prose.
- Runs on port 8080 in the
  staging cluster <!-- kind=fact context="staging cluster" -->

A paragraph that is a fact. <!-- kind=decision -->

## Timeline

- 2026-12-11: Moved to the [new cluster](../topic/cluster.md).
- 2026-12-12: Billing went live.
`

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParsePage(t *testing.T) {
	d := Parse("memory/project/api.md", []byte(apiPage), Options{})
	if len(d.Problems) > 0 {
		t.Fatalf("problems: %+v", d.Problems)
	}
	if d.Slug != "project/api" || d.Page.Title != "API" || d.Page.Kind != "project" || !d.Page.Core {
		t.Fatalf("page = %q %+v", d.Slug, d.Page)
	}
	if len(d.Facts) != 3 {
		t.Fatalf("facts = %+v", d.Facts)
	}
	f := d.Facts[0]
	if f.Text != "Deploy with make ship" || f.Mark.Kind != "procedure" || f.Mark.Source != "user" || !f.Mark.Observed.Equal(day("2026-09-02")) ||
		f.Mark.Attr != "deploy.command" || f.Line != 9 || !f.Item {
		t.Fatalf("fact 0 = %+v", f)
	}
	if f := d.Facts[1]; f.Text != "Runs on port 8080 in the staging cluster" || f.Mark.Context != "staging cluster" || f.Line != 11 || f.EndLine != 12 {
		t.Fatalf("fact 1 = %+v", f)
	}
	if f := d.Facts[2]; f.Item || f.Mark.Kind != "decision" || f.Text != "A paragraph that is a fact." {
		t.Fatalf("fact 2 = %+v", f)
	}
	if len(d.Timeline) != 2 || d.Timeline[0].Text != "Moved to the [[topic/cluster|new cluster]]." || !d.Timeline[1].Date.Equal(day("2026-12-12")) {
		t.Fatalf("timeline = %+v", d.Timeline)
	}
	if d.TimelineLine != 16 || d.TimelineEnd != 19 {
		t.Fatalf("timeline lines %d–%d", d.TimelineLine, d.TimelineEnd)
	}
	want := "The public API of the shop. See [[topic/deploys|deploys]] and [[topic/billing]].\n\n" +
		"- Deploy with make ship\n- An unmarked item is prose.\n- Runs on port 8080 in the\n  staging cluster\n\nA paragraph that is a fact."
	if d.Compiled != want {
		t.Fatalf("compiled =\n%s\nwant\n%s", d.Compiled, want)
	}
}

func TestParseInbox(t *testing.T) {
	src := "# Inbox\n\n- The office is closed on Fridays\n- Ana prefers short updates <!-- kind=preference source=inferred entity=person/ana -->\n"
	d := Parse(Inbox, []byte(src), Options{})
	if len(d.Problems) > 0 {
		t.Fatalf("problems: %+v", d.Problems)
	}
	if d.Page != nil || len(d.Facts) != 2 || d.Facts[0].Mark.Has[KeyKind] || d.Facts[1].Mark.Entities[0] != "person/ana" {
		t.Fatalf("doc = %+v", d)
	}
}

func TestProblems(t *testing.T) {
	cases := []struct {
		path, src, code, want string
	}{
		{"memory/x.md", "no front matter\n", CodeFrontMatter, "starts with front matter"},
		{"memory/x.md", "---\ntitle: X\nkind: place\n---\n", CodeFrontMatter, "not a page kind"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\ncolour: red\n---\n", CodeFrontMatter, "colour is not a key"},
		{"memory/x.md", "---\nkind: topic\n---\n", CodeFrontMatter, "has a title"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\n---\n- a <!-- kind=procedur -->\n", CodeMark, "kind=procedur is not a kind"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\n---\n- a <!-- kind=fact flavour=x -->\n", CodeMark, "flavour is not a key"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\n---\n- a <!-- observed=2026-13-01 -->\n", CodeMark, "not a day"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\n---\n- a <!-- valid-from=2026-02-01 valid-until=2026-01-01 -->\n", CodeMark, "before valid-from"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\n---\n- a <!-- source=boss -->\n", CodeMark, "source=boss"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\n---\n## Timeline\n\n- yesterday we shipped\n", CodePage, "starts with its day"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\n---\n## Timeline\n\nshipped\n", CodePage, "the timeline holds dated entries"},
		{Inbox, "a paragraph\n", CodePage, "is a list item"},
		{Inbox, "---\ntitle: X\n---\n", CodeFrontMatter, "the inbox has no front matter"},
		{"memory/x.md", "---\ntitle: X\nkind: topic\n---\n" + strings.Repeat("x", MaxPage) + "\n", CodePage, "at most 64 KiB"},
	}
	for _, c := range cases {
		d := Parse(c.path, []byte(c.src), Options{})
		found := false
		for _, p := range d.Problems {
			if p.Code == c.code && strings.Contains(p.Message, c.want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: problems %+v, want %s %q", c.src, d.Problems, c.code, c.want)
		}
	}
}

func TestMarkRoundTrip(t *testing.T) {
	m := Mark{Kind: "fact", Source: "verified", Observed: day("2026-12-11"), ValidUntil: day("2027-01-01"),
		Context: `the "old" api -- v1`, Entities: []string{"project/api", "Ana Lima"}, Attr: "api.port"}
	got, problems := ParseMark(m.String(), Options{})
	if len(problems) > 0 {
		t.Fatalf("%s: %v", m.String(), problems)
	}
	if strings.Contains(m.String(), "-->") {
		t.Fatalf("mark %s would end its comment", m.String())
	}
	if got.Context != m.Context || got.Entities[1] != "Ana Lima" || !got.ValidUntil.Equal(m.ValidUntil) || got.Attr != m.Attr {
		t.Fatalf("got %+v from %s", got, m.String())
	}
}

func TestLinks(t *testing.T) {
	from := "memory/topic/deploys.md"
	if got := Links(from, "See [API](../project/api.md), [shared](../shared/topic/x.md), [web](https://example.com/a.md), ![p](pic.md) and [gone](old.md \"stale since 3f2a9c1: page removed\")."); got !=
		"See [[project/api|API]], [[topic/x|shared]], [web](https://example.com/a.md), ![p](pic.md) and [gone](old.md \"stale since 3f2a9c1: page removed\")." {
		t.Fatalf("Links: %s", got)
	}
	find := func(slug string) (string, bool) {
		if slug == "project/api" {
			return PagePath(slug), true
		}
		return "", false
	}
	if got := ToFile(from, "See [[project/api|API]] and [[nowhere]].", find); got != "See [API](../project/api.md) and [[nowhere]]." {
		t.Fatalf("ToFile: %s", got)
	}
	if Normalize("Uses [[project/api|the API]] now") != Normalize("uses  [the API](../project/api.md) now") {
		t.Fatal("Normalize differs")
	}
}

// wantOf is what memory would hold after reading d: the file's own facts and entries as they
// read.
func wantOf(d *Doc) Want {
	w := Want{Page: d.Page, Compiled: d.Compiled}
	for _, f := range d.Facts {
		m := f.Mark
		if !m.Has[KeyKind] {
			m.Kind = "fact"
		}
		if !m.Has[KeyEntity] {
			m.Entities = nil
		}
		w.Facts = append(w.Facts, WantFact{Text: f.Text, Mark: m})
	}
	for _, e := range d.Timeline {
		w.Timeline = append(w.Timeline, WantEntry{Date: e.Date, Text: e.Text})
	}
	return w
}

func toFileFor(from string) func(string) string {
	return func(s string) string {
		return ToFile(from, s, func(slug string) (string, bool) { return PagePath(slug), true })
	}
}

func TestReconcileKeepsAFileAsItIs(t *testing.T) {
	for _, c := range []struct{ path, src string }{{"memory/project/api.md", apiPage}, {Inbox, "# Inbox\n\n- one\n- two <!-- kind=event -->\n"}} {
		d := Parse(c.path, []byte(c.src), Options{})
		if out, changed := Reconcile(d, wantOf(d), toFileFor(c.path)); changed {
			t.Fatalf("%s changed:\n%s", c.path, out)
		}
	}
}

func TestReconcileEdits(t *testing.T) {
	p := "memory/project/api.md"
	d := Parse(p, []byte(apiPage), Options{})
	w := wantOf(d)
	// Memory dropped the second fact, raised the first to verified, learned one, and has a
	// new timeline entry.
	w.Facts = []WantFact{w.Facts[0], w.Facts[2], {Text: "Billing uses [[topic/billing|the billing service]]", Mark: Mark{Kind: "fact", Source: "inferred", Observed: day("2026-12-12")}}}
	w.Facts[0].Mark.Source = "verified"
	w.Timeline = append(w.Timeline, WantEntry{Date: day("2026-12-13"), Text: "Rolled back."})
	out, changed := Reconcile(d, w, toFileFor(p))
	if !changed {
		t.Fatal("not changed")
	}
	got := string(out)
	for _, s := range []string{
		"- Deploy with make ship <!-- kind=procedure source=verified observed=2026-09-02 attr=deploy.command -->\n- Billing uses [the billing service](../topic/billing.md) <!-- kind=fact source=inferred observed=2026-12-12 -->\n- An unmarked item is prose.\n",
		"A paragraph that is a fact. <!-- kind=decision -->",
		"- 2026-12-12: Billing went live.\n- 2026-12-13: Rolled back.\n",
	} {
		if !strings.Contains(got, s) {
			t.Fatalf("missing %q in\n%s", s, got)
		}
	}
	if strings.Contains(got, "port 8080") {
		t.Fatalf("dropped fact still there:\n%s", got)
	}
	// Reading it back gives memory what it wanted, and reconciling again changes nothing.
	d2 := Parse(p, out, Options{})
	if len(d2.Problems) > 0 {
		t.Fatalf("problems: %+v\n%s", d2.Problems, got)
	}
	w.Compiled = d2.Compiled // as the indexer reads it back
	if out2, changed := Reconcile(d2, w, toFileFor(p)); changed {
		t.Fatalf("second reconcile changed it:\n%s", out2)
	}
}

func TestReconcileNewAndProse(t *testing.T) {
	p := "memory/topic/deploys.md"
	w := Want{Page: &Page{Title: "Deploys", Kind: "topic"}, Compiled: "How we deploy. See [[project/api|the API]].",
		Facts:    []WantFact{{Text: "Deploys happen on Tuesdays", Mark: Mark{Kind: "decision", Source: "user", Observed: day("2026-12-01")}}},
		Timeline: []WantEntry{{Date: day("2026-12-02"), Text: "First deploy"}}}
	out, _ := Reconcile(nil, w, toFileFor(p))
	want := "---\ntitle: Deploys\nkind: topic\n---\n\nHow we deploy. See [the API](../project/api.md).\n\n" +
		"- Deploys happen on Tuesdays <!-- kind=decision source=user observed=2026-12-01 -->\n\n## Timeline\n\n- 2026-12-02: First deploy\n"
	if string(out) != want {
		t.Fatalf("new page =\n%s\nwant\n%s", out, want)
	}
	d := Parse(p, out, Options{})
	if len(d.Problems) > 0 || d.Compiled != "How we deploy. See [[project/api|the API]].\n\n- Deploys happen on Tuesdays" {
		t.Fatalf("read back: %+v %q", d.Problems, d.Compiled)
	}
	// Memory's compiled truth changes (the page was edited, the fact's line came along).
	w.Compiled = "How we deploy now.\n\n- Deploys happen on Tuesdays"
	w.Page.Core = true
	out2, changed := Reconcile(d, w, toFileFor(p))
	if !changed || !strings.HasPrefix(string(out2), "---\ntitle: Deploys\nkind: topic\ncore: true\n---\n\nHow we deploy now.\n\n- Deploys happen on Tuesdays <!--") {
		t.Fatalf("edited =\n%s", out2)
	}
	if strings.Count(string(out2), "Tuesdays") != 1 {
		t.Fatalf("fact twice:\n%s", out2)
	}
}

func TestReconcileInbox(t *testing.T) {
	out, _ := Reconcile(nil, Want{Facts: []WantFact{{Text: "The office closes at six", Mark: Mark{Kind: "fact", Source: "inferred", Observed: day("2026-12-01")}}}}, nil)
	d := Parse(Inbox, out, Options{})
	if len(d.Problems) > 0 || len(d.Facts) != 1 {
		t.Fatalf("%s: %+v", out, d)
	}
	// A teammate appends with echo.
	appended := append(out, []byte("- Lunch is at noon\n")...)
	d = Parse(Inbox, appended, Options{})
	if len(d.Facts) != 2 || d.Facts[1].Text != "Lunch is at noon" {
		t.Fatalf("appended: %+v", d.Facts)
	}
}

func TestRefold(t *testing.T) {
	in := "Intro.\n\n## Suppliers\n\n- Tea comes\n  from Kent\n- Milk comes from the farm\n\nScones sell out\nby ten\n\n## Hours\n\nOpen at nine.\n\n```\n- Milk comes from the farm\n```"
	want := "Intro.\n\n## Suppliers\n\n- Tea comes from Kent\n\n- Scones sell out by ten\n\n## Hours\n\nOpen at nine.\n\n```\n- Milk comes from the farm\n```"
	if got := Refold(in, []string{"Tea comes from Kent", "Scones sell out by ten"}, []string{"Milk comes from the farm", "Tea comes from Kent"}); got != want {
		t.Errorf("got:\n%s", got)
	}
}
