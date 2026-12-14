package agentproto

// KindClaudeSignOut (host → guest): no request line. The guest deletes the copy of Claude Code's
// sign-in that a fork brought along, without reading it, and replies like KindKill. A fork starts
// signed out: two computers that share one sign-in invalidate each other when one refreshes it.
const KindClaudeSignOut = "claude-sign-out"

// ClaudeCredentials is where Claude Code keeps a terminal-only teammate's sign-in, relative to
// the home: an access token and a refresh token for the user's Claude account. The guest never
// hands it to Studio: Files, downloads, commands Studio runs and the home's export leave it
// out (docs/harnesses.md, terminal only).
const ClaudeCredentials = ".claude/.credentials.json"
