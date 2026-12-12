package memfile

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Links between pages. In the files a link is a relative markdown link, as git, grep and an
// editor follow it: [API](../project/api.md). Memory keeps [[project/api|API]], which its link
// graph, search and the memory reader read; [[slug]] in a file is read as it is.

var (
	// mdLink is an inline link that isn't a picture, with an optional title.
	mdLink = regexp.MustCompile(`(^|[^!\\])\[([^\[\]\n]{1,200})\]\(\s*<?([^()<>\s]+?)>?(?:\s+"([^"\n]*)")?\s*\)`)
	// wikiLink is [[slug]] or [[slug|label]].
	wikiLink = regexp.MustCompile(`\[\[([^\[\]|\n]{1,128})(?:\|([^\[\]\n]{1,200}))?\]\]`)
)

// LinkSlug is the page a relative link target in file from names, and its scope: "" for the
// teammate's own, "shared" for the shared copy. ok is false for anything else.
func LinkSlug(from, target string) (slug string, shared, ok bool) {
	if strings.Contains(target, "://") || strings.HasPrefix(target, "/") || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "mailto:") {
		return "", false, false
	}
	target, _, _ = strings.Cut(target, "#")
	p := path.Clean(path.Join(path.Dir(from), target))
	if rest, isShared := strings.CutPrefix(p, SharedDir); isShared {
		s := strings.TrimSuffix(rest, ".md")
		if !strings.HasSuffix(rest, ".md") || !slugPattern.MatchString(s) || path.Base(s) == "README" || s == "inbox" {
			return "", false, false
		}
		return s, true, true
	}
	s, isPage := SlugOf(p)
	return s, false, isPage
}

// Links turns the relative links to pages in text, written in file from, into [[slug|label]].
// A link marked stale stays as it is.
func Links(from, text string) string {
	if !strings.Contains(text, "](") {
		return text
	}
	return mdLink.ReplaceAllStringFunc(text, func(m string) string {
		sub := mdLink.FindStringSubmatch(m)
		lead, label, target, title := sub[1], sub[2], sub[3], sub[4]
		if strings.HasPrefix(title, "stale since") {
			return m
		}
		slug, _, ok := LinkSlug(from, target)
		if !ok || strings.ContainsAny(label, "|") {
			return m
		}
		if label == slug {
			return lead + "[[" + slug + "]]"
		}
		return lead + "[[" + slug + "|" + label + "]]"
	})
}

// ToFile turns [[slug|label]] in text into relative links from file from, to the pages find
// knows (by the file it is in), and leaves the others as they are: a link to a page that
// doesn't exist yet stays [[slug]], which memory still reads.
func ToFile(from, text string, find func(slug string) (string, bool)) string {
	if !strings.Contains(text, "[[") {
		return text
	}
	return wikiLink.ReplaceAllStringFunc(text, func(m string) string {
		sub := wikiLink.FindStringSubmatch(m)
		target := strings.ToLower(strings.TrimSpace(sub[1]))
		label := strings.TrimSpace(sub[2])
		if label == "" {
			label = strings.TrimSpace(sub[1])
		}
		to, ok := find(target)
		if !ok || strings.ContainsAny(label, "[]") {
			return m
		}
		return "[" + label + "](" + Rel(from, to) + ")"
	})
}

// Rel is the relative link from file from to file to, both slash paths from the root.
func Rel(from, to string) string {
	fromDir := strings.Split(path.Dir(from), "/")
	if fromDir[0] == "." {
		fromDir = nil
	}
	toParts := strings.Split(to, "/")
	i := 0
	for i < len(fromDir) && i < len(toParts)-1 && fromDir[i] == toParts[i] {
		i++
	}
	return strings.Repeat("../", len(fromDir)-i) + strings.Join(toParts[i:], "/")
}

// Normalize is text as facts are matched: links as their labels, lower case, single spaces.
// A fact whose text Studio wrote with [[api]] and a file that says [api](topic/api.md) are the
// same fact.
func Normalize(text string) string {
	text = wikiLink.ReplaceAllStringFunc(text, func(m string) string {
		sub := wikiLink.FindStringSubmatch(m)
		if strings.TrimSpace(sub[2]) != "" {
			return sub[2]
		}
		return sub[1]
	})
	text = mdLink.ReplaceAllString(text, "$1$2")
	return strings.Join(strings.Fields(strings.ToLower(text)), " ")
}

// Key is text as a claim is compared where trust depends on it: case and every link target
// kept, links to pages in one form ([[slug|label]]), single spaces. Normalize matches a fact
// across rewordings; Key says whether it still says the same thing, so a link's address or
// a word's case changed in a fact the user stated is a change.
func Key(text string) string {
	text = wikiLink.ReplaceAllStringFunc(text, func(m string) string {
		sub := wikiLink.FindStringSubmatch(m)
		slug := strings.ToLower(strings.TrimSpace(sub[1]))
		label := strings.TrimSpace(sub[2])
		if label == "" {
			label = strings.TrimSpace(sub[1])
		}
		return "[[" + slug + "|" + label + "]]"
	})
	return strings.Join(strings.Fields(text), " ")
}

// SameClaim says whether a and b, read from a file, state the same: the same Key and the same
// mark, but for the day observed, which only says when it was last seen. A field a mark leaves
// out is its default.
func SameClaim(a, b Fact) bool {
	if Key(a.Text) != Key(b.Text) {
		return false
	}
	ma, mb := a.Mark, b.Mark
	kind := func(m Mark) string {
		if m.Has[KeyKind] {
			return m.Kind
		}
		return "fact"
	}
	day := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.DateOnly)
	}
	return kind(ma) == kind(mb) && ma.Source == mb.Source && day(ma.ValidFrom) == day(mb.ValidFrom) &&
		day(ma.ValidUntil) == day(mb.ValidUntil) && ma.Context == mb.Context && ma.Attr == mb.Attr &&
		slices.Equal(ma.Entities, mb.Entities)
}
