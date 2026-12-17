package memfile

import (
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// WantFact is a fact as memory has it, to be written into a file.
type WantFact struct {
	// Text is memory's text, links as [[slug|label]].
	Text string
	// Mark has every field memory keeps; Entities nil means the file's default: the page's own
	// entity on a page, none in the inbox.
	Mark Mark
}

// WantEntry is a timeline entry as memory has it.
type WantEntry struct {
	Date time.Time
	Text string
}

// Want is what a file should hold: what memory has for it.
type Want struct {
	Page *Page // nil for the inbox
	// Compiled is memory's compiled truth of the page. When it isn't what the file reads as,
	// memory's was changed, and the file's text besides its facts and timeline becomes it.
	Compiled string
	Facts    []WantFact
	Timeline []WantEntry
}

// Agrees says whether reading fact f gives memory what w has: a field the mark leaves out
// counts as its default, and for the day observed and an inferred source as whatever memory
// has.
func Agrees(f Fact, w WantFact) bool {
	if f.Text != w.Text {
		return false
	}
	has := func(k string) bool { return f.Mark.Has[k] }
	sameDay := func(a, b time.Time) bool {
		return a.UTC().Format(time.DateOnly) == b.UTC().Format(time.DateOnly) && a.IsZero() == b.IsZero()
	}
	kind := "fact"
	if has(KeyKind) {
		kind = f.Mark.Kind
	}
	switch {
	case kind != w.Mark.Kind:
		return false
	case has(KeySource) && f.Mark.Source != w.Mark.Source:
		return false
	case !has(KeySource) && w.Mark.Source != "" && w.Mark.Source != "inferred":
		// A fact memory holds as the user's or as checked says so in the file, which the push
		// checks read.
		return false
	case has(KeyObserved) && !sameDay(f.Mark.Observed, w.Mark.Observed):
		return false
	case !sameDay(f.Mark.ValidFrom, w.Mark.ValidFrom), !sameDay(f.Mark.ValidUntil, w.Mark.ValidUntil):
		return false
	case f.Mark.Context != w.Mark.Context, f.Mark.Attr != w.Mark.Attr:
		return false
	}
	if !has(KeyEntity) {
		return w.Mark.Entities == nil
	}
	return w.Mark.Entities != nil && slices.EqualFunc(f.Mark.Entities, w.Mark.Entities, strings.EqualFold)
}

// FrontMatter is a page's front matter as Studio writes it, with its fences.
func FrontMatter(p Page) string {
	type fm struct {
		Title  string `yaml:"title"`
		Kind   string `yaml:"kind"`
		Core   bool   `yaml:"core,omitempty"`
		Source string `yaml:"source,omitempty"`
	}
	b, _ := yaml.Marshal(fm(p))
	return "---\n" + string(b) + "---"
}

// FactLine is how Studio writes a fact: a list item, or a paragraph, ending in its mark.
func FactLine(w WantFact, toFile func(string) string, item bool) string {
	m := w.Mark
	if m.Kind == "" {
		m.Kind = "fact"
	}
	line := oneLine(toFile(w.Text)) + " <!-- " + m.String() + " -->"
	if item {
		return "- " + line
	}
	return line
}

// EntryLine is how Studio writes a timeline entry.
func EntryLine(e WantEntry, toFile func(string) string) string {
	return "- " + e.Date.UTC().Format(time.DateOnly) + ": " + oneLine(toFile(e.Text))
}

// Reconcile is the file cur (nil for none) with what want says, changed as little as it can:
// facts and entries that read as want has them keep their lines, the others are rewritten,
// removed or added, and the text besides them changes only when want's compiled truth isn't
// what the file reads as. toFile writes memory's links as the file's. changed is false when
// the file is as it should be.
func Reconcile(cur *Doc, want Want, toFile func(string) string) (out []byte, changed bool) {
	if toFile == nil {
		toFile = func(s string) string { return s }
	}
	if cur == nil {
		var facts, entries []string
		want.Compiled, want.Facts = inPlace(want, toFile)
		for _, w := range want.Facts {
			facts = append(facts, FactLine(w, toFile, true))
		}
		for _, e := range want.Timeline {
			entries = append(entries, EntryLine(e, toFile))
		}
		return []byte(render(want, toFile, facts, entries)), true
	}
	// Facts: each of the file's that memory has keeps its place.
	used := make([]bool, len(want.Facts))
	var kept []keptFact
	var drop []Fact
	for _, f := range cur.Facts {
		n := Normalize(f.Text)
		i := slices.IndexFunc(want.Facts, func(w WantFact) bool { return Normalize(w.Text) == n })
		for i >= 0 && used[i] {
			j := slices.IndexFunc(want.Facts[i+1:], func(w WantFact) bool { return Normalize(w.Text) == n })
			if j < 0 {
				i = -1
				break
			}
			i += 1 + j
		}
		if i < 0 {
			drop = append(drop, f)
			continue
		}
		used[i] = true
		k := keptFact{f: f}
		if !Agrees(f, want.Facts[i]) {
			k.line = FactLine(want.Facts[i], toFile, f.Item)
		}
		kept = append(kept, k)
	}
	var added []WantFact
	for i, w := range want.Facts {
		if !used[i] {
			added = append(added, w)
		}
	}
	// Timeline entries the same way.
	usedE := make([]bool, len(want.Timeline))
	var keptE, dropE []Entry
	for _, e := range cur.Timeline {
		n := Normalize(e.Text)
		i := slices.IndexFunc(want.Timeline, func(w WantEntry) bool { return Normalize(w.Text) == n && sameDate(w.Date, e.Date) })
		for i >= 0 && usedE[i] {
			j := slices.IndexFunc(want.Timeline[i+1:], func(w WantEntry) bool { return Normalize(w.Text) == n && sameDate(w.Date, e.Date) })
			if j < 0 {
				i = -1
				break
			}
			i += 1 + j
		}
		if i < 0 {
			dropE = append(dropE, e)
			continue
		}
		usedE[i] = true
		keptE = append(keptE, e)
	}
	var addedE []WantEntry
	for i, w := range want.Timeline {
		if !usedE[i] {
			addedE = append(addedE, w)
		}
	}
	frontChanged := want.Page != nil && (cur.Page == nil || cur.FrontLines == 0 || cur.Page.Title != want.Page.Title ||
		cur.Page.Kind != want.Page.Kind || cur.Page.Core != want.Page.Core || cur.Page.Source != want.Page.Source)
	proseChanged := want.Page != nil && strings.TrimSpace(want.Compiled) != cur.Compiled

	if proseChanged {
		// Memory's text replaces the file's; the facts and entries keep their lines.
		var facts, entries []string
		for _, k := range kept {
			if !k.f.InTimeline {
				facts = append(facts, k.text())
			}
		}
		for _, w := range added {
			facts = append(facts, FactLine(w, toFile, true))
		}
		for _, k := range kept {
			if k.f.InTimeline {
				entries = append(entries, k.text())
			}
		}
		for _, e := range keptE {
			entries = append(entries, e.Raw)
		}
		for _, e := range addedE {
			entries = append(entries, EntryLine(e, toFile))
		}
		return []byte(render(want, toFile, facts, entries)), true
	}
	if !frontChanged && len(drop) == 0 && len(added) == 0 && len(dropE) == 0 && len(addedE) == 0 &&
		!slices.ContainsFunc(kept, func(k keptFact) bool { return k.line != "" }) {
		return nil, false
	}

	// Edit the lines in place.
	lines := cur.Lines
	del := map[int]bool{}
	repl := map[int]string{}
	after := map[int][]string{}
	for _, f := range drop {
		for l := f.Line; l <= f.EndLine; l++ {
			del[l] = true
		}
	}
	for _, e := range dropE {
		for l := e.Line; l <= e.EndLine; l++ {
			del[l] = true
		}
	}
	for _, k := range kept {
		if k.line == "" {
			continue
		}
		repl[k.f.Line] = k.line
		for l := k.f.Line + 1; l <= k.f.EndLine; l++ {
			del[l] = true
		}
	}
	var head []string
	if frontChanged {
		fm := strings.Split(FrontMatter(*want.Page), "\n")
		if cur.FrontLines > 0 {
			repl[1] = strings.Join(fm, "\n")
			for l := 2; l <= cur.FrontLines; l++ {
				del[l] = true
			}
		} else {
			head = append(fm, "")
		}
	}
	if len(added) > 0 {
		var newLines []string
		for _, w := range added {
			newLines = append(newLines, FactLine(w, toFile, true))
		}
		at := 0 // after which line
		for _, k := range kept {
			if !k.f.InTimeline && k.f.Item {
				at = max(at, k.f.EndLine)
			}
		}
		switch {
		case at > 0:
			after[at] = append(after[at], newLines...)
		case cur.TimelineLine > 0:
			after[cur.TimelineLine-1] = append(after[cur.TimelineLine-1], append(append([]string{""}, newLines...), "")...)
		default:
			end := len(lines)
			after[end] = append(after[end], append([]string{""}, newLines...)...)
		}
	}
	tail := []string{}
	if len(addedE) > 0 {
		var newLines []string
		for _, e := range addedE {
			newLines = append(newLines, EntryLine(e, toFile))
		}
		lastE := 0
		for _, e := range keptE {
			lastE = max(lastE, e.EndLine)
		}
		switch {
		case lastE > 0:
			after[lastE] = append(after[lastE], newLines...)
		case cur.TimelineLine > 0:
			after[cur.TimelineLine] = append(after[cur.TimelineLine], append([]string{""}, newLines...)...)
		default:
			tail = append(append([]string{"", "## Timeline", ""}, newLines...), tail...)
		}
	}
	var b []string
	b = append(b, head...)
	b = append(b, after[0]...)
	for i, l := range lines {
		n := i + 1
		if r, ok := repl[n]; ok {
			b = append(b, r)
		} else if !del[n] {
			b = append(b, l)
		}
		b = append(b, after[n]...)
	}
	b = append(b, tail...)
	return []byte(tidy(b)), true
}

// keptFact is a fact of the file that memory has: line is how it is rewritten, "" when its
// lines stay.
type keptFact struct {
	f    Fact
	line string
}

func (k keptFact) text() string {
	if k.line != "" {
		return k.line
	}
	return k.f.Raw
}

func sameDate(a, b time.Time) bool {
	return a.UTC().Format(time.DateOnly) == b.UTC().Format(time.DateOnly)
}

// render writes a whole file: the front matter, the compiled truth's text besides the facts,
// the facts' lines and the timeline's.
func render(want Want, toFile func(string) string, facts, entries []string) string {
	var b []string
	if want.Page != nil {
		b = append(b, FrontMatter(*want.Page), "")
		if prose := proseOf(want, toFile); prose != "" {
			b = append(b, prose, "")
		}
	} else {
		b = append(b, "# Inbox", "")
	}
	if len(facts) > 0 {
		b = append(b, facts...)
		b = append(b, "")
	}
	if want.Page != nil && len(entries) > 0 {
		b = append(b, "## Timeline", "")
		b = append(b, entries...)
	}
	return tidy(b)
}

// proseOf is want's compiled truth without the lines that are its facts, as the file's text.
func proseOf(want Want, toFile func(string) string) string {
	facts := map[string]bool{}
	for _, w := range want.Facts {
		facts[Normalize(w.Text)] = true
	}
	var out []string
	for l := range strings.SplitSeq(want.Compiled, "\n") {
		t := itemMarker.ReplaceAllString(l, "")
		if facts[Normalize(t)] && strings.TrimSpace(t) != "" {
			continue
		}
		out = append(out, l)
	}
	return strings.TrimSpace(collapseBlank(toFile(strings.Join(out, "\n"))))
}

// inPlace is want's compiled truth with the list items that are its facts written as their
// lines, where they stand, and the facts it doesn't hold that way.
func inPlace(want Want, toFile func(string) string) (string, []WantFact) {
	if want.Page == nil || len(want.Facts) == 0 {
		return want.Compiled, want.Facts
	}
	lines := strings.Split(want.Compiled, "\n")
	used := make([]bool, len(want.Facts))
	seen := map[string]bool{}
	var out []string
	fences(lines, func(i int, fenced bool) {
		l := lines[i]
		// Only an item of one line: what goes on below it is part of its text.
		alone := i+1 == len(lines) || strings.TrimSpace(lines[i+1]) == "" || itemMarker.MatchString(lines[i+1]) || strings.HasPrefix(lines[i+1], "#")
		m := itemMarker.FindString(l)
		if fenced || m == "" || !alone {
			out = append(out, l)
			return
		}
		n := Normalize(l[len(m):])
		j := slices.IndexFunc(want.Facts, func(w WantFact) bool { return Normalize(w.Text) == n })
		switch {
		case n == "" || j < 0:
			out = append(out, l)
		case seen[n]: // the line twice
		default:
			seen[n], used[j] = true, true
			out = append(out, m+strings.TrimPrefix(FactLine(want.Facts[j], toFile, true), "- "))
		}
	})
	var rest []WantFact
	for j, w := range want.Facts {
		if !used[j] {
			rest = append(rest, w)
		}
	}
	return strings.Join(out, "\n"), rest
}

// fences calls do for each line, with whether it is in or opens or closes fenced code.
func fences(lines []string, do func(i int, fenced bool)) {
	fence := ""
	for i, l := range lines {
		t := strings.TrimSpace(l)
		switch {
		case fence == "" && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")):
			fence = t[:3]
			do(i, true)
		case fence != "" && strings.HasPrefix(t, fence):
			fence = ""
			do(i, true)
		default:
			do(i, fence != "")
		}
	}
}

// Refold is a page's compiled truth with each of the facts keep as a list item of one line
// where it stands, also one its file wrapped or had as a paragraph, and without those of drop.
func Refold(compiled string, keep, drop []string) string {
	facts := map[string]bool{} // whether it stays
	for _, t := range drop {
		facts[Normalize(t)] = false
	}
	for _, t := range keep {
		facts[Normalize(t)] = true
	}
	delete(facts, "")
	lines := strings.Split(compiled, "\n")
	var out []string
	next := 0
	fences(lines, func(i int, fenced bool) {
		if i < next {
			return
		}
		if !fenced && strings.TrimSpace(lines[i]) != "" {
			m := itemMarker.FindString(lines[i])
			end := i + 1 // the lines that may be one fact with this one
			for end < len(lines) && strings.TrimSpace(lines[end]) != "" && !itemMarker.MatchString(lines[end]) && !strings.HasPrefix(lines[end], "#") {
				end++
			}
			for ; end > i; end-- {
				text := strings.Join(append([]string{lines[i][len(m):]}, lines[i+1:end]...), " ")
				stays, ok := facts[Normalize(text)]
				if !ok {
					continue
				}
				if stays {
					if m == "" {
						m = "- "
					}
					out = append(out, m+oneLine(text))
				}
				next = end
				return
			}
		}
		out = append(out, lines[i])
	})
	return strings.TrimSpace(collapseBlank(strings.Join(out, "\n")))
}

// tidy joins lines into a file: no blank line twice in a row outside fenced code, none at the
// start or end, one newline at the end.
func tidy(lines []string) string {
	var out []string
	fence := ""
	for _, l := range lines {
		for sub := range strings.SplitSeq(l, "\n") {
			t := strings.TrimSpace(sub)
			if fence == "" && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")) {
				fence = t[:3]
			} else if fence != "" && strings.HasPrefix(t, fence) {
				fence = ""
			}
			if fence == "" && t == "" && (len(out) == 0 || strings.TrimSpace(out[len(out)-1]) == "") {
				continue
			}
			out = append(out, strings.TrimRight(sub, " \t"))
		}
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n") + "\n"
}
