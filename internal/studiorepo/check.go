package studiorepo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/memory"
)

// Severities of a Diagnostic. An error refuses the push; a warning is told and lets it through.
const (
	Error   = "error"
	Warning = "warning"
)

// Codes of the checks (docs/design/studio-repository.md#the-checker).
const (
	CodeLayout    = "layout"
	CodeGenerated = "generated"
	CodeGated     = "gated"
	CodeComments  = "comments"
	CodeSection   = "section"
	CodeSize      = "size"
	CodeSecret    = "secret"
	CodeLink      = "link"
	CodeAuthor    = "author"
	// The modules' checks of a file's contents: a schedule's cron line and options, YAML
	// against its schema, a task's folder.
	CodeCron = "cron"
	CodeYAML = "yaml"
	CodeTask = "task"
)

// Skippable are the checks `git push -o skip=<code>` lets a push past: their errors become
// warnings, and the push says so. Never generated, gated, secret or author.
var Skippable = []string{CodeLink, CodeSize}

// MaxFileSize is the largest file the repository takes.
const MaxFileSize = 5 << 20

// Diagnostic is one problem the checker found, printed as git prints a compiler's:
// path:line: error[code]: message.
type Diagnostic struct {
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty" doc:"1-based; 0 for the file as a whole"`
	Severity string `json:"severity" enum:"error,warning"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	// Commit is the commit of a push the problem is in, when the push has several.
	Commit string `json:"commit,omitempty"`
}

func (d Diagnostic) String() string {
	var b strings.Builder
	b.WriteString(d.Path)
	if d.Line > 0 {
		fmt.Fprintf(&b, ":%d", d.Line)
	}
	if d.Path != "" {
		b.WriteString(": ")
	}
	fmt.Fprintf(&b, "%s[%s]: %s", d.Severity, d.Code, d.Message)
	if d.Commit != "" {
		fmt.Fprintf(&b, " (commit %s)", d.Commit)
	}
	return b.String()
}

// Change is one file a commit adds, changes or removes.
type Change struct {
	Path string
	// Old and New are the contents before and after; nil where the file is absent. A file
	// whose contents weren't read (Unread) has nil New too, with Deleted false.
	Old, New []byte
	Deleted  bool
	// Size is the new file's size, read or not.
	Size int64
	// Unread is a file whose new contents the checker didn't get: too large for `studio lint`
	// to send, or for the checker to read, or a link. Its path and size are checked, and when it
	// can be opened (Open) it is scanned for secrets.
	Unread bool
	// Open reads an unread file of a push, for the secret scan; Blob names its contents, which
	// are scanned once however many commits carry them.
	Open func() (io.ReadCloser, error)
	Blob string
}

func (c Change) added() bool { return c.Old == nil && !c.Deleted }

// text reports whether b is text the content checks read: UTF-8 without NUL bytes.
func text(b []byte) bool {
	head := b[:min(len(b), 8000)]
	return bytes.IndexByte(head, 0) < 0 && utf8.Valid(b)
}

// Commit is the changes of one commit, checked as one step.
type Commit struct {
	ID      string // short hash, or "" for `studio lint`'s working tree
	Changes []Change
	// AuthorName and AuthorEmail are the commit's author; empty for `studio lint`.
	AuthorName, AuthorEmail string
	// CommitterEmail is the commit's committer.
	CommitterEmail string
}

// Tree is the repository as a push leaves it, which links are resolved in.
type Tree interface {
	// Stat says whether p is a file or a folder in the tree.
	Stat(p string) (file, dir bool)
	// List names the entries of folder dir ("" for the top).
	List(dir string) []string
	// Files lists every file's path.
	Files() []string
	// Read reads a file.
	Read(p string) ([]byte, bool)
}

// Input is what a check is about.
type Input struct {
	// Branch is the branch the push moves, such as main.
	Branch string
	// Author is the teammate's name, which its comments in a comments file carry.
	Author string
	// Authors are the emails the teammate commits with: every new commit is authored with one
	// of them. Empty skips the author check.
	Authors []string
	// Reserved are emails no commit of a push may carry, as author or committer, whatever
	// Authors says: Studio's own, Studio Memory's and the user's, whose commits memory trusts.
	Reserved []string
	// MarkStale is `git push -o mark-stale`: a link to a file the push removes is a warning,
	// and Studio marks it stale (StaleMarks) instead of refusing the push.
	MarkStale bool
	// Skip are the checks (of Skippable) whose errors are only warnings: `-o skip=<code>`.
	Skip []string
	// Commits are the new commits, each against its first parent.
	Commits []Commit
	// Final is the net change from the branch's old tip (or, for a server-side merge, to the
	// merged tree), and Tip the tree it leaves. The per-file rules check it as well as each
	// commit, so that a merge commit can't carry in what no commit of its own shows; links are
	// checked there only.
	Final []Change
	Tip   Tree
	// Memory says the teammate's memory lives in the repository: its memory files are read as
	// memory and checked (memory.go). Otherwise memory/ takes any markdown.
	Memory bool
	// Studio is a commit Studio makes (CommitChecked): the tiers it writes are its own
	// decision, so source=user isn't the teammate's claim.
	Studio bool
	// Generated lets generated files change: Studio's own commits of them.
	Generated bool
	// Settings says the teammate's settings live in the repository: the settings modules read
	// their files (soul.md, teammate.yaml, tasks/, network/rules.yaml) and check them.
	Settings bool
	// Gated lets gated files change on main: the user's own commits, an edit in Studio or a
	// proposal they approved.
	Gated bool
	// Facts are what Studio knows of the teammate that the checks compare with.
	Facts Facts
	// Environment checks the environment's repository (environment.go): its own layout, every
	// file the user's.
	Environment bool
	// EnvCopies says the environment's settings live in its repository: the copies of its files
	// in a teammate's repository (tools/mcp/*.yaml) are proposals of a change to it on a branch
	// propose/<name>.
	EnvCopies bool
}

// typeOf is a path's file type in the repository in is about.
func (in Input) typeOf(p string) (FileType, bool) {
	if in.Environment {
		return EnvTypeOf(p)
	}
	return TypeOf(p)
}

// Facts are what the checks know of the teammate beyond its files.
type Facts struct {
	// Models are the models the teammate offers: its default and the others. Empty: any.
	Models []string
	// Now is the time the checks and renderers count from, in Studio's time zone; zero is now.
	Now time.Time
	// UserTasks are the folders, tasks/<name>/, of the tasks the user made: their title and
	// brief change on main only through a proposal the user approves (checkTasks), unless
	// ApproveTasks, the teammate's Always approve.
	UserTasks    map[string]bool
	ApproveTasks bool
}

// Check runs the checks on a push or a working tree and returns what it found, errors first.
func Check(in Input) []Diagnostic {
	var out []Diagnostic
	seen := map[string]bool{}
	add := func(d Diagnostic) {
		key := d.Path + "\x00" + fmt.Sprint(d.Line) + "\x00" + d.Code + "\x00" + d.Message
		if !seen[key] {
			seen[key] = true
			out = append(out, d)
		}
	}
	scanned := map[string][]Diagnostic{}
	scan := func(ch Change) []Diagnostic {
		if ch.Blob == "" {
			return scanSecrets(ch)
		}
		ds, ok := scanned[ch.Blob]
		if !ok {
			ds = scanSecrets(ch)
			scanned[ch.Blob] = ds
		}
		out := slices.Clone(ds)
		for i := range out {
			out[i].Path = ch.Path
		}
		return out
	}
	several := len(in.Commits) > 1
	for _, c := range in.Commits {
		if d, bad := checkAuthor(in, c); bad {
			add(d)
		}
		for _, ch := range c.Changes {
			for _, d := range checkChange(in, ch, scan) {
				if several {
					d.Commit = c.ID
				}
				add(d)
			}
		}
	}
	// The net change answers to the same rules: what a commit's own changes show isn't all a
	// merge can bring.
	for _, ch := range in.Final {
		for _, d := range checkChange(in, ch, scan) {
			add(d)
		}
	}
	if in.Tip != nil {
		for _, d := range checkLinks(in.Final, in.Tip, in.MarkStale) {
			add(d)
		}
	}
	for _, d := range checkModules(in) {
		add(d)
	}
	for i, d := range out {
		if d.Severity == Error && slices.Contains(in.Skip, d.Code) && slices.Contains(Skippable, d.Code) {
			out[i].Severity = Warning
			out[i].Message += " (pushed past it with -o skip=" + d.Code + ")"
		}
	}
	slices.SortStableFunc(out, func(a, b Diagnostic) int {
		if a.Severity != b.Severity {
			if a.Severity == Error {
				return -1
			}
			return 1
		}
		return 0
	})
	return out
}

// Errors counts the errors among ds.
func Errors(ds []Diagnostic) int {
	n := 0
	for _, d := range ds {
		if d.Severity == Error {
			n++
		}
	}
	return n
}

// checkAuthor refuses a commit the teammate didn't author: its commits carry its own git
// identity, so that who wrote a line is what git blame says.
func checkAuthor(in Input, c Commit) (Diagnostic, bool) {
	if c.ID == "" {
		return Diagnostic{}, false
	}
	for _, r := range in.Reserved {
		for _, e := range []string{c.AuthorEmail, c.CommitterEmail} {
			if r != "" && strings.EqualFold(strings.TrimSpace(r), strings.TrimSpace(e)) {
				return Diagnostic{Severity: Error, Code: CodeAuthor, Commit: c.ID, Message: fmt.Sprintf(
					"made as <%s>, which is Studio's or the user's: only they commit as it. Commit as yourself; "+
						"`git commit --amend --no-edit --reset-author` mends the last one", e)}, true
			}
		}
	}
	if len(in.Authors) == 0 {
		return Diagnostic{}, false
	}
	for _, a := range in.Authors {
		if strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(c.AuthorEmail)) {
			return Diagnostic{}, false
		}
	}
	return Diagnostic{Severity: Error, Code: CodeAuthor, Commit: c.ID, Message: fmt.Sprintf(
		"authored by %s <%s>; commits here are %s's own, as <%s>. "+
			"`git commit --amend --no-edit --reset-author` mends the last one, "+
			"`git rebase -r origin/main --exec 'git commit --amend --no-edit --reset-author'` all of them",
		c.AuthorName, c.AuthorEmail, nameOr(in.Author), in.Authors[0])}, true
}

// checkChange runs the per-file checks: the class rules, the size and secrets. scan scans an
// unread file for secrets.
func checkChange(in Input, ch Change, scan func(Change) []Diagnostic) []Diagnostic {
	e := func(code string, line int, format string, args ...any) Diagnostic {
		return Diagnostic{Path: ch.Path, Line: line, Severity: Error, Code: code, Message: fmt.Sprintf(format, args...)}
	}
	if why := unportable(ch.Path); why != "" && !ch.Deleted {
		return []Diagnostic{e(CodeLayout, 0, "%s; a clone on Windows couldn't check it out. Rename it", why)}
	}
	t, ok := in.typeOf(ch.Path)
	switch {
	case !ok && in.Environment:
		return []Diagnostic{e(CodeLayout, 0, "%s", envLayoutHint(ch.Path))}
	case !ok:
		return []Diagnostic{e(CodeLayout, 0, "%s", layoutHint(ch.Path))}
	case t.Class == Ignored:
		return []Diagnostic{e(CodeLayout, 0, "live/ is written by Studio into your checkout and never committed; it is in .gitignore")}
	case t.Class == Generated && in.Generated:
	case t.Class == Generated:
		return []Diagnostic{e(CodeGenerated, 0, "Studio writes this file (%s). %s", t.About, generatedHint(t))}
	case t.Class == Gated && strings.EqualFold(in.Branch, Branch) && !in.Gated:
		if in.Settings {
			return []Diagnostic{e(CodeGated, 0, "this file changes on main only with the user's approval: push the change to a branch "+
				"propose/<name> (git push origin HEAD:propose/<name>), and Studio shows it to them as a proposal")}
		}
		return []Diagnostic{e(CodeGated, 0, "this file changes on main only with the user's approval: %s. Other branches take it", t.Propose)}
	}
	var out []Diagnostic
	if ch.Size > MaxFileSize {
		out = append(out, e(CodeSize, 0, "%d MiB; a file in the Studio repository is at most %d MiB. Keep large files in /workspace", ch.Size>>20, MaxFileSize>>20))
	}
	// A copy of the environment's file on a proposal branch proposes a change to it.
	proposesEnv := t.Class == Comments && in.EnvCopies && strings.HasPrefix(in.Branch, "propose/")
	if ch.Deleted {
		if t.Class == Comments && !in.Generated && !proposesEnv {
			out = append(out, e(CodeComments, 0, "Studio writes the tool definitions; you may only add comments"))
		}
		return out
	}
	// Every byte is scanned for secrets, text or not; skip=size skips no scan.
	if ch.Unread {
		if ch.Open != nil {
			out = append(out, scan(ch)...)
		}
	} else {
		out = append(out, checkSecrets(ch)...)
	}
	if ch.Unread || !text(ch.New) {
		if t.Class == Comments && !in.Generated {
			out = append(out, e(CodeComments, 0, "not a YAML text file"))
		}
		return out
	}
	out = append(out, checkSections(ch)...)
	switch {
	case t.Class == Comments && proposesEnv:
		out = append(out, checkProposedMCP(ch)...)
	case t.Class == Comments && !in.Generated:
		out = append(out, checkComments(ch, in.Author)...)
	}
	return out
}

// windowsReserved are the names Windows keeps for devices, with any extension: NUL.md is NUL.
var windowsReserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³])(\.|$)`)

// unportable says why a path can't be a file on Windows, or "" when it can: a part named as a
// device, one ending in a dot or a space, or a character Windows doesn't take.
func unportable(p string) string {
	for _, part := range strings.Split(p, "/") {
		switch {
		case windowsReserved.MatchString(part):
			return fmt.Sprintf("%q is a name Windows keeps for a device", part)
		case strings.HasSuffix(part, ".") || strings.HasSuffix(part, " "):
			return fmt.Sprintf("%q ends in a dot or a space, which Windows drops", part)
		case strings.ContainsFunc(part, func(r rune) bool { return r < 0x20 || strings.ContainsRune(`<>:"\|?*`, r) }):
			return fmt.Sprintf("%q has a character Windows doesn't take in a file name (<>:\"\\|?* or a control character)", part)
		}
	}
	return ""
}

func generatedHint(t FileType) string {
	switch {
	case t.Propose != "":
		return "To change it, " + t.Propose + "."
	case strings.HasSuffix(t.Match, "README.md"):
		return "Put your own text in the files beside it."
	}
	return "Leave it as it is."
}

// secretLike are credential-shaped texts: memory's API keys and placeholders, and private keys,
// as memory refuses them before it writes (memory.SecretLike).
var secretLike = memory.SecretLike

// checkSecrets refuses credential-shaped text on the lines a change adds.
func checkSecrets(ch Change) []Diagnostic {
	var out []Diagnostic
	for _, l := range addedLines(ch.Old, ch.New) {
		for _, re := range secretLike {
			if m := re.FindString(l.text); m != "" {
				out = append(out, Diagnostic{Path: ch.Path, Line: l.n, Severity: Error, Code: CodeSecret,
					Message: fmt.Sprintf("%s… looks like a credential. Keys and tokens never go in a repository: Studio keeps them as secrets, which the user adds", m[:min(len(m), 6)])})
				break
			}
		}
	}
	return out
}

// CheckSecretText refuses credential-shaped text in text, as a push of it to path would be
// refused. A settings page checks what it keeps with it, so that what it keeps in the database
// can always move into the environment's repository.
func CheckSecretText(path string, text []byte) []Diagnostic {
	return checkSecrets(Change{Path: path, New: text})
}

// Chunks of an unread file the secret scan reads at a time, overlapping by scanOverlap so that a
// key across two chunks is found.
const (
	scanChunk   = 1 << 20
	scanOverlap = 4 << 10
)

// scanSecrets scans an unread file for credential-shaped text, a chunk at a time. A file it
// can't read is refused: what isn't scanned doesn't land.
func scanSecrets(ch Change) []Diagnostic {
	refuse := func(msg string) []Diagnostic {
		return []Diagnostic{{Path: ch.Path, Severity: Error, Code: CodeSecret, Message: msg}}
	}
	r, err := ch.Open()
	if err != nil {
		return refuse("Studio could not read this file to scan it for credentials; push it again")
	}
	defer r.Close()
	buf := make([]byte, 0, scanChunk+scanOverlap)
	chunk := make([]byte, scanChunk)
	for {
		n, err := io.ReadFull(r, chunk)
		buf = append(buf, chunk[:n]...)
		for _, re := range secretLike {
			if m := re.Find(buf); m != nil {
				return refuse(fmt.Sprintf("%s… looks like a credential. Keys and tokens never go in a repository: Studio keeps them as secrets, which the user adds", m[:min(len(m), 6)]))
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return refuse("Studio could not read this file to scan it for credentials; push it again")
		}
		keep := min(len(buf), scanOverlap)
		buf = append(buf[:0], buf[len(buf)-keep:]...)
	}
}

type line struct {
	n    int
	text string
}

// addedLines are the lines of new that old doesn't have, as many times as new has them more.
func addedLines(old, new []byte) []line {
	have := map[string]int{}
	for l := range strings.Lines(string(old)) {
		have[strings.TrimRight(l, "\r\n")]++
	}
	var out []line
	n := 0
	for l := range strings.Lines(string(new)) {
		n++
		l = strings.TrimRight(l, "\r\n")
		if have[l] > 0 {
			have[l]--
			continue
		}
		out = append(out, line{n, l})
	}
	return out
}
