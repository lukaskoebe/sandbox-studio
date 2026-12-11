package agentproto

import (
	"fmt"
	"unicode/utf8"
)

// ClipText is text a tool result carries, at most max bytes of it: when it is longer, its start,
// cut at a character, then "…(truncated, N more characters)", with rest in the parentheses when
// given, as where to read the whole. A tool's result stays in the agent's context for the rest
// of its session, so a result that copies text someone wrote caps each piece of it.
func ClipText(text string, max int, rest string) string {
	if len(text) <= max {
		return text
	}
	n := max
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	more := utf8.RuneCountInString(text[n:])
	if rest != "" {
		return fmt.Sprintf("%s…(truncated, %d more characters; %s)", text[:n], more, rest)
	}
	return fmt.Sprintf("%s…(truncated, %d more characters)", text[:n], more)
}
