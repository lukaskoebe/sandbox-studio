package studiorepo

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Links: every relative markdown link in a changed file resolves in the tree the push leaves,
// and no file the push removes is still linked to. Links into live/ are checked for their
// form only: live/ is never in history. A link whose title says "stale since …" is one Studio
// marked (phase 1) and is a warning.

// mdLink is one link of a markdown file.
type mdLink struct {
	line          int
	target, title string
}

var (
	inlineLink = regexp.MustCompile(`!?\[[^\]]*\]\(\s*(<[^>]*>|[^)\s]+)(?:\s+("[^"]*"|'[^']*'))?\s*\)`)
	refDef     = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:\s*(<[^>]*>|\S+)(?:\s+("[^"]*"|'[^']*'))?`)
	fence      = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	codeSpan   = regexp.MustCompile("`+[^`]*`+")
	scheme     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
)

// mdLines calls fn with each line of a markdown file outside code blocks: its number, the
// line without its end, and the same with code spans blanked out (as long, so an offset in one
// is an offset in the other).
func mdLines(md []byte, fn func(n int, line, blanked string)) {
	inFence := ""
	n := 0
	for l := range strings.Lines(string(md)) {
		n++
		l = strings.TrimRight(l, "\r\n")
		if m := fence.FindStringSubmatch(l); m != nil {
			switch {
			case inFence == "":
				inFence = m[1]
			case m[1][0] == inFence[0] && len(m[1]) >= len(inFence):
				inFence = ""
			}
			continue
		}
		if inFence != "" {
			continue
		}
		fn(n, l, codeSpan.ReplaceAllStringFunc(l, func(s string) string { return strings.Repeat(" ", len(s)) }))
	}
}

// links reads the links of a markdown file: inline links and images, and reference
// definitions, outside code blocks and code spans. It is no full CommonMark parser; a link
// it misreads is one it skips.
func links(md []byte) []mdLink {
	var out []mdLink
	mdLines(md, func(n int, _, l string) {
		if m := refDef.FindStringSubmatch(l); m != nil {
			out = append(out, mdLink{n, unangle(m[1]), unquote(m[2])})
			return
		}
		for _, m := range inlineLink.FindAllStringSubmatch(l, -1) {
			out = append(out, mdLink{n, unangle(m[1]), unquote(m[2])})
		}
	})
	return out
}

func unangle(s string) string { return strings.TrimSuffix(strings.TrimPrefix(s, "<"), ">") }

func unquote(s string) string {
	if len(s) >= 2 {
		return s[1 : len(s)-1]
	}
	return s
}

// relative reads a link's target as a path in the repository, relative to from's folder. ok
// is false for a link that isn't to a file of the repository: a URL, an anchor, an absolute
// path. escapes is a relative path that leaves the repository.
func relative(from, target string) (p string, ok, escapes bool) {
	if target == "" || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "/") ||
		strings.HasPrefix(target, "~") || scheme.MatchString(target) {
		return "", false, false
	}
	target, _, _ = strings.Cut(target, "#")
	target, _, _ = strings.Cut(target, "?")
	if t, err := url.PathUnescape(target); err == nil {
		target = t
	}
	if target == "" {
		return "", false, false
	}
	p = path.Join(path.Dir(from), target)
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", true, true
	}
	return p, true, false
}

const (
	maxReferrerFiles = 2000
	maxReferrerBytes = 16 << 20
)

// checkLinks checks the links of the markdown files a push changes, and the links to the files
// it removes; with markStale those are warnings, for Studio to mark.
func checkLinks(final []Change, tip Tree, markStale bool) []Diagnostic {
	var out []Diagnostic
	removed := map[string]bool{}
	changed := map[string]bool{}
	for _, ch := range final {
		changed[ch.Path] = true
		if ch.Deleted {
			removed[ch.Path] = true
			continue
		}
		if !isMarkdown(ch.Path) || ch.Unread || !text(ch.New) {
			continue
		}
		for _, l := range links(ch.New) {
			d, bad := checkLink(ch.Path, l, tip)
			if p, ok, _ := relative(ch.Path, l.target); bad && ok && markStale && removed[p] && d.Severity == Error {
				d.Message = staleMessage(ch.Path, p)
				if relinkable(ch.Path) {
					d.Severity = Warning
				}
			}
			if bad {
				out = append(out, d)
			}
		}
	}
	if len(removed) == 0 {
		return out
	}
	// The files the push removes may be linked to from files it left alone.
	read, bytesRead := 0, 0
	for _, f := range tip.Files() {
		if !isMarkdown(f) || changed[f] {
			continue
		}
		if read >= maxReferrerFiles || bytesRead >= maxReferrerBytes {
			out = append(out, Diagnostic{Path: f, Severity: Warning, Code: CodeLink,
				Message: "too many pages to look for links to the files this push removes; the rest weren't checked"})
			break
		}
		b, ok := tip.Read(f)
		if !ok || !text(b) {
			continue
		}
		read++
		bytesRead += len(b)
		for _, l := range links(b) {
			if p, ok, _ := relative(f, l.target); ok && removed[p] && !stale(l.title) {
				d := Diagnostic{Path: f, Line: l.line, Severity: Error, Code: CodeLink,
					Message: fmt.Sprintf("links to %s, which this push removes; change the link in the same push, or push with -o mark-stale", p)}
				if markStale {
					d.Message = staleMessage(f, p)
					if relinkable(f) {
						d.Severity = Warning
					}
				}
				out = append(out, d)
			}
		}
	}
	return out
}

// staleMessage is what -o mark-stale says of a link in from to p, a file the push removes:
// Studio marks it, unless from is a file Studio doesn't edit for the teammate.
func staleMessage(from, p string) string {
	if !relinkable(from) {
		return fmt.Sprintf("links to %s, which this push removes; Studio marks links only in your own files, so change this one first", p)
	}
	return fmt.Sprintf("links to %s, which this push removes; Studio marks the link stale", p)
}

func isMarkdown(p string) bool { return strings.HasSuffix(strings.ToLower(p), ".md") }

func stale(title string) bool { return strings.HasPrefix(title, "stale since") }

// checkLink checks one link of file from.
func checkLink(from string, l mdLink, tip Tree) (Diagnostic, bool) {
	d := Diagnostic{Path: from, Line: l.line, Severity: Error, Code: CodeLink}
	p, ok, escapes := relative(from, l.target)
	switch {
	case escapes:
		d.Message = l.target + " leads out of the repository; link to files in it, or write the path as text"
		return d, true
	case !ok, p == "live" || strings.HasPrefix(p, "live/"):
		return d, false
	}
	if file, dir := tip.Stat(p); file || dir {
		return d, false
	}
	if stale(l.title) {
		d.Severity, d.Message = Warning, fmt.Sprintf("%s is marked %q", l.target, l.title)
		return d, true
	}
	d.Message = l.target + " does not exist"
	if near := nearest(path.Base(p), tip.List(path.Dir(p))); near != "" {
		d.Message += "; did you mean " + near + "?"
	}
	return d, true
}

// nearest is the name in names closest to name, if one is close: a typo, a missing s.
func nearest(name string, names []string) string {
	best, bestD := "", 4
	slices.Sort(names)
	for _, n := range names {
		if d := distance(strings.ToLower(name), strings.ToLower(n)); d < bestD {
			best, bestD = n, d
		}
	}
	if bestD > max(1, len(name)/4) {
		return ""
	}
	return best
}

// distance is the Levenshtein distance of a and b.
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}
