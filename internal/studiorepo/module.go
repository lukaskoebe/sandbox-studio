package studiorepo

import (
	"path"
	"slices"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
)

// The module interface (docs/design/studio-repository.md#modules). A module is a part of Studio
// that keeps files in a teammate's repository: memory, tasks, the teammate's settings, its
// network rules. It declares its file types, and for each: where the files go (Match), who may
// change them (Class), what the checker asks of their contents (Check), how a proposal shows a
// change to one (Render), and which settings operation a change stands for (Operation), whose
// tier approving it needs. What Studio does when a change lands on main (on-land) needs the
// database, so the host's package that owns the rows registers it under the module's name
// (internal/configrepo); the module says only that it has one (Lands). Its part of the
// READMEs is Readme.

// FileType is a kind of file in the repository: where it goes, its class, and what it is.
type FileType struct {
	// Match is a slash-separated pattern: * is one path segment (path.Match), ** any number,
	// <date> a day as yyyy-mm-dd and <name> a name (a letter or digit, then letters, digits,
	// dots, dashes and underscores).
	Match string
	Class Class
	// About says what goes here, for the READMEs and the checker's answers.
	About string
	// Propose, for a gated file, is how the teammate proposes a change while its settings live
	// in the database. With them in the repository, a branch propose/<name> is the way.
	Propose string
	// What names a file of the type in a word or two, for a proposal's card: Schedule,
	// Instructions, Settings.
	What string
	// Check checks the contents of a file of the type that a push adds or changes, as the push
	// leaves it (Input.Final), when the module is Active. Nil: only the class rules.
	Check func(in Input, ch Change) []Diagnostic
	// Render shows a change to a file of the type in a proposal: a renderer's name and its
	// data (approvals.ProposedFile). Nil, or a nil result: the diff.
	Render func(r RenderInput) *approvals.ProposedFile
	// Operation is the settings operation (internal/api/tiers.go) a change to the file stands
	// for: approving a proposal that changes it needs that operation's tier.
	Operation string
}

// RenderInput is a change a proposal shows: the file's contents on main and on the proposal's
// branch, nil where it is absent.
type RenderInput struct {
	Path     string
	Old, New []byte
	// Tree is the proposal's tree, for what the file refers to.
	Tree Tree
	// Facts are what Studio knows of the teammate, such as now and its time zone.
	Facts Facts
}

// Readme is a module's part of a folder's README.md: its introduction, and what follows the
// list of its file types.
type Readme struct {
	Intro, More string
}

// Module is a part of Studio that keeps files in the repository.
type Module struct {
	Name string
	// Types are its file types; across modules, the first type that matches a path is its type.
	Types []FileType
	// Readme is its part of the READMEs, by folder: Studio writes a README.md in each.
	Readme map[string]Readme
	// Active says the module reads its files for this push: Check, CheckPush and on-land run
	// then. Nil: always.
	Active func(in Input) bool
	// CheckPush checks what a push changes across the module's files, once per push, when
	// Active.
	CheckPush func(in Input) []Diagnostic
	// Lands says Studio applies the module's files when they change on main, while Active.
	Lands bool
}

// active reports whether m reads its files for in.
func (m Module) active(in Input) bool { return m.Active == nil || m.Active(in) }

// settingsActive is Active for the modules whose files become the teammate's settings once they
// live in the repository.
func settingsActive(in Input) bool { return in.Settings }

// Modules are the repository's modules, in the order their types match.
var Modules = []Module{
	{Name: "repository", Types: []FileType{
		{Match: "README.md", Class: Generated, About: "what this repository is, its layout and rules"},
		{Match: "*/README.md", Class: Generated, About: "what goes in the folder"},
		{Match: ".gitignore", Class: Generated, About: "keeps live/ out of history"},
		{Match: ".studio/**", Class: Generated, About: "schema versions and the link-check state"},
	}},
	{Name: "soul", Active: settingsActive, Lands: true, Types: []FileType{
		{Match: SoulFile, Class: Gated, About: "your instructions: who you are and how you work",
			Propose: "`studio soul propose` asks the user", What: "Instructions",
			Check: checkSoul, Render: renderSoul, Operation: "updateTeammate"},
	}},
	{Name: "settings", Active: settingsActive, Lands: true, Types: []FileType{
		{Match: SettingsFile, Class: Gated, About: "your settings: models, security level, browser, memory, git identity",
			Propose: "the user changes them in your settings", What: "Settings",
			Check: checkSettingsFile, Render: renderSettings, Operation: "updateTeammate"},
	}},
	{Name: "memory", Active: func(in Input) bool { return in.Memory }, CheckPush: checkMemory, Lands: true,
		Readme: map[string]Readme{"memory": {Intro: "Your memory as files: a page per topic, and an inbox for facts no page holds yet.", More: memoryReadme}},
		Types: []FileType{
			{Match: "memory/shared/**", Class: Generated, About: "a copy of the memory shared by every teammate",
				Propose: "`studio memory share` proposes a fact for it"},
			{Match: "memory/**/*.md", Class: Free, About: "your memory: a page per topic, memory/<slug>.md (front matter, what holds now, dated entries), and inbox.md for facts no page holds yet"},
		}},
	{Name: "tasks", Active: settingsActive, CheckPush: checkTasks, Lands: true,
		Readme: map[string]Readme{"tasks": {Intro: "One folder per task: `tasks/<name>/`.", More: tasksReadme}},
		Types: []FileType{
			{Match: CheckInsFile, Class: Gated, About: "when your check-ins run: every few hours within a window, such as `0 9-17/2 * * *`, and an options line (model= thread= quiet)",
				Propose: "the user sets them in your settings", What: "Check-ins",
				Check: checkCheckIns, Render: renderSchedule, Operation: "setTeammateHeartbeat"},
			{Match: "tasks/<name>/schedule", Class: Gated, About: "when a task runs: one cron line, and an options line (until= runs= jitter= thread= quiet paused)",
				Propose: "`studio task schedule` asks the user", What: "Schedule",
				Check: checkScheduleFile, Render: renderSchedule, Operation: "task.schedule"},
			{Match: "tasks/<name>/task.md", Class: Free, About: "a task: front matter (title, status, due, model) and its brief",
				What: "Task", Check: checkTaskFile, Operation: "updateTeammateTask"},
			{Match: "tasks/<name>/notes/<date>.md", Class: Free, About: "a run's notes, one file per day"},
		}},
	{Name: "tools", Types: []FileType{
		{Match: "tools/shell/**", Class: Generated, About: "the commands you have, such as studio, and how to use them"},
		{Match: "tools/mcp/*.yaml", Class: Comments, About: "an MCP server you have, a copy of the environment's file once its settings live in a repository; add a comment such as `# note (<your name>, <yyyy-mm-dd>): …` beside a tool, or propose a change on a branch propose/<name>",
			What: "MCP server", Render: renderEnvMCP, Operation: "updateMCPServer"},
	}},
	{Name: "apps", Active: settingsActive, CheckPush: checkApps, Lands: true,
		Readme: map[string]Readme{"apps": {Intro: "The apps you keep for the user: `apps/<name>/app.yaml` each, at most 8.", More: appsReadme}},
		Types: []FileType{
			{Match: "apps/<name>/app.yaml", Class: Gated, About: "an app you keep for the user: its title, icon, and the page it shows or the job that serves it",
				Propose: "`studio app propose` asks the user", What: "App",
				Check: checkAppFile, Render: renderApp, Operation: "app.publish"},
			{Match: "jobs/*.yaml", Class: Free, About: "the program of a served app: command, dir, port, restart, max-retries"},
		}},
	{Name: "jobs", Types: []FileType{
		{Match: "watches/*.yaml", Class: Free, About: "lasting watches"},
		{Match: "reminders/*.md", Class: Free, About: "reminders: due: and thread: in front matter; deleting one cancels it"},
	}},
	{Name: "secrets", Types: []FileType{
		{Match: "secrets.md", Class: Generated, About: "the names, variables and scopes of the secrets you have, never their values"},
	}},
	{Name: "logs",
		Readme: map[string]Readme{"activity": {Intro: "One row per decision on a request of your computers, a file per month: " +
			"`activity/<yyyy-mm>.csv`. Studio writes it; you read it, such as `grep mcp.call activity/*.csv`.", More: activityReadme}},
		Types: []FileType{
			{Match: "chats/**", Class: Generated, About: "summaries of your sessions"},
			{Match: "activity/**", Class: Generated, About: "one row per decision on your requests, a file per month (activity/<yyyy-mm>.csv), added once a day"},
		}},
	{Name: "network", Active: settingsActive, Lands: true, Types: []FileType{
		{Match: "network/environment/*.yaml", Class: Generated, About: "a copy of the environment's network rules and settings, which apply to your computers too"},
		{Match: RulesFile, Class: Gated, About: "the network rules for your computers: hosts allowed or denied",
			Propose: "`studio suggest rule-add` asks the user", What: "Network rules",
			Check: checkRulesFile, Render: renderRules, Operation: "createRule"},
	}},
	{Name: "browser", Types: []FileType{
		{Match: "browser/sites/*.md", Class: Free, About: "what you know about a site, one file per domain"},
	}},
	{Name: "projects", Readme: map[string]Readme{"projects": {
		Intro: "Long-lived work of your own: one folder per project, `projects/<name>/`, with whatever it needs: code, data, its own README.md.",
		More: "## Example\n\n`projects/price-watch/README.md`, `projects/price-watch/scrape.py`, `projects/price-watch/data/2026-01.csv`.\n\n" +
			"A file is at most 5 MiB: keep large data in /workspace, and what builds there in its own repository.\n"}},
		Types: []FileType{
			{Match: "projects/<name>/**", Class: Free, About: "long-lived work of your own, code included, one folder per project"},
		}},
	{Name: "one-time", Readme: map[string]Readme{"one-time": {
		Intro: "One-off reports and results, in a folder per day: `one-time/<yyyy-mm-dd>/`.",
		More: "## Example\n\n`one-time/2026-01-31/release-check.md`, with a picture beside it:\n\n" +
			"```markdown\n# Release check, 2026-01-31\n\n" +
			"![Build times](build-times.png)\n\n" +
			"The slow step is the image build; see [the project](../../projects/price-watch/README.md).\n```\n\n" +
			"The user reads a markdown report in Studio rendered, its relative links and pictures working.\n"}},
		Types: []FileType{
			{Match: "one-time/<date>/**", Class: Free, About: "one-off reports and results, in a folder per day"},
		}},
	{Name: "live", Types: []FileType{
		{Match: "live/**", Class: Ignored, About: "what changes from outside, in your checkout only: live/approvals/<kind>/open.md lists the requests that wait for the user"},
	}},
}

// Paths of the files the settings modules read.
const (
	SoulFile     = "soul.md"
	SettingsFile = "teammate.yaml"
	RulesFile    = "network/rules.yaml"
	CheckInsFile = "tasks/" + CheckInsName + "/schedule"
	// CheckInsName is the folder of the check-ins' schedule: no task takes the name.
	CheckInsName = "check-ins"
)

// Layout is every module's file types, in order; the first that matches a path is its type. A
// path that matches none has no place in the repository.
var Layout = typesOf(Modules)

// typeModule is the module of each file type, by its Match.
var typeModule = func() map[string]*Module {
	out := map[string]*Module{}
	for i := range Modules {
		for _, t := range Modules[i].Types {
			out[t.Match] = &Modules[i]
		}
	}
	return out
}()

func typesOf(ms []Module) []FileType {
	var out []FileType
	for _, m := range ms {
		out = append(out, m.Types...)
	}
	return out
}

// ModuleOf is the module a path's file type belongs to.
func ModuleOf(p string) (*Module, FileType, bool) {
	t, ok := TypeOf(p)
	if !ok {
		return nil, FileType{}, false
	}
	return typeModule[t.Match], t, true
}

// readmeDirs are the folders whose README.md Studio writes: those a module has a part for.
func readmeDirs() []string {
	var out []string
	for _, m := range Modules {
		dirs := make([]string, 0, len(m.Readme))
		for dir := range m.Readme {
			dirs = append(dirs, dir)
		}
		slices.Sort(dirs)
		out = append(out, dirs...)
	}
	return out
}

// readmeOf is the README part of folder dir.
func readmeOf(dir string) Readme {
	for _, m := range Modules {
		if r, ok := m.Readme[dir]; ok {
			return r
		}
	}
	return Readme{}
}

// checkModules runs the modules' checks on a push: each changed file's Check, and each
// module's CheckPush, for the modules Active for it.
func checkModules(in Input) []Diagnostic {
	var out []Diagnostic
	modules := Modules
	if in.Environment {
		modules = EnvModules
	}
	for _, ch := range in.Final {
		if ch.Deleted {
			continue
		}
		m, t, ok := in.moduleOf(ch.Path)
		if !ok || t.Check == nil || !m.active(in) || (t.Class == Generated && !in.Generated) {
			continue
		}
		if ch.Unread || !text(ch.New) {
			out = append(out, Diagnostic{Path: ch.Path, Severity: Error, Code: CodeYAML, Message: "Studio reads this file as text: it must be UTF-8 text"})
			continue
		}
		out = append(out, t.Check(in, ch)...)
	}
	for _, m := range modules {
		if m.CheckPush != nil && m.active(in) {
			out = append(out, m.CheckPush(in)...)
		}
	}
	return out
}

// moduleOf is ModuleOf in the repository in is about.
func (in Input) moduleOf(p string) (*Module, FileType, bool) {
	if in.Environment {
		return EnvModuleOf(p)
	}
	return ModuleOf(p)
}

// Lands reports whether a change to path p, landed on main, is applied by Studio while in says
// the teammate's settings or memory live in the repository: the module of its type Lands and
// is Active.
func Lands(p string, in Input) bool {
	m, _, ok := ModuleOf(p)
	return ok && m.Lands && m.active(in)
}

// Proposable reports whether p is a file a proposal changes: a gated file of a module Active
// for in, or the task.md of a task the user made (Facts.UserTasks), whose title and brief
// are the user's.
func Proposable(p string, in Input) bool {
	m, t, ok := ModuleOf(p)
	return ok && (t.Class == Gated && m.active(in) || in.EnvCopies && EnvSource(p) != "" || UserTaskFile(p, in))
}

// UserTaskFile reports whether p is the task.md of a task the user made, where in reads the
// teammate's settings from the repository.
func UserTaskFile(p string, in Input) bool {
	return in.Settings && path.Base(p) == "task.md" && strings.Count(p, "/") == 2 && in.Facts.UserTasks[TaskName(p)]
}
