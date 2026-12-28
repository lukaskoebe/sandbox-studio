// Package dashes replaces the em dashes in what agents write with hyphens, for the setting
// "Replace em dashes" (docs/harnesses.md#em-dashes). It is all pure functions with no
// dependencies: the guest agent runs them in the harnesses' pre-tool hooks, and Studio on the
// calls that pass it on the host.
package dashes

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Em is the em dash.
const Em = "—"

// maxWord is how far back an em dash's word is looked at to tell whether it is an address.
const maxWord = 2048

// Text is text with its em dashes replaced: "a — b" and "a—b" become "a - b", "3—5" becomes
// "3-5", and one that starts a line becomes "- ". One that is code about em dashes, or part of
// an address or a {{placeholder}}, stays: see stays.
func Text(text string) string { return replace(text, nil) }

// New is Text for text that takes the place of old: an em dash old has too, beside the same
// word on either side, is kept rather than written, and stays.
func New(text, old string) string {
	if !strings.Contains(text, Em) {
		return text
	}
	c := contextsOf(old)
	return replace(text, func(l, r string) bool {
		return l != "" && c.left[l] || r != "" && c.right[r] || c.both[[2]string{l, r}]
	})
}

// Over is New for a whole file written over old. A file has many words, so an em dash is only
// taken for one old has when the words on both its sides are the same.
func Over(text, old string) string {
	if !strings.Contains(text, Em) {
		return text
	}
	c := contextsOf(old)
	return replace(text, func(l, r string) bool { return c.both[[2]string{l, r}] })
}

// contexts are the words beside each em dash of a text.
type contexts struct {
	left, right map[string]bool
	both        map[[2]string]bool
}

func contextsOf(text string) contexts {
	c := contexts{map[string]bool{}, map[string]bool{}, map[[2]string]bool{}}
	each(text, func(start, end int) {
		l, r := beside(text, start, end)
		c.left[l], c.right[r], c.both[[2]string{l, r}] = true, true, true
	})
	return c
}

// each calls f with the bounds of every run of em dashes in text.
func each(text string, f func(start, end int)) {
	for at := 0; ; {
		i := strings.Index(text[at:], Em)
		if i < 0 {
			return
		}
		start := at + i
		end := start + len(Em)
		for strings.HasPrefix(text[end:], Em) {
			end += len(Em)
		}
		f(start, end)
		at = end
	}
}

// space is a space within a line.
func space(r rune) bool { return r != '\n' && r != '\r' && unicode.IsSpace(r) }

// inWord is a character of a word beside an em dash.
func inWord(r rune) bool { return !unicode.IsSpace(r) && r != '—' }

// beside is the word before the em dashes at start:end and the one after, each with the spaces
// between; empty at the start or end of a line.
func beside(text string, start, end int) (left, right string) {
	before := strings.TrimRightFunc(text[:start], space)
	if word := strings.TrimRightFunc(before, inWord); word != before {
		left = text[len(word):start]
	}
	after := strings.TrimLeftFunc(text[end:], space)
	if rest := strings.TrimLeftFunc(after, inWord); rest != after {
		right = text[end : len(text)-len(rest)]
	}
	return left, right
}

func replace(text string, kept func(left, right string) bool) string {
	if !strings.Contains(text, Em) {
		return text
	}
	var b strings.Builder
	at := 0
	each(text, func(start, end int) {
		b.WriteString(text[at:start])
		at = end
		if stays(text, start, end) {
			b.WriteString(text[start:end])
			return
		}
		if kept != nil && kept(beside(text, start, end)) {
			b.WriteString(text[start:end])
			return
		}
		prev, _ := utf8.DecodeLastRuneInString(text[:start])
		next, _ := utf8.DecodeRuneInString(text[end:])
		if digit(prev) && digit(next) {
			b.WriteByte('-')
			return
		}
		before := strings.TrimRightFunc(text[:start], space)
		startsLine := before == "" || strings.HasSuffix(before, "\n") || strings.HasSuffix(before, "\r")
		if !startsLine && !space(prev) {
			b.WriteByte(' ')
		}
		b.WriteByte('-')
		if end < len(text) && !unicode.IsSpace(next) {
			b.WriteByte(' ')
		}
	})
	b.WriteString(text[at:])
	return b.String()
}

func digit(r rune) bool { return r >= '0' && r <= '9' }

// quotes are the characters that make an em dash alone between them code about em dashes: a
// string, a character, or a pattern as in s/—/-/.
var quotes = map[rune]rune{'"': '"', '\'': '\'', '`': '`', '/': '/', '“': '”', '‘': '’'}

// stays tells whether the em dashes at start:end are no punctuation: alone in quotes, at the
// edge of a [character class] or beside an en dash in one, or in an address or a {{placeholder}}.
func stays(text string, start, end int) bool {
	prev, _ := utf8.DecodeLastRuneInString(text[:start])
	next, _ := utf8.DecodeRuneInString(strings.TrimPrefix(text[end:], `\`)) // \" in a string of JSON
	if q, ok := quotes[prev]; ok && next == q {
		return true
	}
	if prev == '[' || next == ']' || prev == '–' || next == '–' {
		return true
	}
	before := text[max(0, start-maxWord):start]
	word := before[strings.LastIndexFunc(before, unicode.IsSpace)+1:]
	if strings.Contains(word, "://") {
		return true
	}
	line := before[strings.LastIndexByte(before, '\n')+1:]
	return strings.LastIndex(line, "{{") > strings.LastIndex(line, "}}")
}

// Patch is a patch in the apply_patch format with the em dashes of its added lines replaced.
// One that a removed or context line of the same hunk has too stays. Text without the format's
// first line is left alone.
func Patch(patch string) string {
	if !strings.Contains(patch, Em) || !strings.Contains(patch, "*** Begin Patch") {
		return patch
	}
	lines := strings.SplitAfter(patch, "\n")
	inPatch := false
	for i := 0; i < len(lines); {
		if !inPatch || header(lines[i]) {
			inPatch = inPatch || strings.HasPrefix(lines[i], "*** Begin Patch")
			i++
			continue
		}
		end := i
		var old strings.Builder
		for ; end < len(lines) && !header(lines[end]); end++ {
			if l := lines[end]; strings.HasPrefix(l, "-") || strings.HasPrefix(l, " ") {
				old.WriteString(l[1:])
			}
		}
		for ; i < end; i++ {
			if strings.HasPrefix(lines[i], "+") {
				lines[i] = "+" + New(lines[i][1:], old.String())
			}
		}
	}
	return strings.Join(lines, "")
}

// header is a line that starts a file or a hunk of a patch.
func header(line string) bool {
	return strings.HasPrefix(line, "*** ") || strings.HasPrefix(line, "@@")
}
