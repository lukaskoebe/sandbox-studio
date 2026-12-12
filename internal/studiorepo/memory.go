package studiorepo

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
)

// The memory checks (docs/design/studio-repository.md#memory-as-files), for a teammate whose
// memory lives in the repository: every page and the inbox read as memory (internal/memfile,
// a CommonMark parser), with their front matter, marks and timeline; source=user only where
// the user's word is; and the core pages fit their budget.

// Codes of the memory checks.
const (
	CodeFrontMatter = memfile.CodeFrontMatter
	CodePage        = memfile.CodePage
	CodeMark        = memfile.CodeMark
)

var memOptions = memfile.Options{ValidContext: memory.ValidateContext}

// memoryPath says whether p is under memory/ and not in the shared copy.
func memoryPath(p string) bool {
	return strings.HasPrefix(p, memfile.Dir) && !strings.HasPrefix(p, memfile.SharedDir) && p != memfile.Dir+"README.md"
}

// userFacts are the facts marked source=user in the old contents of changes: what the user
// said, which a push may keep or let go, but not change and keep as the user's.
func userFacts(changes []Change) []memfile.Fact {
	var out []memfile.Fact
	for _, ch := range changes {
		if ch.Old == nil || !memfile.IsMemoryFile(ch.Path) {
			continue
		}
		for _, f := range memfile.Parse(ch.Path, ch.Old, memOptions).Facts {
			if f.Mark.Source == memory.TierUser {
				out = append(out, f)
			}
		}
	}
	return out
}

// userPageHint is how a teammate changes a page the user wrote: by proposing it.
const userPageHint = "the user wrote this page, so its text changes when they approve: propose the new text with " +
	"`studio memory page` (its compiled text), which waits for them on Studio's Home. Facts and timeline entries you may add"

// checkMemory checks the memory files of the net change.
func checkMemory(in Input) []Diagnostic {
	var out []Diagnostic
	add := func(p string, line int, code, msg string) {
		out = append(out, Diagnostic{Path: p, Line: line, Severity: Error, Code: code, Message: msg})
	}
	saidByUser := userFacts(in.Final)
	core := false
	for _, ch := range in.Final {
		if !memoryPath(ch.Path) || ch.Deleted {
			if ch.Deleted && ch.Old != nil && memfile.IsMemoryFile(ch.Path) {
				d := memfile.Parse(ch.Path, ch.Old, memOptions)
				if d.Page != nil && d.Page.Core {
					core = true
				}
				if d.Page != nil && d.Page.Source == memory.TierUser && !in.Studio && memoryPath(ch.Path) {
					add(ch.Path, 0, CodePage, "removed: "+userPageHint)
				}
			}
			continue
		}
		if !memfile.IsMemoryFile(ch.Path) {
			add(ch.Path, 0, CodeLayout, memoryLayoutHint(ch.Path))
			continue
		}
		if ch.Unread || !text(ch.New) {
			add(ch.Path, 0, CodePage, "a memory file is markdown text")
			continue
		}
		d := memfile.Parse(ch.Path, ch.New, memOptions)
		for _, p := range d.Problems {
			add(ch.Path, p.Line, p.Code, p.Message)
		}
		if d.Page != nil && d.Page.Core {
			core = true
		}
		if ch.Old != nil {
			if od := memfile.Parse(ch.Path, ch.Old, memOptions); od.Page != nil && od.Page.Core {
				core = true
			}
		}
		if in.Studio {
			continue
		}
		for _, f := range d.Facts {
			if f.Mark.Source == memory.TierUser && !slices.ContainsFunc(saidByUser, func(u memfile.Fact) bool { return memfile.SameClaim(u, f) }) {
				add(ch.Path, f.EndLine, CodeMark, "source=user is for what the user said, word for word with its links and mark, which Studio "+
					"marks when it finds the user's words. A changed fact is yours: mark what you checked yourself source=verified")
			}
		}
		var od *memfile.Doc
		if ch.Old != nil {
			od = memfile.Parse(ch.Path, ch.Old, memOptions)
		}
		userPage := od != nil && od.Page != nil && od.Page.Source == memory.TierUser
		switch {
		case userPage && (d.Page == nil || d.Page.Source != memory.TierUser):
			add(ch.Path, 1, CodeFrontMatter, "keep source: user: "+userPageHint)
		case userPage && d.Prose() != od.Prose():
			add(ch.Path, 1, CodePage, "its text changed: "+userPageHint)
		case !userPage && d.Page != nil && d.Page.Source == memory.TierUser:
			add(ch.Path, 1, CodeFrontMatter, "source: user is for a page the user wrote; leave it out, or say source: verified")
		}
	}
	if core && in.Tip != nil {
		out = append(out, checkCoreBudget(in.Tip)...)
	}
	return out
}

func memoryLayoutHint(p string) string {
	name := strings.TrimSuffix(strings.TrimPrefix(p, memfile.Dir), ".md")
	if path.Base(p) == "README.md" {
		return "memory/ holds pages and inbox.md; Studio writes memory/README.md"
	}
	if !strings.HasSuffix(p, ".md") {
		return "memory/ holds markdown pages, memory/<slug>.md, and inbox.md"
	}
	return fmt.Sprintf("%q can't be a page's slug: lower-case letters, digits, dots, dashes and underscores, in folders such as project/ "+
		"(memory/project/%s.md)", name, strings.ToLower(strings.ReplaceAll(path.Base(name), " ", "-")))
}

// checkCoreBudget refuses core pages that hold more than memory's budget together: they go into
// every session.
func checkCoreBudget(tip Tree) []Diagnostic {
	used, read := 0, 0
	var first string
	for _, f := range tip.Files() {
		if _, ok := memfile.SlugOf(f); !ok {
			continue
		}
		if read >= maxReferrerFiles {
			break
		}
		b, ok := tip.Read(f)
		if !ok {
			continue
		}
		read++
		d := memfile.Parse(f, b, memOptions)
		if d.Page == nil || !d.Page.Core {
			continue
		}
		if first == "" {
			first = f
		}
		used += utf8.RuneCountInString(d.Compiled)
	}
	if used <= memory.CoreBudget {
		return nil
	}
	return []Diagnostic{{Path: first, Line: 1, Severity: Error, Code: CodePage, Message: fmt.Sprintf(
		"core pages (core: true) go into every session and hold %d characters together; these hold %d. "+
			"Shorten them, or take core: true off a page and let search find it", memory.CoreBudget, used)}}
}
