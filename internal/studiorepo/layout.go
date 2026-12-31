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
const SchemaVersion = 9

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
	4: "Your settings can live here once the user moves them: soul.md (your instructions), teammate.yaml,\n" +
		"tasks/<name>/task.md and schedule (a cron line and options), tasks/check-ins/schedule and\n" +
		"network/rules.yaml. Studio runs what they say. A change to a gated file is a proposal: push it to a\n" +
		"branch propose/<name>, and the user approves or declines it. tasks/README.md has the formats.",
	5: "live/approvals/<kind>/open.md, in your checkout only, lists the requests of yours that wait for the\n" +
		"user, with the file that would settle them for good. activity/<yyyy-mm>.csv has a row per decision,\n" +
		"added once a day (activity/README.md has the columns). Once your settings live here, the user's lasting\n" +
		"answer to a network request is their commit to network/rules.yaml.",
	6: "Once the environment's settings live in a repository of their own, Studio copies the files of it that\n" +
		"concern you here, naming the environment's commit they came from: tools/mcp/<slug>.yaml for each MCP\n" +
		"server you have, and network/environment/ for the rules and settings every computer gets. Add signed\n" +
		"comments beside a tool; a change to a server is a proposal on a branch propose/<name>.",
	7: "apps/<name>/app.yaml is an app you keep for the user: a page of this repository, or a program in your\n" +
		"computer, which jobs/<name>.yaml describes. The user approves the app; its page, its code and its job\n" +
		"are yours to change. apps/README.md has the format.",
	8: "reminders/, watches/, secrets.md, chats/ and tools/shell/ are gone from the layout: Studio never read or\n" +
		"wrote them. `studio remind` sets a reminder; a watch is started with the MCP tool it watches.",
	9: "browser/rules.yaml is what your browser may do on a site without asking, or never. Once your settings live\n" +
		"here, the user's lasting answer to a browser request is their commit to it.",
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
	case "apps":
		return "an app is one file, apps/<name>/app.yaml; its page and its code go in projects/<name>/"
	case "reminders":
		return "Studio reads no reminders from files: `studio remind` sets one"
	case "watches":
		return "Studio reads no watches from files: `studio mcp watch` starts one"
	case "jobs":
		return "a job is one file, jobs/<name>.yaml"
	}
	return "nothing in the Studio repository goes here. Work of your own goes in projects/<name>/, a one-off result in one-time/<yyyy-mm-dd>/; README.md has the layout"
}
