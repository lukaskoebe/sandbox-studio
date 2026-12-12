package studiorepo

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Read-only sections: Studio's text inside a free file, between these markers, in markdown or
// in a file with # comments (YAML, a schedule).
var (
	sectionBegin = []string{"<!-- studio:begin generated -->", "# studio:begin generated"}
	sectionEnd   = []string{"<!-- studio:end -->", "# studio:end"}
)

type section struct {
	line int // of its begin marker, 1-based
	body string
}

// sections finds a file's read-only sections; a marker out of place is an error.
func sections(b []byte) ([]section, error) {
	var out []section
	open := -1
	var body strings.Builder
	n := 0
	for l := range strings.Lines(string(b)) {
		n++
		t := strings.TrimSpace(l)
		switch {
		case isMarker(t, sectionBegin):
			if open > 0 {
				return nil, fmt.Errorf("line %d: a section starts inside the one from line %d", n, open)
			}
			open = n
			body.Reset()
		case isMarker(t, sectionEnd):
			if open < 0 {
				return nil, fmt.Errorf("line %d: a section ends that didn't start", n)
			}
			out = append(out, section{open, body.String()})
			open = -1
		case open > 0:
			body.WriteString(l)
		}
	}
	if open > 0 {
		return nil, fmt.Errorf("line %d: the section doesn't end", open)
	}
	return out, nil
}

func isMarker(t string, markers []string) bool {
	for _, m := range markers {
		if t == m {
			return true
		}
	}
	return false
}

// checkSections refuses a change to a read-only section, and a section the teammate adds.
func checkSections(ch Change) []Diagnostic {
	if !bytes.Contains(ch.New, []byte("studio:")) && !bytes.Contains(ch.Old, []byte("studio:")) {
		return nil
	}
	e := func(line int, format string, args ...any) []Diagnostic {
		return []Diagnostic{{Path: ch.Path, Line: line, Severity: Error, Code: CodeSection, Message: fmt.Sprintf(format, args...)}}
	}
	now, err := sections(ch.New)
	if err != nil {
		return e(0, "read-only section markers out of place (%v); put back the section as Studio wrote it", err)
	}
	was, _ := sections(ch.Old)
	for i, s := range now {
		if i >= len(was) {
			return e(s.line, "only Studio adds a read-only section (studio:begin … studio:end)")
		}
		if s.body != was[i].body {
			return e(s.line, "the text between studio:begin and studio:end is Studio's; put it back as it was and write outside it")
		}
	}
	if len(now) < len(was) {
		return e(was[len(now)].line, "a read-only section was removed; put it back as Studio wrote it")
	}
	return nil
}

// note is the form of a comment the teammate adds to a comments file:
// "# note (Iris, 2026-12-12): always create tickets in English".
var note = regexp.MustCompile(`^#\s*[A-Za-z][\w-]*\s+\(([^,()]+),\s*(\d{4}-\d{2}-\d{2})\):\s*\S`)

// checkComments allows a comments file only new and changed comments, each signed with the
// teammate's name and a date.
func checkComments(ch Change, author string) []Diagnostic {
	e := func(line int, format string, args ...any) Diagnostic {
		return Diagnostic{Path: ch.Path, Line: line, Severity: Error, Code: CodeComments, Message: fmt.Sprintf(format, args...)}
	}
	if ch.added() {
		return []Diagnostic{e(0, "Studio writes the tool definitions; you may only add comments to its files")}
	}
	oldDoc, err := withoutComments(ch.Old)
	if err != nil {
		// Studio's own file doesn't parse: nothing the teammate did, and nothing to compare.
		return nil
	}
	newDoc, err := withoutComments(ch.New)
	if err != nil {
		return []Diagnostic{e(0, "not valid YAML: %v", err)}
	}
	if !bytes.Equal(oldDoc, newDoc) {
		return []Diagnostic{e(0, "only comments may change here; the tools, their policy and note are Studio's and the user's. %s", "`git diff` shows what else changed")}
	}
	var out []Diagnostic
	for _, l := range addedLines(ch.Old, ch.New) {
		_, c, ok := strings.Cut(l.text, "#")
		if !ok || strings.TrimSpace(l.text) == "" {
			continue
		}
		c = "#" + c
		m := note.FindStringSubmatch(c)
		switch {
		case m == nil:
			out = append(out, e(l.n, "a comment says who wrote it and when: `# note (%s, %s): …`", nameOr(author), time.Now().Format(time.DateOnly)))
		case author != "" && !strings.EqualFold(strings.TrimSpace(m[1]), author):
			out = append(out, e(l.n, "the comment is signed %q; sign your own comments as %s", strings.TrimSpace(m[1]), author))
		default:
			if _, err := time.Parse(time.DateOnly, m[2]); err != nil {
				out = append(out, e(l.n, "%s is not a date (yyyy-mm-dd)", m[2]))
			}
		}
	}
	return out
}

func nameOr(author string) string {
	if author == "" {
		return "<your name>"
	}
	return author
}

// withoutComments is a YAML document with its comments taken out, encoded again, so two that
// differ only in comments come out the same.
func withoutComments(b []byte) ([]byte, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	strip(&doc)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

func strip(n *yaml.Node) {
	n.HeadComment, n.LineComment, n.FootComment = "", "", ""
	for _, c := range n.Content {
		strip(c)
	}
}
