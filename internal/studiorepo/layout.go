// Package studiorepo is a teammate's Studio repository (docs/design/studio-repository.md): the
// layout of its files and their classes, the checks a push and `studio lint` answer with, and
// the files Studio generates. It knows no transport: internal/gitreview serves the repository
// at git.studio.internal and calls Check before a branch moves.
package studiorepo

import (
	"path"
	"strings"
)

// SchemaVersion is the version of the layout and the file formats, kept in .studio/schema.yaml.
// A release that changes a format raises it and commits the migration as Studio.
const SchemaVersion = 1

// Class says who may change a file and how.
type Class string

const (
	// Free files the teammate commits and pushes to main.
	Free Class = "free"
	// Gated files reach main only through a merged proposal.
	Gated Class = "gated"
	// Generated files only Studio commits.
	Generated Class = "generated"
	// Comments files take YAML comments from the teammate, attributed; the rest is Studio's.
	Comments Class = "comments"
	// Ignored paths are in the checkout but never in history (live/).
	Ignored Class = "ignored"
)

// FileType is a kind of file in the repository: where it goes, its class, and what it is.
type FileType struct {
	// Match is a slash-separated pattern: * is one path segment (path.Match), ** any number.
	Match string
	Class Class
	// About says what goes here, for the READMEs and the checker's answers.
	About string
	// Propose, for a gated file, is how the teammate proposes a change today.
	Propose string
}

// Layout is the repository's file types; the first that matches a path is its type. A path
// that matches none has no place in the repository.
var Layout = []FileType{
	{Match: "README.md", Class: Generated, About: "what this repository is, its layout and rules"},
	{Match: "*/README.md", Class: Generated, About: "what goes in the folder"},
	{Match: ".gitignore", Class: Generated, About: "keeps live/ out of history"},
	{Match: ".studio/**", Class: Generated, About: "schema versions and the link-check state"},
	{Match: "soul.md", Class: Gated, About: "your instructions: who you are and how you work",
		Propose: "`studio soul propose` asks the user"},
	{Match: "teammate.yaml", Class: Gated, About: "your settings: models, security level, browser, memory, git identity, computer defaults",
		Propose: "the user changes them in your settings"},
	{Match: "memory/shared/**", Class: Generated, About: "a copy of the memory shared by every teammate",
		Propose: "`studio memory share` proposes a fact for it"},
	{Match: "memory/*.md", Class: Free, About: "your memory: one page per topic (front matter, what holds now, dated entries), and inbox.md for facts no page holds yet"},
	{Match: "tasks/*/schedule", Class: Gated, About: "when a task runs: one cron line, and an options line (until= runs= jitter=)",
		Propose: "`studio task schedule` asks the user"},
	{Match: "tasks/*/task.md", Class: Free, About: "a task: front matter (status, model, thread) and its brief"},
	{Match: "tasks/*/notes/*.md", Class: Free, About: "a run's notes, one file per day"},
	{Match: "tools/shell/**", Class: Generated, About: "the commands you have, such as studio, and how to use them"},
	{Match: "tools/mcp/*.yaml", Class: Comments, About: "an MCP server's tools; add a comment such as `# note (<your name>, <yyyy-mm-dd>): …` beside a tool"},
	{Match: "jobs/*.yaml", Class: Free, About: "permanent jobs: command, dir, port, restart, max-retries"},
	{Match: "watches/*.yaml", Class: Free, About: "lasting watches"},
	{Match: "reminders/*.md", Class: Free, About: "reminders: due: and thread: in front matter; deleting one cancels it"},
	{Match: "secrets.md", Class: Generated, About: "the names, variables and scopes of the secrets you have, never their values"},
	{Match: "chats/**", Class: Generated, About: "summaries of your sessions"},
	{Match: "activity/**", Class: Generated, About: "one row per decision on your requests"},
	{Match: "network/rules.yaml", Class: Gated, About: "the network rules that apply to you",
		Propose: "`studio suggest rule-add` asks the user"},
	{Match: "browser/sites/*.md", Class: Free, About: "what you know about a site, one file per domain"},
	{Match: "projects/**", Class: Free, About: "long-lived work of your own, code included, one folder per project"},
	{Match: "one-time/**", Class: Free, About: "one-off reports and results, in a folder per day (one-time/<yyyy-mm-dd>/)"},
	{Match: "live/**", Class: Ignored, About: "what changes from outside: open approvals, ~/forge, the catalogue; never committed"},
}

// TypeOf finds a path's file type.
func TypeOf(p string) (FileType, bool) {
	for _, t := range Layout {
		if Match(t.Match, p) {
			return t, true
		}
	}
	return FileType{}, false
}

// Match reports whether the slash-separated path p matches pattern: * matches within one
// segment as path.Match does, and a ** segment matches any number of segments, at least one
// when it is the pattern's last.
func Match(pattern, p string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

func matchSegments(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			if len(pat) == 1 {
				return len(segs) > 0
			}
			for i := 0; i <= len(segs); i++ {
				if matchSegments(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], segs[0]); err != nil || !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}
