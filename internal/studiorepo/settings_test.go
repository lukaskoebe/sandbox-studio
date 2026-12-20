package studiorepo

import (
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// pushSettings checks a push of branch for a teammate whose settings live in the repository.
func (tr *testRepo) pushSettings(branch string, new plumbing.Hash, settings bool) []Diagnostic {
	tr.t.Helper()
	old := tr.tip
	if branch != Branch {
		old = plumbing.ZeroHash
	}
	in, err := PushInput(tr.r, branch, old, new, []plumbing.Hash{tr.tip})
	if err != nil {
		tr.t.Fatal(err)
	}
	in.Author, in.Settings = "Iris", settings
	return Check(in)
}

const brief = "---\ntitle: Morning brief\nstatus: open\nmodel: fast\n---\nRead the open pull requests.\n"

func TestSettingsChecks(t *testing.T) {
	tr := newRepo(t)
	base := tr.commit(tr.tip, map[string]string{
		SettingsFile:               "model: deep\nmodels: [fast]\n",
		"tasks/brief/task.md":      brief,
		"tasks/brief/schedule":     "0 7 * * 1-5\n",
		"tasks/notes-only/task.md": "---\ntitle: Notes\n---\n",
	})
	tr.land(base) // as the move would have committed them

	// On a propose/ branch, gated files are taken and their contents checked.
	bad := tr.commit(base, map[string]string{
		"tasks/brief/schedule":     "0 7 * * 1-5 *\nuntil=2027-13-01 often thread=some\n",
		CheckInsFile:               "*/30 * * * *\nquiet paused thread=old\n",
		SettingsFile:               "model: deep\nsecurity: lax\ncolour: blue\n",
		RulesFile:                  "rules:\n  - host: 'bad host'\n  - host: api.example.com\n    action: proxy\n",
		"tasks/new/schedule":       "0 9 * * *\n",
		"tasks/notes-only/task.md": "---\ntitle: Notes\nmodel: deep\n---\n",
	})
	expect(t, tr.pushSettings("propose/all", bad, true),
		"tasks/brief/schedule:1: error[cron]: 6 fields; a schedule has 5",
		"tasks/brief/schedule:2: error[cron]: until=2027-13-01: the last day is a date",
		`tasks/brief/schedule:2: error[cron]: "often" is not an option`,
		"tasks/brief/schedule:2: error[cron]: thread=some: same, every run continues the task's one thread",
		"tasks/check-ins/schedule:1: error[cron]: check-ins run every few hours within a window",
		`tasks/check-ins/schedule:2: error[cron]: "paused": the check-ins' options line takes model=, thread=same|new and quiet`,
		"tasks/check-ins/schedule:2: error[cron]: thread=old: same, every check-in continues your check-in thread",
		"teammate.yaml:3: error[yaml]: field colour is not a setting",
		"network/rules.yaml:2: error[yaml]: rule 1 (bad host)",
		"network/rules.yaml:3: error[yaml]: rule 2 (api.example.com): action is allow or deny",
		"tasks/new/schedule: error[task]: a schedule runs a task: write tasks/new/task.md beside it",
		"tasks/notes-only/task.md:3: error[front-matter]: model is the model of the task's scheduled runs, and it has no schedule",
	)
	// teammate.yaml's other problem waits until the unknown key is gone: yaml stops there.
	sec := tr.commit(base, map[string]string{SettingsFile: "model: deep\nsecurity: lax\n"})
	expect(t, tr.pushSettings("propose/sec", sec, true), `teammate.yaml:2: error[yaml]: security: "lax" is not a security level`)

	// Without the settings in the repository, they are files like others.
	expect(t, tr.pushSettings("propose/all", bad, false))

	// On main a gated file is refused, with the way to propose it.
	good := tr.commit(base, map[string]string{"tasks/brief/schedule": "0 8 * * 1-5\nquiet\n"})
	expect(t, tr.pushSettings(Branch, good, true), "error[gated]: this file changes on main only with the user's approval: push the change to a branch propose/<name>")
	expect(t, tr.pushSettings("propose/later", good, true))

	// A task's model is one the teammate offers; a task stays.
	free := tr.commit(base, map[string]string{"tasks/brief/task.md": strings.Replace(brief, "fast", "other", 1), "tasks/notes-only/task.md": "<deleted>"})
	expect(t, tr.pushSettings(Branch, free, true),
		"tasks/brief/task.md:4: error[front-matter]: model: other is not a model you offer (fast, deep)",
		"tasks/notes-only/task.md: error[task]: a task stays",
	)
	// A teammate.yaml that names no model offers none besides the default.
	plain := tr.commit(base, map[string]string{SettingsFile: "role: Reviewer\n", "tasks/brief/task.md": brief + "More.\n"})
	expect(t, tr.pushSettings("propose/plain", plain, true),
		"tasks/brief/task.md:4: error[front-matter]: model: fast is not a model you offer: you run on your default only; leave model out")
	// Without a teammate.yaml, what the teammate offers in Studio decides.
	none := tr.commit(base, map[string]string{SettingsFile: "<deleted>", "tasks/brief/task.md": brief + "More.\n"})
	in, err := PushInput(tr.r, "propose/none", plumbing.ZeroHash, none, []plumbing.Hash{tr.tip})
	if err != nil {
		t.Fatal(err)
	}
	in.Author, in.Settings, in.Facts.Models = "Iris", true, []string{"deep"}
	found := false
	for _, d := range Check(in) {
		found = found || strings.Contains(d.String(), "model: fast is not a model you offer (deep)")
	}
	if !found {
		t.Errorf("without teammate.yaml, the offered models weren't checked: %v", Check(in))
	}
	checkIns := tr.commit(base, map[string]string{"tasks/check-ins/task.md": brief})
	expect(t, tr.pushSettings(Branch, checkIns, true), "tasks/check-ins/task.md: error[task]: tasks/check-ins/ holds the schedule of your check-ins")
	missing := tr.commit(base, map[string]string{"tasks/brief/task.md": "title: no front matter\n"})
	expect(t, tr.pushSettings(Branch, missing, true), "tasks/brief/task.md:1: error[front-matter]: a task starts with front matter")
}

func TestGatedByTheUser(t *testing.T) {
	tr := newRepo(t)
	h := tr.commit(tr.tip, map[string]string{SoulFile: "Be brief.\n"})
	in, err := PushInput(tr.r, Branch, tr.tip, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	in.Settings, in.Gated = true, true
	expect(t, Check(in))
}

func TestScheduleRoundTrip(t *testing.T) {
	ten := 10
	for _, ts := range []store.TaskSchedule{
		{Repeat: store.RepeatOnce, Date: "2027-01-31", Time: "09:30"},
		{Repeat: store.RepeatDays, Days: []string{"mon", "wed", "sun"}, Time: "07:00", Until: "2027-03-01", Quiet: true},
		{Repeat: store.RepeatDays, Days: []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}, Time: "18:15", Runs: 30},
		{Repeat: store.RepeatHours, EveryHours: 2, FromHour: 9, ToHour: 18, Paused: true},
		{Repeat: store.RepeatHours, EveryHours: 3, FromHour: 8, ToHour: 17, JitterMinutes: &ten},
		{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 0, ToHour: 24},
		{Repeat: store.RepeatCron, Cron: "*/15 9-17 * * 1-5"},
		{Repeat: store.RepeatCron, Cron: "0 * * * *", Thread: store.ThreadNew},
	} {
		s, err := ScheduleOfTask(ts)
		if err != nil {
			t.Fatalf("%+v: %v", ts, err)
		}
		file := FormatSchedule(s, false)
		back, ds := ParseSchedule("tasks/x/schedule", file, false)
		if len(ds) > 0 {
			t.Fatalf("%s: %s", file, lines(ds))
		}
		got := back.TaskSchedule("")
		if got.Repeat != ts.Repeat || got.Date != ts.Date || got.Time != ts.Time || strings.Join(got.Days, ",") != strings.Join(ts.Days, ",") ||
			got.EveryHours != ts.EveryHours || got.FromHour != ts.FromHour || got.ToHour != ts.ToHour || got.Until != ts.Until ||
			got.Runs != ts.Runs || got.Quiet != ts.Quiet || got.Paused != ts.Paused || got.Cron != ts.Cron || got.Thread != ts.Thread ||
			(got.JitterMinutes == nil) != (ts.JitterMinutes == nil) {
			t.Errorf("%+v\nwrote %q\nread  %+v", ts, file, got)
		}
	}
	// thread=same is the default: it is read, and not written.
	if s, ds := ParseSchedule("tasks/x/schedule", []byte("0 * * * *\nthread=same\n"), false); len(ds) > 0 || s.Thread != "" ||
		strings.Contains(string(FormatSchedule(s, false)), "thread=same") {
		t.Errorf("thread=same: %+v %s", s, lines(ds))
	}
	// Sunday goes last, as the week shows it.
	s, _ := ScheduleOfTask(store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"sun", "mon"}, Time: "07:00"})
	if s.Cron.String() != "0 7 * * 1,0" {
		t.Errorf("days: %s", s.Cron)
	}
	// Check-ins take model=, thread= and quiet; thread=same is the default, also there.
	for line, h := range map[string]store.Heartbeat{
		"model=fast":                  {EveryHours: 2, FromHour: 9, ToHour: 18, Model: "fast"},
		"thread=new quiet model=fast": {EveryHours: 2, FromHour: 9, ToHour: 18, Model: "fast", Thread: store.ThreadNew, Quiet: true},
	} {
		file := FormatSchedule(ScheduleOfCheckIns(h), true)
		if !strings.Contains(string(file), "\n0 9-17/2 * * *\n"+line+"\n") {
			t.Errorf("check-ins: %q", file)
		}
		back, ds := ParseSchedule(CheckInsFile, file, true)
		if got, ok := back.Heartbeat(); len(ds) > 0 || !ok || got != h {
			t.Errorf("check-ins back: %+v %v %s", got, ok, lines(ds))
		}
	}
	if s, ds := ParseSchedule(CheckInsFile, []byte("0 9-17/2 * * *\nthread=same\n"), true); len(ds) > 0 || s.Thread != "" {
		t.Errorf("check-ins thread=same: %+v %s", s, lines(ds))
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	tm := store.Teammate{Role: "Reviewer", Model: "deep", Models: []string{"fast"}, SecurityLevel: "guarded", Effort: "high", BrowserOwnTab: true, BrowserWebGPU: true,
		MemoryLearn: true, GitName: "Iris", GitEmail: "iris@example.com"}
	file := FormatSettings(SettingsOf(tm))
	s, ds := ParseSettings(file)
	if len(ds) > 0 {
		t.Fatal(lines(ds))
	}
	var back store.Teammate
	s.Apply(&back)
	if back.Role != tm.Role || back.Model != tm.Model || strings.Join(back.Models, ",") != "fast" || back.SecurityLevel != "guarded" || back.Effort != "high" ||
		!back.BrowserOwnTab || !back.BrowserWebGPU || back.BrowserStealth || !back.MemoryLearn || back.GitEmail != tm.GitEmail {
		t.Errorf("wrote:\n%s\nread %+v", file, back)
	}
	rules := []Rule{{Host: "api.example.com", Ports: []int{443}, Method: "GET", Path: "/repos/*"}, {Host: "ads.example.com", Action: "deny", Note: "no: trackers"},
		{Host: "*.example.org", PortRanges: []string{"8000-8100"}, BrowserOnly: true}}
	rfile := FormatRules(rules)
	got, ds := ParseRules(rfile)
	if len(ds) > 0 || len(got) != 3 || got[1].Note != "no: trackers" || got[2].PortRanges[0] != "8000-8100" {
		t.Errorf("rules:\n%s\n%+v %s", rfile, got, lines(ds))
	}
	sr, err := got[2].StoreRule("env", "tm")
	if err != nil || sr.Action != store.ActionAllow || sr.PortRanges[0] != (store.PortRange{From: 8000, To: 8100}) || !Kept(sr, "tm") {
		t.Errorf("store rule %+v %v", sr, err)
	}
	if again := RuleOf(sr); again.Host != "*.example.org" || again.Action != "" {
		t.Errorf("rule of %+v", again)
	}
	task := Task{Title: "Morning brief", Status: store.TaskInProgress, Due: "2027-01-02", Brief: "Read them.\n\nAll of them."}
	tb, ds := ParseTask("tasks/brief/task.md", FormatTask(task))
	if len(ds) > 0 || tb != (Task{Title: task.Title, Status: task.Status, Due: task.Due, Brief: "Read them.\n\nAll of them.\n"}) {
		t.Errorf("task: %+v %s", tb, lines(ds))
	}
}

func TestRenderers(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC) // a Friday
	tr := newRepo(t)
	h := tr.commit(tr.tip, map[string]string{"tasks/brief/task.md": brief})
	c, _ := tr.r.CommitObject(h)
	tree, _ := c.Tree()
	r := renderSchedule(RenderInput{Path: "tasks/brief/schedule", Old: []byte("0 7 * * 1-5\n"), New: []byte("30 8 * * 1-5\nuntil=2027-01-31 quiet\n"),
		Tree: TreeOf(tree), Facts: Facts{Now: now}})
	if r == nil || r.Renderer != approvals.RenderSchedule || r.Schedule.Task != "Morning brief" ||
		r.Schedule.Before != "at 07:00 on Monday to Friday" || r.Schedule.After != "at 08:30 on Monday to Friday, until 2027-01-31, quiet" ||
		len(r.Schedule.Next) != 3 || !r.Schedule.Next[0].Equal(time.Date(2026, 12, 14, 8, 30, 0, 0, time.UTC)) {
		t.Errorf("schedule: %+v", r.Schedule)
	}
	cr := renderSchedule(RenderInput{Path: CheckInsFile, Old: []byte("0 9-17/4 * * *\n"), New: []byte("0 9-17/4 * * *\nthread=new quiet\n"), Facts: Facts{Now: now}})
	if cr == nil || !cr.Schedule.CheckIns || cr.Schedule.After != cr.Schedule.Before+", a thread per check-in, quiet" {
		t.Errorf("check-ins: %+v", cr.Schedule)
	}
	if nr := renderSchedule(RenderInput{Path: "tasks/brief/schedule", New: []byte("0 7 * * 1-5\nthread=new\n"), Facts: Facts{Now: now}}); nr == nil || nr.Schedule.After != "at 07:00 on Monday to Friday, a thread per run" {
		t.Errorf("a thread per run: %+v", nr)
	}
	rr := renderRules(RenderInput{Path: RulesFile, Old: FormatRules([]Rule{{Host: "a.example.com"}, {Host: "b.example.com"}}),
		New: FormatRules([]Rule{{Host: "a.example.com"}, {Host: "c.example.com", Ports: []int{443}, Action: "deny"}})})
	var ops []string
	for _, x := range rr.Rules {
		ops = append(ops, x.Op+" "+x.Action+" "+x.Host+" "+x.Ports)
	}
	if strings.Join(ops, "; ") != "same allow a.example.com any port; add deny c.example.com 443; del allow b.example.com any port" {
		t.Errorf("rules: %v", ops)
	}
	sr := renderSettings(RenderInput{Path: SettingsFile, Old: []byte("security: guarded\n"), New: []byte("security: open\nbrowser:\n  stealth: true\n")})
	if sr == nil || len(sr.Settings) != 2 || sr.Settings[0] != (approvals.SettingChange{Key: "security", Label: "Security level", Before: "guarded", After: "open"}) {
		t.Errorf("settings: %+v", sr)
	}
}

// A task the user made: its title and brief change on main only with the user (a proposal,
// which a propose/ branch is), or with the teammate's Always approve; its status, due and the
// teammate's own tasks change freely.
func TestUserTasksOnMain(t *testing.T) {
	tr := newRepo(t)
	md := func(title, status, brief string) string {
		return string(FormatTask(Task{Title: title, Status: status, Brief: brief}))
	}
	base := tr.commit(tr.tip, map[string]string{"tasks/users/task.md": md("Digest", "open", "Sum up."), "tasks/own/task.md": md("Mine", "open", "Mine.")})
	check := func(branch string, approve bool, files map[string]string) []Diagnostic {
		t.Helper()
		old := base
		if branch != Branch {
			old = plumbing.ZeroHash
		}
		in, err := PushInput(tr.r, branch, old, tr.commit(base, files), []plumbing.Hash{base})
		if err != nil {
			t.Fatal(err)
		}
		in.Author, in.Settings = "Iris", true
		in.Facts.UserTasks, in.Facts.ApproveTasks = map[string]bool{"users": true}, approve
		if !Proposable("tasks/users/task.md", in) || Proposable("tasks/own/task.md", in) {
			t.Fatal("proposable")
		}
		return Check(in)
	}
	expect(t, check(Branch, false, map[string]string{"tasks/users/task.md": md("Weekly digest", "open", "Sum up the week.")}),
		"tasks/users/task.md: error[gated]: the user made this task: its title and brief change on main only with their approval")
	expect(t, check(Branch, false, map[string]string{"tasks/users/task.md": md("Digest", "done", "Sum up.\n"), "tasks/own/task.md": md("Mine too", "open", "Also.")}))
	expect(t, check(Branch, true, map[string]string{"tasks/users/task.md": md("Weekly digest", "open", "Sum up.")}))
	expect(t, check("propose/digest", false, map[string]string{"tasks/users/task.md": md("Weekly digest", "open", "Sum up.")}))
	if !TaskTextChanged([]byte(md("Digest", "open", "Sum up.")), []byte(md("Digest", "open", "Sum up more."))) ||
		TaskTextChanged([]byte(md("Digest", "open", "Sum up.")), []byte(md("Digest", "done", "Sum up."))) {
		t.Error("TaskTextChanged")
	}
	// teammate.yaml carries Always approve only while it is on.
	off := FormatSettings(SettingsOf(store.Teammate{}))
	on := FormatSettings(SettingsOf(store.Teammate{AlwaysApproveTasks: true}))
	if strings.Contains(string(off), "tasks") || !strings.Contains(string(on), "tasks:\n  always-approve: true\n") {
		t.Fatalf("off:\n%s\non:\n%s", off, on)
	}
	s, ds := ParseSettings(on)
	var back store.Teammate
	s.Apply(&back)
	if len(ds) > 0 || !back.AlwaysApproveTasks {
		t.Fatalf("read back %+v %s", back, lines(ds))
	}
	if r := renderSettings(RenderInput{Old: off, New: on}); r == nil || len(r.Settings) != 1 || r.Settings[0].Label != "Always approve changes to your tasks" {
		t.Fatalf("render %+v", r)
	}
}

// teammate.yaml carries how far the teammate goes on its own only while it isn't off, and a
// proposal that raises it says that it lets more through.
func TestOnItsOwnInSettings(t *testing.T) {
	file := func(level string) []byte { return FormatSettings(SettingsOf(store.Teammate{OnItsOwn: level})) }
	if strings.Contains(string(file(store.OwnOff)), "\non-its-own:") {
		t.Fatalf("off is written:\n%s", file(store.OwnOff))
	}
	for _, level := range OwnLevels {
		s, ds := ParseSettings(file(level))
		var back store.Teammate
		s.Apply(&back)
		if len(ds) > 0 || back.OnItsOwn != level {
			t.Errorf("%s read back as %q %s", level, back.OnItsOwn, lines(ds))
		}
	}
	for _, bad := range []string{"always", "off", "Acts"} {
		if _, ds := ParseSettings([]byte("on-its-own: \"" + bad + "\"\n")); Errors(ds) != 1 {
			t.Errorf("%q: %s", bad, lines(ds))
		}
	}
	for _, c := range []struct {
		from, to string
		more     bool
	}{{"", store.OwnSuggests, true}, {"", store.OwnActs, true}, {store.OwnSuggests, store.OwnActs, true},
		{store.OwnActs, store.OwnSuggests, false}, {store.OwnActs, "", false}} {
		r := renderSettings(RenderInput{Old: file(c.from), New: file(c.to)})
		if r == nil || len(r.Settings) != 1 || strings.HasSuffix(r.Settings[0].Label, RelaxedMark) != c.more {
			t.Errorf("%q to %q: %+v", c.from, c.to, r)
		}
	}
}
