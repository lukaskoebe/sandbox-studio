package studiorepo

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	nethtml "golang.org/x/net/html"

	"github.com/lukaskoebe/sandbox-studio/internal/artifacts"
)

// Links: every relative link of a changed markdown file, HTML page or SVG resolves in the tree the push leaves,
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
	// A footnote ([^1]: text) looks like a reference definition and is none.
	refDef   = regexp.MustCompile(`^ {0,3}\[[^\]^][^\]]*\]:\s*(<[^>]*>|\S+)(?:\s+("[^"]*"|'[^']*'))?`)
	fence    = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	codeSpan = regexp.MustCompile("`+[^`]*`+")
	scheme   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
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

// htmlAttrs are the attributes of an HTML page or SVG that name a file it links to or loads.
var htmlAttrs = map[string]bool{"href": true, "src": true, "xlink:href": true, "poster": true, "data": true}

// htmlLinks reads the links of an HTML page or an SVG: the href, src, xlink:href, poster and
// data attributes of its elements, outside scripts and styles. A value with a template in it
// (${…}, {{…}}) is skipped, and so is <base>.
func htmlLinks(page []byte) []mdLink {
	var out []mdLink
	z := nethtml.NewTokenizer(bytes.NewReader(page))
	line := 1
	for {
		tt := z.Next()
		if tt == nethtml.ErrorToken {
			return out
		}
		at := line
		line += bytes.Count(z.Raw(), []byte("\n"))
		if tt != nethtml.StartTagToken && tt != nethtml.SelfClosingTagToken {
			continue
		}
		name, more := z.TagName()
		if string(name) == "base" {
			continue
		}
		for more {
			var key, val []byte
			key, val, more = z.TagAttr()
			v := strings.TrimSpace(string(val))
			if !htmlAttrs[string(key)] || v == "" || strings.Contains(v, "${") || strings.Contains(v, "{{") {
				continue
			}
			out = append(out, mdLink{line: at, target: v})
		}
	}
}

// fileLinks are the links of the file at p: a markdown file's, an HTML page's or an SVG's.
func fileLinks(p string, b []byte) []mdLink {
	if isMarkdown(p) {
		return links(b)
	}
	return htmlLinks(b)
}

// linkable says whether the link check reads the file at p.
func linkable(p string) bool { return isMarkdown(p) || isPage(p) }

// isPage is an HTML page or an SVG.
func isPage(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".html", ".htm", ".svg":
		return true
	}
	return false
}

// markable says whether Studio marks a link of p to a removed file stale: in the teammate's own
// markdown files only, as the marks are markdown link titles.
func markable(p string) bool { return isMarkdown(p) && relinkable(p) }

// BrokenLinks are the links of the file at p, with contents b, that don't resolve in t: what
// the link check says of them, for the viewer.
func BrokenLinks(t Tree, p string, b []byte) []Diagnostic {
	if !linkable(p) || !text(b) {
		return nil
	}
	var out []Diagnostic
	left := 0
	for _, l := range fileLinks(p, b) {
		if len(out) >= maxLinkProblems {
			left++
			continue
		}
		if d, bad := checkLink(p, l, t); bad {
			out = append(out, d)
		}
	}
	return withLeft(out, p, left)
}

// withLeft adds to a file's link problems, when it has more than maxLinkProblems, one that says
// how many more links weren't checked.
func withLeft(ds []Diagnostic, p string, left int) []Diagnostic {
	if left == 0 {
		return ds
	}
	return append(ds, Diagnostic{Path: p, Severity: Warning, Code: CodeLink,
		Message: fmt.Sprintf("%d more links weren't checked: Studio stops at %d problems a file", left, maxLinkProblems)})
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

// maxLinkProblems is how many link problems Studio reports for one file; past it, one more says
// how many were left.
const maxLinkProblems = 200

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
		if !linkable(ch.Path) || ch.Unread || !text(ch.New) {
			continue
		}
		found, left := 0, 0
		for _, l := range fileLinks(ch.Path, ch.New) {
			if found >= maxLinkProblems {
				left++
				continue
			}
			d, bad := checkLink(ch.Path, l, tip)
			if p, ok, _ := relative(ch.Path, l.target); bad && ok && markStale && removed[p] && d.Severity == Error {
				d.Message = staleMessage(ch.Path, p)
				if markable(ch.Path) {
					d.Severity = Warning
				}
			}
			if bad {
				found++
				out = append(out, d)
			}
		}
		out = withLeft(out, ch.Path, left)
	}
	if len(removed) == 0 {
		return out
	}
	// The files the push removes may be linked to from files it left alone.
	read, bytesRead := 0, 0
	for _, f := range tip.Files() {
		if !linkable(f) || changed[f] {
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
		for _, l := range fileLinks(f, b) {
			if p, ok, _ := relative(f, l.target); ok && removed[p] && !stale(l.title) {
				d := Diagnostic{Path: f, Line: l.line, Severity: Error, Code: CodeLink,
					Message: fmt.Sprintf("links to %s, which this push removes; change the link in the same push, or push with -o mark-stale", p)}
				if markStale {
					d.Message = staleMessage(f, p)
					if markable(f) {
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
	if !isMarkdown(from) {
		return fmt.Sprintf("links to %s, which this push removes; Studio marks links only in markdown files, so change this one first", p)
	}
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
	if isPage(from) && strings.HasPrefix(l.target, "/") && !strings.HasPrefix(l.target, "//") {
		name, isStudio := strings.CutPrefix(l.target, artifacts.Prefix)
		name, _, _ = strings.Cut(name, "#")
		name, _, _ = strings.Cut(name, "?")
		switch {
		case isStudio && artifacts.Has(name):
			return d, false
		case isStudio:
			d.Message = fmt.Sprintf("Studio serves no %s; it has %s", l.target, strings.Join(studioFiles(), ", "))
		default:
			d.Severity = Warning
			d.Message = l.target + " is an absolute path, which doesn't resolve where Studio shows the page; write it relative"
		}
		return d, true
	}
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

// studioFiles are the files of /_studio/ a link names: the stylesheets and the libraries.
func studioFiles() []string {
	out := []string{}
	for _, s := range artifacts.Stylesheets {
		out = append(out, artifacts.Prefix+s)
	}
	out = append(out, artifacts.Prefix+"charts.v1.js")
	for _, l := range artifacts.Libraries {
		out = append(out, artifacts.Prefix+l.File)
	}
	return out
}

// maxSuggestName is the longest name nearest suggests for, or suggests: a file's name is at most
// 255 bytes on the file systems Studio runs on.
const maxSuggestName = 255

// nearest is the name in names closest to name, if one is close: a typo, a missing s. Only names
// whose length is within reach are compared, each comparison stopping once it can't win.
func nearest(name string, names []string) string {
	if len(name) > maxSuggestName {
		return ""
	}
	best, bestD := "", min(4, max(1, len(name)/4)+1)
	lower := strings.ToLower(name)
	slices.Sort(names)
	for _, n := range names {
		if len(n) > maxSuggestName || abs(len(n)-len(name)) >= bestD {
			continue
		}
		if d := distance(lower, strings.ToLower(n), bestD); d < bestD {
			best, bestD = n, d
		}
	}
	return best
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// distance is the Levenshtein distance of a and b, or limit when it is limit or more.
func distance(a, b string, limit int) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		low := cur[0]
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			low = min(low, cur[j])
		}
		if low >= limit {
			return limit
		}
		prev, cur = cur, prev
	}
	return min(prev[len(b)], limit)
}
