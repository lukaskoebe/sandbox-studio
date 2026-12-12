// Package memfile is the format of memory as files in a teammate's Studio repository
// (docs/design/studio-repository.md#memory-as-files): a page per topic, memory/<slug>.md, and
// memory/inbox.md for facts no page holds yet.
//
//	---
//	title: API
//	kind: project
//	core: true
//	---
//	The public API of the shop.
//
//	- Deploy with make ship <!-- kind=procedure source=user observed=2026-09-02 attr=deploy.command -->
//
//	## Timeline
//
//	- 2026-12-11: Moved to the new cluster.
//
// A page has YAML front matter (title, kind, core, source), then what holds now: any markdown,
// where a list item or a paragraph that ends in a mark (<!-- kind=… -->) is a fact, then a
// "## Timeline" of dated entries. In the inbox every list item is a fact, with or without a
// mark. Parse reads a file with a CommonMark parser (goldmark), so what counts as a list item
// or a paragraph is what every markdown renderer shows; Render and the edits write the same
// shapes back.
package memfile

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"go.yaml.in/yaml/v3"
)

// Dir is the folder memory lives in, and Inbox the file of facts no page holds.
const (
	Dir   = "memory/"
	Inbox = Dir + "inbox.md"
	// SharedDir is the copy of shared memory, which Studio writes.
	SharedDir = Dir + "shared/"
	// MaxPage is the most a page may hold.
	MaxPage = 64 << 10
)

// The vocabulary, as internal/memory has it (TestVocabulary there keeps them equal).
var (
	FactKinds = []string{"preference", "decision", "fact", "procedure", "event"}
	PageKinds = []string{"person", "project", "topic", "procedure", "teammate-self"}
	Sources   = []string{"user", "verified", "document", "inferred"}
)

// Codes of the problems a file can have; internal/studiorepo prints them as the checker's.
const (
	CodeFrontMatter = "front-matter"
	CodePage        = "page"
	CodeMark        = "mark"
)

// Problem is something wrong with a file, at a line (1-based; 0 for the whole file).
type Problem struct {
	Line    int
	Code    string
	Message string
}

// Page is a page's front matter.
type Page struct {
	Title  string
	Kind   string
	Core   bool
	Source string // "" when the front matter names none
}

// Mark is what a fact says of itself in its mark. A field the mark leaves out is zero, and
// Has says which it names.
type Mark struct {
	Kind       string
	Source     string
	Observed   time.Time
	ValidFrom  time.Time
	ValidUntil time.Time
	Context    string
	Entities   []string
	Attr       string
	Has        map[string]bool
}

// Fact is a fact of a file: a list item or a paragraph.
type Fact struct {
	// Text is the fact without its mark, on one line, with relative links to pages as
	// [[slug|label]], as memory keeps it.
	Text string
	Mark Mark
	// Line and EndLine are its lines in the file, 1-based, both included.
	Line, EndLine int
	// Item is a list item; else a paragraph.
	Item bool
	// Raw is its source, all lines.
	Raw string
	// InTimeline is a fact in the timeline section.
	InTimeline bool
}

// Entry is a dated line of a page's timeline.
type Entry struct {
	Date          time.Time
	Text          string // as Fact.Text
	Line, EndLine int
	Raw           string
}

// Doc is a parsed memory file.
type Doc struct {
	Path string
	// Slug is the page's slug; "" for the inbox.
	Slug string
	Page *Page // nil for the inbox
	// FrontLines is how many lines the front matter takes, its fences included.
	FrontLines int
	Facts      []Fact
	Timeline   []Entry
	// TimelineLine is the line of the "## Timeline" heading, 0 without one; TimelineEnd the
	// last line of its section.
	TimelineLine, TimelineEnd int
	// Compiled is what memory keeps as the page's compiled truth: everything but the front
	// matter and the timeline, marks taken off, links to pages as [[slug|label]].
	Compiled string
	Problems []Problem
	// Lines are the file's lines, without their ends.
	Lines []string
}

// Reserved are slugs whose files are something else: the inbox, a README, the shared copy.
func Reserved(slug string) bool {
	return slug == "inbox" || slug == "readme" || slug == "shared" || strings.HasPrefix(slug, "shared/")
}

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(/[a-z0-9][a-z0-9._-]*)*$`)

// PagePath is the file of a page.
func PagePath(slug string) string { return Dir + slug + ".md" }

// SlugOf is the slug of a page's file, and whether p is one: a markdown file under memory/
// that is neither the inbox, a README, nor in the shared copy.
func SlugOf(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, Dir)
	if !ok || !strings.HasSuffix(rest, ".md") {
		return "", false
	}
	slug := strings.TrimSuffix(rest, ".md")
	if Reserved(slug) || path.Base(slug) == "README" || !slugPattern.MatchString(slug) || len(slug) > 128 {
		return "", false
	}
	return slug, true
}

// IsMemoryFile says whether p is a file this package reads: a page or the inbox.
func IsMemoryFile(p string) bool {
	if p == Inbox {
		return true
	}
	_, ok := SlugOf(p)
	return ok
}

// Options are what Parse checks against.
type Options struct {
	// ValidContext checks a fact's context; nil takes any.
	ValidContext func(string) error
}

var md = goldmark.New()

// Parse reads a memory file. The problems it finds are in Doc.Problems; a Doc with problems
// is still filled as far as it could be.
func Parse(p string, src []byte, opt Options) *Doc {
	d := &Doc{Path: p}
	d.Lines = splitLines(src)
	slug, isPage := SlugOf(p)
	switch {
	case p == Inbox:
	case isPage:
		d.Slug = slug
	default:
		d.problem(0, CodePage, "not a memory file: pages are memory/<slug>.md, facts without a page go in memory/inbox.md")
		return d
	}
	if !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		d.problem(0, CodePage, "not UTF-8 text")
		return d
	}
	if len(src) > MaxPage {
		d.problem(0, CodePage, fmt.Sprintf("%d KiB; a memory file holds at most %d KiB. Split it into pages", len(src)>>10, MaxPage>>10))
	}
	body, bodyLine := src, 1
	if fm, n, ok := frontMatter(d.Lines); ok {
		d.FrontLines = n
		bodyLine = n + 1
		body = []byte(strings.Join(d.Lines[n:], "\n"))
		if d.Slug == "" {
			d.problem(1, CodeFrontMatter, "the inbox has no front matter; pages do")
		} else {
			d.Page = d.readFrontMatter(fm)
		}
	} else if d.Slug != "" {
		d.problem(1, CodeFrontMatter, "a page starts with front matter: ---, title: …, kind: …, ---")
		d.Page = &Page{Title: slug, Kind: kindOfSlug(slug)}
	}
	d.readBody(body, bodyLine, opt)
	return d
}

func (d *Doc) problem(line int, code, msg string) {
	d.Problems = append(d.Problems, Problem{Line: line, Code: code, Message: msg})
}

func splitLines(src []byte) []string {
	s := strings.ReplaceAll(string(src), "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// frontMatter finds the front matter: a first line "---", up to the next "---". n counts its
// lines, both fences included.
func frontMatter(lines []string) (string, int, bool) {
	if len(lines) == 0 || strings.TrimRight(lines[0], " \t") != "---" {
		return "", 0, false
	}
	for i := 1; i < len(lines); i++ {
		if t := strings.TrimRight(lines[i], " \t"); t == "---" || t == "..." {
			return strings.Join(lines[1:i], "\n"), i + 1, true
		}
	}
	return "", 0, false
}

func kindOfSlug(slug string) string {
	prefix, _, _ := strings.Cut(slug, "/")
	switch prefix {
	case "project", "person", "procedure":
		return prefix
	}
	return "topic"
}

func (d *Doc) readFrontMatter(fm string) *Page {
	pg := &Page{}
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(fm), &node); err != nil {
		d.problem(1, CodeFrontMatter, "the front matter isn't YAML: "+strings.TrimPrefix(err.Error(), "yaml: "))
		return pg
	}
	if len(node.Content) == 0 {
		d.problem(1, CodeFrontMatter, "the front matter is empty; a page has title: and kind:")
		return pg
	}
	m := node.Content[0]
	if m.Kind != yaml.MappingNode {
		d.problem(1, CodeFrontMatter, "the front matter is a list of keys: title, kind, core, source")
		return pg
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		line := k.Line + 1
		if seen[k.Value] {
			d.problem(line, CodeFrontMatter, k.Value+" is named twice")
			continue
		}
		seen[k.Value] = true
		if v.Kind != yaml.ScalarNode {
			d.problem(line, CodeFrontMatter, k.Value+" is one value")
			continue
		}
		switch k.Value {
		case "title":
			pg.Title = strings.TrimSpace(v.Value)
			if pg.Title == "" || utf8.RuneCountInString(pg.Title) > 200 {
				d.problem(line, CodeFrontMatter, "title is 1 to 200 characters")
			}
		case "kind":
			pg.Kind = v.Value
			if !slices.Contains(PageKinds, v.Value) {
				d.problem(line, CodeFrontMatter, fmt.Sprintf("kind %q is not a page kind; one of %s", v.Value, strings.Join(PageKinds, ", ")))
			}
		case "core":
			switch v.Value {
			case "true":
				pg.Core = true
			case "false":
			default:
				d.problem(line, CodeFrontMatter, "core is true or false")
			}
		case "source":
			pg.Source = v.Value
			if !slices.Contains(Sources, v.Value) {
				d.problem(line, CodeFrontMatter, fmt.Sprintf("source %q is one of %s", v.Value, strings.Join(Sources, ", ")))
			}
		default:
			d.problem(line, CodeFrontMatter, fmt.Sprintf("%s is not a key of a page; a page has title, kind, core and source", k.Value))
		}
	}
	if !seen["title"] {
		d.problem(1, CodeFrontMatter, "a page has a title:")
		pg.Title = d.Slug
	}
	if !seen["kind"] {
		d.problem(1, CodeFrontMatter, "a page has a kind: ("+strings.Join(PageKinds, ", ")+")")
		pg.Kind = kindOfSlug(d.Slug)
	}
	return pg
}

