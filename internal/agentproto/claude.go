package agentproto

import (
	"bytes"
	"regexp"
	"strings"
)

// KindClaudeSignOut (host → guest): no request line. The guest deletes the copy of Claude Code's
// sign-in that a fork brought along, without reading it, and replies like KindKill. A fork starts
// signed out: two computers that share one sign-in invalidate each other when one refreshes it.
const KindClaudeSignOut = "claude-sign-out"

// ClaudeCredentials is where Claude Code keeps a terminal-only teammate's sign-in, relative to
// the home: an access token and a refresh token for the user's Claude account. The guest never
// hands it to Studio: Files, downloads, commands Studio runs and the home's export leave it
// out (docs/harnesses.md, terminal only).
const ClaudeCredentials = ".claude/.credentials.json"

// claudeTokenShape matches Claude Code's OAuth access and refresh tokens. Only the shape is
// known: Studio never sees a real one to compare with.
var claudeTokenShape = regexp.MustCompile(`sk-ant-o(?:at|rt)\d{2}-[A-Za-z0-9_-]{20,}`)

// HasClaudeToken reports whether text holds something shaped like Claude Code's sign-in.
func HasClaudeToken(text string) bool { return claudeTokenShape.MatchString(text) }

// MaskClaudeTokens replaces what looks like Claude Code's sign-in in text with asterisks of its
// length, so what Studio keeps or shows of the text never holds one.
func MaskClaudeTokens(text string) string {
	if !strings.Contains(text, "sk-ant-o") {
		return text
	}
	return claudeTokenShape.ReplaceAllStringFunc(text, func(m string) string { return strings.Repeat("*", len(m)) })
}

// MaskClaudeTokenBytes is MaskClaudeTokens on bytes.
func MaskClaudeTokenBytes(b []byte) []byte {
	if !bytes.Contains(b, []byte("sk-ant-o")) {
		return b
	}
	return claudeTokenShape.ReplaceAllFunc(b, func(m []byte) []byte { return bytes.Repeat([]byte("*"), len(m)) })
}
