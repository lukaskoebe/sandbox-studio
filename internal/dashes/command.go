package dashes

import (
	"regexp"
	"slices"
	"strings"
)

// Command is a shell command with the em dashes in the messages it certainly writes replaced:
// those of a plain `git commit -m`, and the title and body of `gh pr` and `gh issue`. A message
// counts when it is one quoted word, or the usual "$(cat <<'EOF' … EOF)". Everything else stays
// as it is, since a command may as well look for em dashes; so does all that follows something
// this doesn't read, such as a here-document or a subshell.
func Command(cmd string) string {
	if !strings.Contains(cmd, Em) {
		return cmd
	}
	var b strings.Builder
	at := 0
	for _, w := range messages(cmd) {
		b.WriteString(cmd[at:w.start])
		b.WriteString(Text(cmd[w.start:w.end]))
		at = w.end
	}
	b.WriteString(cmd[at:])
	return b.String()
}

// word is a word of a command: what the shell makes of it, as far as that is plain, and where
// its text is when it is a single quoted string (after a flag's = too).
type word struct {
	text       string
	start, end int // of the quoted text; both 0 when the word isn't one
}

// messages are the words of cmd that are a message, in order.
func messages(cmd string) []word {
	var found []word
	var words []word
	l := lexer{s: cmd}
	for {
		w, kind := l.next()
		if kind == tokenWord {
			words = append(words, w)
			continue
		}
		if kind != tokenUnknown { // a command cut off by something unread may go on
			found = append(found, messagesOf(words)...)
		}
		words = nil
		if kind != tokenSeparator {
			return found
		}
	}
}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// shortMessage is git commit's -m, alone or after flags that take no value, as in -am.
var shortMessage = regexp.MustCompile(`^-[aqsvn]*m$`)

// messagesOf are the messages of one simple command.
func messagesOf(words []word) []word {
	for len(words) > 0 && assignment.MatchString(words[0].text) {
		words = words[1:]
	}
	var isFlag func(string) bool
	var long []string
	switch {
	case len(words) > 1 && words[0].text == "git":
		words = words[1:]
		for len(words) > 1 && (words[0].text == "-C" || words[0].text == "-c") {
			words = words[2:]
		}
		if len(words) == 0 || words[0].text != "commit" {
			return nil
		}
		long = []string{"--message"}
		isFlag = shortMessage.MatchString
	case len(words) > 2 && words[0].text == "gh" && (words[1].text == "pr" || words[1].text == "issue") &&
		slices.Contains([]string{"create", "edit", "comment", "review"}, words[2].text):
		words = words[2:]
		long = []string{"--title", "--body"}
		isFlag = func(f string) bool { return f == "-t" || f == "-b" }
	default:
		return nil
	}
	var out []word
	for i := 1; i < len(words); i++ {
		w := words[i]
		if w.text == "--" {
			break
		}
		if w.end > 0 && isFlag(w.text) { // -m"…"
			out = append(out, w)
			continue
		}
		if w.end == 0 && (isFlag(w.text) || slices.Contains(long, w.text)) {
			if i++; i < len(words) && words[i].end > 0 && words[i].text == "" {
				out = append(out, words[i])
			}
			continue
		}
		if w.end > 0 && slices.ContainsFunc(long, func(f string) bool { return w.text == f+"=" }) {
			out = append(out, w)
		}
	}
	return out
}

const (
	tokenWord      = iota
	tokenSeparator // ends a simple command: ; & | or a new line
	tokenEnd
	tokenUnknown // something the lexer doesn't read; it stops there
)

type lexer struct {
	s string
	i int
}

// next reads the next word or separator.
func (l *lexer) next() (word, int) {
	for l.i < len(l.s) {
		switch c := l.s[l.i]; {
		case c == ' ' || c == '\t' || c == '\r':
			l.i++
			continue
		case strings.HasPrefix(l.s[l.i:], "\\\n"):
			l.i += 2
			continue
		case c == '\n' || c == ';' || c == '&' || c == '|':
			l.i++
			return word{}, tokenSeparator
		case c == '#': // a comment, to the end of the line
			n := strings.IndexByte(l.s[l.i:], '\n')
			if n < 0 {
				n = len(l.s) - l.i
			}
			l.i += n
			continue
		}
		return l.word()
	}
	return word{}, tokenEnd
}

// word reads one word. Its text is its bare part: a quoted part's bounds are kept instead, and
// only when it is the word's one quoted part and its last.
func (l *lexer) word() (word, int) {
	var w word
	var bare strings.Builder
	quoted := 0
	for l.i < len(l.s) {
		c := l.s[l.i]
		switch {
		case strings.IndexByte(" \t\r\n;|", c) >= 0:
			return ends(w, bare.String(), quoted), tokenWord
		case c == '&':
			if b := bare.String(); strings.HasSuffix(b, ">") { // 2>&1
				bare.WriteByte(c)
				l.i++
				continue
			}
			return ends(w, bare.String(), quoted), tokenWord
		case c == '`' || c == '(' || c == ')' || strings.HasPrefix(l.s[l.i:], "<<") || strings.HasPrefix(l.s[l.i:], "$'") || strings.HasPrefix(l.s[l.i:], `$"`):
			return word{}, tokenUnknown
		case c == '\\':
			if l.i+1 >= len(l.s) {
				return word{}, tokenUnknown
			}
			bare.WriteString(l.s[l.i : l.i+2])
			l.i += 2
			if quoted > 0 {
				quoted++ // something follows the quotes
			}
		case c == '\'' || c == '"':
			start, end, next := quotedPart(l.s, l.i)
			if next < 0 {
				return word{}, tokenUnknown
			}
			w.start, w.end = start, end
			l.i = next
			quoted++
		default:
			bare.WriteByte(c)
			l.i++
			if quoted > 0 {
				quoted++
			}
		}
	}
	return ends(w, bare.String(), quoted), tokenWord
}

// ends is a finished word: one with more than one quoted part, or more after it, has no bounds.
// Its text then can't be a flag either.
func ends(w word, bare string, quoted int) word {
	if quoted > 1 {
		return word{text: "\x00" + bare}
	}
	w.text = bare
	return w
}

// quotedPart is the bounds of the text between the quotes that open at s[i], and where the word
// goes on; next is -1 for what this doesn't read. In double quotes a command substitution is
// only read when it is all there is and has the form $(cat <<'EOF' … EOF).
func quotedPart(s string, i int) (start, end, next int) {
	start = i + 1
	if s[i] == '\'' {
		n := strings.IndexByte(s[start:], '\'')
		if n < 0 {
			return 0, 0, -1
		}
		return start, start + n, start + n + 1
	}
	if strings.HasPrefix(s[start:], "$(") {
		return hereMessage(s, start)
	}
	for j := start; j < len(s); j++ {
		switch {
		case s[j] == '\\':
			j++
		case s[j] == '`' || strings.HasPrefix(s[j:], "$("):
			return 0, 0, -1
		case s[j] == '"':
			return start, j, j + 1
		}
	}
	return 0, 0, -1
}

var hereOpen = regexp.MustCompile(`^\$\(cat <<-?[ \t]*(?:'([A-Za-z_][A-Za-z0-9_]*)'|"([A-Za-z_][A-Za-z0-9_]*)")[ \t]*\n`)

// hereMessage reads $(cat <<'EOF' … EOF)" at s[i:]. The delimiter has to be quoted, so that the
// shell takes the text as it stands.
func hereMessage(s string, i int) (start, end, next int) {
	m := hereOpen.FindStringSubmatch(s[i:])
	if m == nil {
		return 0, 0, -1
	}
	delim := m[1] + m[2]
	start = i + len(m[0])
	for at := start; at <= len(s); {
		line, _, more := strings.Cut(s[at:], "\n")
		rest := strings.TrimLeft(line, "\t")
		if rest == delim || strings.HasPrefix(rest, delim+")") {
			after := strings.TrimLeft(s[at+strings.Index(line, delim)+len(delim):], " \t\n")
			if !strings.HasPrefix(after, `)"`) {
				return 0, 0, -1
			}
			return start, at, len(s) - len(after) + 2
		}
		if !more {
			break
		}
		at += len(line) + 1
	}
	return 0, 0, -1
}
