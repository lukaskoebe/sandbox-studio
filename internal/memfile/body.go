package memfile

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// span is the byte range of a block's text in the source: from its first line's text to its
// last line's end, over every descendant that has lines. ok is false for a block without text.
func span(n ast.Node) (first, last int, ok bool) {
	first, last = -1, -1
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || c.Type() != ast.TypeBlock {
			return ast.WalkContinue, nil
		}
		lines := c.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			if first < 0 || seg.Start < first {
				first = seg.Start
			}
			if seg.Stop > last {
				last = seg.Stop
			}
		}
		return ast.WalkContinue, nil
	})
	return first, last, first >= 0 && last > first
}

// readBody reads what follows the front matter: body is the source from line firstLine on.
func (d *Doc) readBody(body []byte, firstLine int, opt Options) {
	starts := []int{0}
	for i, c := range body {
		if c == '\n' {
			starts = append(starts, i+1)
		}
	}
	lineOf := func(off int) int {
		i, _ := slices.BinarySearch(starts, off+1)
		return i - 1 + firstLine
	}
	doc := md.Parser().Parse(text.NewReader(body))
	inTimeline := false
	closeTimeline := func(next int) {
		if inTimeline {
			d.TimelineEnd = next - 1
			inTimeline = false
		}
	}
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		first, last, ok := span(n)
		if !ok {
			continue
		}
		line, end := lineOf(first), lineOf(max(last-1, first))
		if h, isHeading := n.(*ast.Heading); isHeading {
			if h.Level > 2 {
				if inTimeline {
					d.problem(line, CodePage, "the timeline holds dated entries, one list item each: - 2026-12-11: what happened")
				}
				continue
			}
			closeTimeline(line)
			if h.Level == 2 && strings.EqualFold(strings.TrimSpace(string(h.Lines().Value(body))), "timeline") {
				switch {
				case d.Slug == "":
					d.problem(line, CodePage, "the inbox has no timeline; dated entries go on a page")
				case d.TimelineLine != 0:
					d.problem(line, CodePage, "a page has one ## Timeline")
				default:
					inTimeline = true
					d.TimelineLine = line
				}
			}
			continue
		}
		switch v := n.(type) {
		case *ast.List:
			for it := v.FirstChild(); it != nil; it = it.NextSibling() {
				f0, f1, ok := span(it)
				if !ok {
					continue
				}
				d.readItem(lineOf(f0), lineOf(max(f1-1, f0)), inTimeline, opt)
			}
		case *ast.Paragraph:
			raw := d.raw(line, end, false)
			if _, _, marked := findMark(raw); marked && d.Slug != "" {
				d.addFact(line, end, raw, false, inTimeline, opt)
				continue
			}
			switch {
			case inTimeline:
				d.problem(line, CodePage, "the timeline holds dated entries, one list item each: - 2026-12-11: what happened")
			case d.Slug == "":
				d.problem(line, CodePage, "a fact in the inbox is a list item: - the fact <!-- kind=fact -->")
			}
		case *ast.HTMLBlock:
			// a comment, which memory ignores
		default:
			switch {
			case inTimeline:
				d.problem(line, CodePage, "the timeline holds dated entries, one list item each: - 2026-12-11: what happened")
			case d.Slug == "":
				d.problem(line, CodePage, "the inbox holds facts, one list item each: - the fact <!-- kind=fact -->")
			}
		}
	}
	closeTimeline(len(d.Lines) + 1)
	d.Compiled = d.compiled()
}

// readItem reads one list item, lines line to end: a fact, a timeline entry, or prose.
func (d *Doc) readItem(line, end int, inTimeline bool, opt Options) {
	raw := d.raw(line, end, true)
	_, _, marked := findMark(raw)
	switch {
	case marked:
		d.addFact(line, end, raw, true, inTimeline, opt)
	case inTimeline:
		m := entryLine.FindStringSubmatch(raw)
		if m == nil {
			d.problem(line, CodePage, "a timeline entry starts with its day: - 2026-12-11: what happened. A fact here carries its mark: <!-- kind=fact -->")
			return
		}
		day, err := time.Parse(time.DateOnly, m[1])
		if err != nil {
			d.problem(line, CodePage, m[1]+" is not a day")
			return
		}
		d.Timeline = append(d.Timeline, Entry{Date: day, Text: Links(d.Path, oneLine(m[2])), Line: line, EndLine: end, Raw: d.rawLines(line, end)})
	case d.Slug == "":
		d.addFact(line, end, raw, true, false, opt)
	}
}

var (
	entryLine  = regexp.MustCompile(`(?s)^(\d{4}-\d{2}-\d{2}):\s+(\S.*)$`)
	itemMarker = regexp.MustCompile(`^\s{0,3}(?:[-*+]|\d{1,9}[.)])(?:\s+|$)`)
	// markAtEnd is a mark at the end of a fact: an HTML comment of key=value pairs.
	markAtEnd = regexp.MustCompile(`\s*<!--\s*([a-z][a-z-]*=[^\n]*?)\s*-->\s*$`)
)

// findMark finds the mark at the end of raw: its contents and where it starts.
func findMark(raw string) (string, int, bool) {
	m := markAtEnd.FindStringSubmatchIndex(raw)
	if m == nil {
		return "", -1, false
	}
	return raw[m[2]:m[3]], m[0], true
}

// rawLines are the file's lines line to end (1-based, both included).
func (d *Doc) rawLines(line, end int) string {
	if line < 1 || end > len(d.Lines) || end < line {
		return ""
	}
	return strings.Join(d.Lines[line-1:end], "\n")
}

// raw is a block's text on one line: its lines joined, an item's marker taken off.
func (d *Doc) raw(line, end int, item bool) string {
	if line < 1 || end > len(d.Lines) || end < line {
		return ""
	}
	parts := make([]string, 0, end-line+1)
	for i := line; i <= end; i++ {
		l := d.Lines[i-1]
		if i == line && item {
			l = itemMarker.ReplaceAllString(l, "")
		}
		parts = append(parts, strings.TrimSpace(l))
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func (d *Doc) addFact(line, end int, raw string, item, inTimeline bool, opt Options) {
	f := Fact{Item: item, Line: line, EndLine: end, InTimeline: inTimeline, Raw: d.rawLines(line, end), Mark: Mark{Has: map[string]bool{}}}
	textPart := raw
	if mark, at, ok := findMark(raw); ok {
		textPart = raw[:at]
		m, problems := ParseMark(mark, opt)
		f.Mark = m
		for _, p := range problems {
			d.problem(end, CodeMark, p)
		}
	}
	f.Text = Links(d.Path, oneLine(textPart))
	if f.Text == "" {
		d.problem(line, CodeMark, "a fact has its text before the mark")
		return
	}
	if utf8.RuneCountInString(f.Text) > 2000 {
		d.problem(line, CodePage, "a fact is at most 2000 characters; split it, or make it a page")
	}
	d.Facts = append(d.Facts, f)
}

// compiled is what memory keeps as the page's compiled truth: the body without the timeline,
// the facts' marks taken off.
func (d *Doc) compiled() string {
	if d.Slug == "" {
		return ""
	}
	lastOfFact := map[int]bool{}
	for _, f := range d.Facts {
		if !f.InTimeline {
			lastOfFact[f.EndLine] = true
		}
	}
	var out []string
	for i := d.FrontLines + 1; i <= len(d.Lines); i++ {
		if d.TimelineLine != 0 && i >= d.TimelineLine && i <= d.TimelineEnd {
			continue
		}
		l := d.Lines[i-1]
		if lastOfFact[i] {
			l = markAtEnd.ReplaceAllString(l, "")
		}
		out = append(out, strings.TrimRight(l, " \t"))
	}
	return Links(d.Path, strings.TrimSpace(collapseBlank(strings.Join(out, "\n"))))
}

// Prose is the page's own text: its compiled truth without its facts, as the user's page
// keeps it while facts come and go.
func (d *Doc) Prose() string {
	if d.Slug == "" {
		return ""
	}
	fact := map[int]bool{}
	for _, f := range d.Facts {
		if !f.InTimeline {
			for l := f.Line; l <= f.EndLine; l++ {
				fact[l] = true
			}
		}
	}
	var out []string
	for i := d.FrontLines + 1; i <= len(d.Lines); i++ {
		if fact[i] || (d.TimelineLine != 0 && i >= d.TimelineLine && i <= d.TimelineEnd) {
			continue
		}
		out = append(out, strings.TrimRight(d.Lines[i-1], " \t"))
	}
	return Links(d.Path, strings.TrimSpace(collapseBlank(strings.Join(out, "\n"))))
}

// collapseBlank leaves at most one blank line in a row.
func collapseBlank(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}

// oneLine is s on one line, its runs of white space one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
