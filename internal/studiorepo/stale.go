package studiorepo

import (
	"fmt"
	"sort"
	"strings"
)

// Stale-link marks (docs/design/studio-repository.md#the-checker): when a push removes a file
// on purpose (`git push -o mark-stale`), Studio marks each link to it in place, in the link's
// title, so the file stays valid markdown and `grep '"stale since'` finds them all:
//
//	[deploys](deploys.md "stale since 3f2a9c1: page removed")
//
// A marked link is a warning to the checker. When the file is back, Studio takes the mark off
// (Relinks).

// staleTitle is the title of a link to a file that commit removed.
func staleTitle(p, commit string) string {
	what := "file"
	if strings.HasPrefix(p, "memory/") {
		what = "page"
	}
	return fmt.Sprintf("stale since %s: %s removed", commit[:min(7, len(commit))], what)
}

// Relinks are the markdown files of tip whose links Studio rewrites after a push, by path, with
// their new contents: links to a file in removed (path → the commit that removed it) are
// marked stale, and marked links to a file that exists again lose their mark. It reads at most
// as many files as the link check does, and only free files (relinkable).
func Relinks(tip Tree, removed map[string]string) map[string][]byte {
	out := map[string][]byte{}
	read, bytesRead := 0, 0
	for _, f := range tip.Files() {
		if !isMarkdown(f) || !relinkable(f) {
			continue
		}
		if read >= maxReferrerFiles || bytesRead >= maxReferrerBytes {
			break
		}
		b, ok := tip.Read(f)
		if !ok || !text(b) {
			continue
		}
		read++
		bytesRead += len(b)
		if nb, changed := relink(f, b, tip, removed); changed {
			out[f] = nb
		}
	}
	return out
}

// relinkable says whether Studio may mark the links of file p: only in the teammate's free
// files. A gated file changes only with the user's approval, a generated one is Studio's own
// and written whole, a comments file takes only comments.
func relinkable(p string) bool {
	t, ok := TypeOf(p)
	return ok && t.Class == Free
}

// RelinkPaths are the paths of Relinks, sorted, for an answer.
func RelinkPaths(files map[string][]byte) []string {
	out := make([]string, 0, len(files))
	for p := range files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// relink rewrites the links of markdown file from: marks those to removed files, unmarks
// marked ones whose file is back.
func relink(from string, md []byte, tip Tree, removed map[string]string) ([]byte, bool) {
	if len(removed) == 0 && !strings.Contains(string(md), "stale since") {
		return md, false
	}
	edits := map[int]string{} // line number → new line
	mdLines(md, func(n int, line, blanked string) {
		// title is the new title of a link to target, now t: "" takes a mark off, keep leaves it.
		const keep = "\x00"
		title := func(target, t string) string {
			p, ok, escapes := relative(from, unangle(target))
			if !ok || escapes {
				return keep
			}
			if commit, gone := removed[p]; gone && !stale(unquote(t)) {
				return staleTitle(p, commit)
			}
			if stale(unquote(t)) {
				if file, dir := tip.Stat(p); file || dir {
					return ""
				}
			}
			return keep
		}
		rewrite := func(line string, ms [][]int, ref bool) string {
			// Right to left, so the offsets before an edit stay as they were.
			for i := len(ms) - 1; i >= 0; i-- {
				m := ms[i]
				t := ""
				if m[4] >= 0 {
					t = line[m[4]:m[5]]
				}
				nt := title(line[m[2]:m[3]], t)
				if nt == keep {
					continue
				}
				end := m[1] - 1 // the closing parenthesis
				if ref {
					end = m[1]
				}
				rest := line[end:]
				if nt != "" {
					nt = ` "` + nt + `"`
				}
				line = line[:m[3]] + nt + rest
			}
			return line
		}
		var nl string
		if m := refDef.FindStringSubmatchIndex(blanked); m != nil {
			nl = rewrite(line, [][]int{m}, true)
		} else {
			nl = rewrite(line, inlineLink.FindAllStringSubmatchIndex(blanked, -1), false)
		}
		if nl != line {
			edits[n] = nl
		}
	})
	if len(edits) == 0 {
		return md, false
	}
	var b strings.Builder
	n := 0
	for l := range strings.Lines(string(md)) {
		n++
		if nl, ok := edits[n]; ok {
			end := l[len(strings.TrimRight(l, "\r\n")):]
			b.WriteString(nl + end)
			continue
		}
		b.WriteString(l)
	}
	return []byte(b.String()), true
}

// Removed is each file a push removes for good, with the commit that removed it (the last of
// its commits that did), or tip when none of them did, as for a merge.
func Removed(in Input, tip string) map[string]string {
	out := map[string]string{}
	for _, ch := range in.Final {
		if ch.Deleted {
			out[ch.Path] = tip
		}
	}
	for _, c := range in.Commits {
		for _, ch := range c.Changes {
			if _, gone := out[ch.Path]; gone && ch.Deleted && c.ID != "" {
				out[ch.Path] = c.ID
			}
		}
	}
	return out
}
