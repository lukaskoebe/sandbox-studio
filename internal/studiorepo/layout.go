// Package studiorepo is a teammate's Studio repository (docs/design/studio-repository.md): the
// layout of its files and their classes, the checks a push and `studio lint` answer with, and
// the files Studio generates. It knows no transport: internal/gitreview serves the repository
// at git.studio.internal and calls Check before a branch moves.
package studiorepo

import (
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

// SchemaVersion is the version of the layout and the file formats, kept in .studio/schema.yaml.
// A release that changes a format raises it and commits the migration as Studio (Upgrade).
const SchemaVersion = 3

// schemaNotes say what each layout version changed, as the message of the commit that brings
// a repository to it.
var schemaNotes = map[int]string{
	2: "one-time/ takes a folder per day (one-time/<yyyy-mm-dd>/), projects/ a folder per project,\n" +
		"and a task's notes are tasks/<name>/notes/<yyyy-mm-dd>.md. The READMEs say what goes where,\n" +
		"with an example, and how to push.",
	3: "memory/ holds your memory as files once the user moves it here: a page per topic,\n" +
		"memory/<slug>.md, in folders such as memory/project/, with front matter, facts marked\n" +
		"<!-- kind=… -->, and a ## Timeline; memory/inbox.md for facts no page holds yet.\n" +
		"memory/README.md has the format. The READMEs of one-time/ and projects/ say how Studio\n" +
		"shows artifacts (pages, SVG, CSV, JSON) and how to write a page for it.",
}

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
	// Match is a slash-separated pattern: * is one path segment (path.Match), ** any number,
	// <date> a day as yyyy-mm-dd and <name> a name (a letter or digit, then letters, digits,
	// dots, dashes and underscores).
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
	{Match: "memory/**/*.md", Class: Free, About: "your memory: a page per topic, memory/<slug>.md (front matter, what holds now, dated entries), and inbox.md for facts no page holds yet"},
	{Match: "tasks/<name>/schedule", Class: Gated, About: "when a task runs: one cron line, and an options line (until= runs= jitter=)",
		Propose: "`studio task schedule` asks the user"},
	{Match: "tasks/<name>/task.md", Class: Free, About: "a task: front matter (status, model, thread) and its brief"},
	{Match: "tasks/<name>/notes/<date>.md", Class: Free, About: "a run's notes, one file per day"},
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
	{Match: "projects/<name>/**", Class: Free, About: "long-lived work of your own, code included, one folder per project"},
	{Match: "one-time/<date>/**", Class: Free, About: "one-off reports and results, in a folder per day"},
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
// segment as path.Match does, a ** segment matches any number of segments, at least one when
// it is the pattern's last, and <date> and <name> match a day and a name within a segment.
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
		if !matchSegment(pat[0], segs[0]) {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

const (
	datePart = "<date>"
	namePart = "<name>"
)

var (
	segmentRes   sync.Map // pattern segment → *regexp.Regexp
	placeholders = regexp.MustCompile(`<date>|<name>|\*`)
)

// matchSegment matches one segment: by path.Match, or, with a placeholder in it, as a regular
// expression whose days must be real ones.
func matchSegment(pat, seg string) bool {
	if !strings.Contains(pat, "<") {
		ok, err := path.Match(pat, seg)
		return err == nil && ok
	}
	re, ok := segmentRes.Load(pat)
	if !ok {
		var b strings.Builder
		b.WriteString("^")
		last := 0
		for _, m := range placeholders.FindAllStringIndex(pat, -1) {
			b.WriteString(regexp.QuoteMeta(pat[last:m[0]]))
			switch pat[m[0]:m[1]] {
			case datePart:
				b.WriteString(`(\d{4}-\d{2}-\d{2})`)
			case namePart:
				b.WriteString(`[A-Za-z0-9][A-Za-z0-9._-]*`)
			default:
				b.WriteString(`[^/]*`)
			}
			last = m[1]
		}
		b.WriteString(regexp.QuoteMeta(pat[last:]) + "$")
		re, _ = segmentRes.LoadOrStore(pat, regexp.MustCompile(b.String()))
	}
	m := re.(*regexp.Regexp).FindStringSubmatch(seg)
	if m == nil {
		return false
	}
	for _, d := range m[1:] {
		if !isDate(d) {
			return false
		}
	}
	return true
}

// isDate reports whether s is a day, yyyy-mm-dd.
func isDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// layoutHint says where a path that has no place probably belongs.
func layoutHint(p string) string {
	segs := strings.Split(p, "/")
	if len(segs) == 1 {
		segs[0] = ""
	}
	switch segs[0] {
	case "one-time":
		if len(segs) == 2 {
			return "a one-off result goes in a folder per day: one-time/<yyyy-mm-dd>/" + segs[1]
		}
		return segs[1] + " is not a day; one-off results go in one-time/<yyyy-mm-dd>/, such as one-time/" + time.Now().Format(time.DateOnly) + "/"
	case "projects":
		if len(segs) == 2 {
			return "a project is a folder: projects/<name>/" + segs[1]
		}
		return segs[1] + " can't name a project; a name starts with a letter or digit and has letters, digits, dots, dashes and underscores"
	case "tasks":
		if len(segs) == 4 && segs[2] == "notes" {
			return "a run's notes are one file per day: tasks/" + segs[1] + "/notes/<yyyy-mm-dd>.md"
		}
		return "a task has task.md, schedule and notes/<yyyy-mm-dd>.md in tasks/<name>/"
	}
	return "nothing in the Studio repository goes here. Work of your own goes in projects/<name>/, a one-off result in one-time/<yyyy-mm-dd>/; README.md has the layout"
}
