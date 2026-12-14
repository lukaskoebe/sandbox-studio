package studiorepo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/cron"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// The tasks module's files (docs/design/studio-repository.md#schedules): tasks/<name>/task.md,
// a task's title, state and brief, which the teammate changes as it likes; tasks/<name>/schedule,
// when it runs, which changes with the user's word; tasks/check-ins/schedule, when the
// teammate's check-ins run.

// Schedule is a schedule file: one cron line and a line of options.
type Schedule struct {
	Cron cron.Expr
	// Until is the last day it runs, Runs how many runs it starts; zero for no end.
	Until string
	Runs  int
	// Jitter is the most Studio moves a run from its set time; nil for Studio's usual.
	Jitter *time.Duration
	// Quiet runs tell the user only when they changed something; Paused keeps the schedule
	// and stops the runs.
	Quiet, Paused bool
	// Model is the check-ins' model; a task's runs take theirs from task.md.
	Model string
	// Thread is where the runs go: store.ThreadNew opens a chat for each; "" (thread=same)
	// continues the task's one thread.
	Thread string
}

// MaxJitter is the most a schedule's jitter= may say.
const MaxJitter = time.Hour

// maxRuns bounds runs=, as Studio's settings do (tasks.MaxRuns).
const maxRuns = 1000

// ParseSchedule reads a schedule file at p: comments (#) and blank lines aside, a cron line and
// an options line. checkIns reads the check-ins' file, whose cron line is every few hours in a
// window and whose options are model=, thread= and quiet.
func ParseSchedule(p string, b []byte, checkIns bool) (Schedule, []Diagnostic) {
	var s Schedule
	var out []Diagnostic
	bad := func(line int, code, format string, args ...any) {
		out = append(out, Diagnostic{Path: p, Line: line, Severity: Error, Code: code, Message: fmt.Sprintf(format, args...)})
	}
	n, lines := 0, 0
	for l := range strings.Lines(string(b)) {
		n++
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		lines++
		switch lines {
		case 1:
			e, err := cron.Parse(l)
			if err != nil {
				bad(n, CodeCron, "%s", err.Error())
				continue
			}
			s.Cron = e
			if checkIns {
				if _, _, _, ok := checkInWindow(e); !ok {
					bad(n, CodeCron, "check-ins run every few hours within a window of the day, at the hour: such as 0 9-17/2 * * * (every 2 hours from 9 to 17)")
				}
			}
		case 2:
			for _, opt := range strings.Fields(l) {
				if msg := s.option(opt, checkIns); msg != "" {
					bad(n, CodeCron, "%s", msg)
				}
			}
		default:
			bad(n, CodeCron, "a schedule is one cron line and one line of options; this is a third")
		}
	}
	if lines == 0 {
		bad(0, CodeCron, "no schedule: one line of five fields, such as 0 7 * * 1-5 (minute hour day month weekday), in Studio's time")
	}
	return s, out
}

// option reads one option of the options line, or says what is wrong with it.
func (s *Schedule) option(opt string, checkIns bool) string {
	key, value, hasValue := strings.Cut(opt, "=")
	if checkIns && key != "model" && key != "thread" && key != "quiet" {
		return fmt.Sprintf("%q: the check-ins' options line takes model=, thread=same|new and quiet", opt)
	}
	switch key {
	case "until":
		if _, err := time.Parse(time.DateOnly, value); err != nil || len(value) != len(time.DateOnly) {
			return fmt.Sprintf("until=%s: the last day is a date, yyyy-mm-dd", value)
		}
		s.Until = value
	case "runs":
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > maxRuns {
			return fmt.Sprintf("runs=%s: how many runs it starts, 1 to %d", value, maxRuns)
		}
		s.Runs = n
	case "jitter":
		d, err := parseJitter(value)
		if err != nil {
			return fmt.Sprintf("jitter=%s: %v", value, err)
		}
		s.Jitter = &d
	case "quiet", "paused":
		if hasValue {
			return fmt.Sprintf("%s takes no value: write %s alone", key, key)
		}
		if key == "quiet" {
			s.Quiet = true
		} else {
			s.Paused = true
		}
	case "thread":
		switch value {
		case store.ThreadSame:
			s.Thread = ""
		case store.ThreadNew:
			s.Thread = store.ThreadNew
		default:
			if checkIns {
				return fmt.Sprintf("thread=%s: same, every check-in continues your check-in thread (the default), or new, every check-in opens a thread of its own", value)
			}
			return fmt.Sprintf("thread=%s: same, every run continues the task's one thread (the default), or new, every run opens a thread of its own", value)
		}
	case "model":
		if !checkIns {
			return "model=: a task's runs take the model in its task.md"
		}
		if err := teammates.CheckModel(value); err != nil {
			return "model=" + value + ": " + invalidText(err)
		}
		s.Model = value
	default:
		return fmt.Sprintf("%q is not an option: until=<yyyy-mm-dd> runs=<n> jitter=<minutes>m thread=same|new quiet paused", opt)
	}
	return ""
}

func parseJitter(v string) (time.Duration, error) {
	if v == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 || d%time.Minute != 0 {
		return 0, errors.New("whole minutes, such as 10m, or 0 for none")
	}
	if d > MaxJitter {
		return 0, fmt.Errorf("at most %s", "60m")
	}
	return d, nil
}

// FormatSchedule writes a schedule file, with a comment on what it is.
func FormatSchedule(s Schedule, checkIns bool) []byte {
	var b strings.Builder
	if checkIns {
		b.WriteString("# When your check-ins run, in Studio's time: every few hours within a window. Options: model= thread= quiet\n")
	} else {
		b.WriteString("# When the task runs, in Studio's time: minute hour day month weekday. Options: until= runs= jitter= thread= quiet paused\n")
	}
	b.WriteString(s.Cron.String() + "\n")
	var opts []string
	if s.Until != "" {
		opts = append(opts, "until="+s.Until)
	}
	if s.Runs > 0 {
		opts = append(opts, "runs="+strconv.Itoa(s.Runs))
	}
	if s.Jitter != nil {
		if *s.Jitter == 0 {
			opts = append(opts, "jitter=0")
		} else {
			opts = append(opts, fmt.Sprintf("jitter=%dm", int(*s.Jitter/time.Minute)))
		}
	}
	if s.Thread == store.ThreadNew {
		opts = append(opts, "thread=new")
	}
	if s.Quiet {
		opts = append(opts, "quiet")
	}
	if s.Paused {
		opts = append(opts, "paused")
	}
	if s.Model != "" {
		opts = append(opts, "model="+s.Model)
	}
	if len(opts) > 0 {
		b.WriteString(strings.Join(opts, " ") + "\n")
	}
	return []byte(b.String())
}

var weekdayKeys = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// ScheduleOfTask is a task's schedule as its file has it.
func ScheduleOfTask(ts store.TaskSchedule) (Schedule, error) {
	s := Schedule{Until: ts.Until, Runs: ts.Runs, Quiet: ts.Quiet, Paused: ts.Paused}
	if ts.NewThreads() {
		s.Thread = store.ThreadNew
	}
	if ts.JitterMinutes != nil {
		d := time.Duration(*ts.JitterMinutes) * time.Minute
		s.Jitter = &d
	}
	var line string
	switch ts.Repeat {
	case store.RepeatOnce:
		day, err := time.Parse(time.DateOnly, ts.Date)
		hh, mm, ok := clockOf(ts.Time)
		if err != nil || !ok {
			return s, fmt.Errorf("a schedule that runs once has a day and a time")
		}
		line = fmt.Sprintf("%d %d %d %d *", mm, hh, day.Day(), int(day.Month()))
		s.Until, s.Runs = ts.Date, 0 // the year: it runs on that day only
	case store.RepeatDays:
		hh, mm, ok := clockOf(ts.Time)
		if !ok {
			return s, fmt.Errorf("the time must be HH:MM")
		}
		days := "*"
		if len(ts.Days) < 7 {
			var ds []string
			for i, k := range weekdayKeys {
				if slices.Contains(ts.Days, k) {
					ds = append(ds, strconv.Itoa(i))
				}
			}
			// Monday first, as the week shows it: Sunday is 0 and goes last.
			if len(ds) > 0 && ds[0] == "0" {
				ds = append(ds[1:], "0")
			}
			days = strings.Join(ds, ",")
		}
		line = fmt.Sprintf("%d %d * * %s", mm, hh, days)
	case store.RepeatHours:
		line = "0 " + hourWindow(ts.FromHour, ts.ToHour, ts.EveryHours) + " * * *"
	case store.RepeatCron:
		line = ts.Cron
	default:
		return s, fmt.Errorf("a schedule repeats once, on days, every few hours or by cron")
	}
	e, err := cron.Parse(line)
	if err != nil {
		return s, err
	}
	s.Cron = e
	return s, nil
}

// hourWindow is the hour field of every few hours from from while the hour is before to.
func hourWindow(from, to, every int) string {
	if every <= 1 {
		return fmt.Sprintf("%d-%d", from, to-1)
	}
	return fmt.Sprintf("%d-%d/%d", from, to-1, every)
}

var (
	number    = regexp.MustCompile(`^\d{1,2}$`)
	hourRange = regexp.MustCompile(`^(\d{1,2})-(\d{1,2})(?:/(\d{1,2}))?$`)
)

// TaskSchedule is s as Studio keeps a task's schedule: once, on days or every few hours when
// the line says so in a way the schedule dialog shows, else by cron. model is the runs' model,
// from task.md.
func (s Schedule) TaskSchedule(model string) store.TaskSchedule {
	out := store.TaskSchedule{Until: s.Until, Runs: s.Runs, Quiet: s.Quiet, Paused: s.Paused, Model: model, Thread: s.Thread}
	if s.Jitter != nil {
		m := int(*s.Jitter / time.Minute)
		out.JitterMinutes = &m
	}
	f := strings.Fields(s.Cron.String())
	if len(f) != 5 {
		return out
	}
	minute, hour, dom, month, dow := f[0], f[1], f[2], f[3], f[4]
	switch {
	case number.MatchString(minute) && number.MatchString(hour) && number.MatchString(dom) && number.MatchString(month) && dow == "*" &&
		s.Until != "" && onDay(s.Until, dom, month):
		out.Repeat, out.Date, out.Time = store.RepeatOnce, s.Until, clockText(hour, minute)
		out.Until, out.Runs = "", 0
		return out
	case number.MatchString(minute) && number.MatchString(hour) && dom == "*" && month == "*":
		days, ok := weekdayList(s.Cron, dow)
		if ok {
			out.Repeat, out.Time, out.Days = store.RepeatDays, clockText(hour, minute), days
			return out
		}
	case minute == "0" && dom == "*" && month == "*" && dow == "*":
		if from, to, every, ok := checkInWindow(s.Cron); ok {
			out.Repeat, out.FromHour, out.ToHour, out.EveryHours = store.RepeatHours, from, to, every
			return out
		}
	}
	out.Repeat, out.Cron = store.RepeatCron, s.Cron.String()
	return out
}

// onDay reports whether day (yyyy-mm-dd) is that day of that month.
func onDay(day, dom, month string) bool {
	t, err := time.Parse(time.DateOnly, day)
	d, _ := strconv.Atoi(dom)
	m, _ := strconv.Atoi(month)
	return err == nil && t.Day() == d && int(t.Month()) == m
}

func clockText(hour, minute string) string {
	h, _ := strconv.Atoi(hour)
	m, _ := strconv.Atoi(minute)
	return fmt.Sprintf("%02d:%02d", h, m)
}

// weekdayList is the weekdays of a cron line whose weekday field is * or a list of single days.
func weekdayList(e cron.Expr, field string) ([]string, bool) {
	if field != "*" {
		for _, part := range strings.Split(field, ",") {
			if strings.ContainsAny(part, "-/*") {
				return nil, false
			}
		}
	}
	var out []string
	order := []int{1, 2, 3, 4, 5, 6, 0}
	have := e.Weekdays()
	for _, d := range order {
		if slices.Contains(have, d) {
			out = append(out, weekdayKeys[d])
		}
	}
	return out, len(out) > 0
}

// checkInWindow reads a line of every few hours within a window, minute 0 and every day:
// 0 9-17/2 * * *, 0 9-17 * * * or 0 9 * * *. It returns the window as Studio keeps it, the hour
// of the first run and the hour the runs stop before.
func checkInWindow(e cron.Expr) (from, to, every int, ok bool) {
	f := strings.Fields(e.String())
	if len(f) != 5 || f[0] != "0" || f[2] != "*" || f[3] != "*" || f[4] != "*" {
		return 0, 0, 0, false
	}
	if number.MatchString(f[1]) {
		h, _ := strconv.Atoi(f[1])
		return h, h + 1, 24, true
	}
	m := hourRange.FindStringSubmatch(f[1])
	if m == nil {
		return 0, 0, 0, false
	}
	from, _ = strconv.Atoi(m[1])
	last, _ := strconv.Atoi(m[2])
	every = 1
	if m[3] != "" {
		every, _ = strconv.Atoi(m[3])
	}
	if every < 1 || every > 24 {
		return 0, 0, 0, false
	}
	return from, last + 1, every, true
}

// ScheduleOfCheckIns is a teammate's check-ins as tasks/check-ins/schedule has them.
func ScheduleOfCheckIns(h store.Heartbeat) Schedule {
	e, _ := cron.Parse("0 " + hourWindow(h.FromHour, h.ToHour, h.EveryHours) + " * * *")
	s := Schedule{Cron: e, Model: h.Model, Quiet: h.Quiet}
	if h.NewThreads() {
		s.Thread = store.ThreadNew
	}
	return s
}

// Heartbeat is s as Studio keeps check-ins; ok is false for a line that isn't a window.
func (s Schedule) Heartbeat() (store.Heartbeat, bool) {
	from, to, every, ok := checkInWindow(s.Cron)
	if !ok {
		return store.Heartbeat{}, false
	}
	return store.Heartbeat{EveryHours: every, FromHour: from, ToHour: to, Model: s.Model, Thread: s.Thread, Quiet: s.Quiet}, true
}

// Describe says when s runs in a sentence: "at 07:00 on Monday to Friday, until 2027-01-31".
// checkIns says it of the check-ins' schedule, whose runs are check-ins.
func (s Schedule) Describe(checkIns bool) string {
	if s.Cron.IsZero() {
		return ""
	}
	parts := []string{s.Cron.Describe()}
	if s.Until != "" {
		parts = append(parts, "until "+s.Until)
	}
	if s.Runs > 0 {
		parts = append(parts, Plural(s.Runs, "run at most", "runs at most"))
	}
	if s.Jitter != nil {
		if *s.Jitter == 0 {
			parts = append(parts, "on the minute")
		} else {
			parts = append(parts, fmt.Sprintf("moved up to %d min", int(*s.Jitter/time.Minute)))
		}
	}
	if s.Thread == store.ThreadNew && checkIns {
		parts = append(parts, "a thread per check-in")
	} else if s.Thread == store.ThreadNew {
		parts = append(parts, "a thread per run")
	}
	if s.Quiet {
		parts = append(parts, "quiet")
	}
	if s.Model != "" {
		parts = append(parts, "on "+s.Model)
	}
	if s.Paused {
		parts = append(parts, "paused")
	}
	return strings.Join(parts, ", ")
}

// nextRuns are the set times of s after now, at most n: before Studio moves them.
func (s Schedule) nextRuns(now time.Time, n int) []time.Time {
	if s.Paused || s.Cron.IsZero() {
		return nil
	}
	var out []time.Time
	at := now
	for len(out) < n && (s.Runs == 0 || len(out) < s.Runs) {
		at = s.Cron.Next(at)
		if at.IsZero() || s.Until != "" && at.Format(time.DateOnly) > s.Until {
			break
		}
		out = append(out, at)
	}
	return out
}

func checkScheduleFile(_ Input, ch Change) []Diagnostic {
	_, ds := ParseSchedule(ch.Path, ch.New, false)
	return ds
}

func checkCheckIns(_ Input, ch Change) []Diagnostic {
	_, ds := ParseSchedule(ch.Path, ch.New, true)
	return ds
}

// renderSchedule shows a change of a schedule as sentences, and the next set times after it.
func renderSchedule(r RenderInput) *approvals.ProposedFile {
	checkIns := r.Path == CheckInsFile
	now := r.Facts.Now
	if now.IsZero() {
		now = time.Now()
	}
	out := &approvals.ProposedFile{Renderer: approvals.RenderSchedule, Schedule: &approvals.ScheduleChange{CheckIns: checkIns}}
	if r.Old != nil {
		if s, ds := ParseSchedule(r.Path, r.Old, checkIns); Errors(ds) == 0 {
			out.Schedule.Before, out.Schedule.BeforeCron = s.Describe(checkIns), s.Cron.String()
		}
	}
	if r.New != nil {
		s, ds := ParseSchedule(r.Path, r.New, checkIns)
		if Errors(ds) > 0 {
			return nil
		}
		out.Schedule.After, out.Schedule.AfterCron = s.Describe(checkIns), s.Cron.String()
		out.Schedule.Next = s.nextRuns(now, 3)
	}
	if !checkIns {
		out.Schedule.Task = taskTitle(r.Tree, path.Dir(r.Path))
	}
	return out
}

// taskTitle is the title of the task in folder dir of t, or its folder's name.
func taskTitle(t Tree, dir string) string {
	if t != nil {
		if b, ok := t.Read(dir + "/task.md"); ok {
			if d, ds := ParseTask(dir+"/task.md", b); Errors(ds) == 0 && d.Title != "" {
				return d.Title
			}
		}
	}
	return path.Base(dir)
}

// Task is a task.md: its front matter and its brief.
type Task struct {
	Title  string `yaml:"title"`
	Status string `yaml:"status,omitempty"`
	Due    string `yaml:"due,omitempty"`
	Model  string `yaml:"model,omitempty"`
	// Brief is the markdown after the front matter.
	Brief string `yaml:"-"`
}

// TaskOf is a task as its task.md has it; model is its schedule's model.
func TaskOf(t store.Task) Task {
	out := Task{Title: t.Title, Status: t.Status, Due: t.Due, Brief: t.Details}
	if t.Schedule != nil {
		out.Model = t.Schedule.Model
	}
	return out
}

// FormatTask writes a task.md.
func FormatTask(t Task) []byte {
	var b bytes.Buffer
	b.WriteString("---\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(t)
	_ = enc.Close()
	b.WriteString("---\n")
	if t.Brief != "" {
		b.WriteString(strings.TrimRight(t.Brief, "\n") + "\n")
	}
	return b.Bytes()
}

// ParseTask reads a task.md at p.
func ParseTask(p string, b []byte) (Task, []Diagnostic) {
	var t Task
	bad := func(line int, format string, args ...any) []Diagnostic {
		return []Diagnostic{{Path: p, Line: line, Severity: Error, Code: CodeFrontMatter, Message: fmt.Sprintf(format, args...)}}
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return t, bad(1, "a task starts with front matter between --- lines: title, and status, due and model where it has them")
	}
	fm, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		fm, ok = strings.CutSuffix(strings.TrimRight(rest, "\n"), "\n---")
		if !ok {
			return t, bad(1, "the front matter has no closing --- line")
		}
		body = ""
	}
	dec := yaml.NewDecoder(strings.NewReader(fm))
	dec.KnownFields(true)
	if err := dec.Decode(&t); err != nil && !errors.Is(err, io.EOF) {
		ds := yamlProblems(p, err)
		for i := range ds {
			ds[i].Code = CodeFrontMatter
			ds[i].Message = strings.Replace(ds[i].Message, " is not a key of studiorepo.Task", " is not a key of a task: title, status, due, model", 1)
			if ds[i].Line > 0 {
				ds[i].Line++ // past the opening ---
			}
		}
		return t, ds
	}
	t.Brief = strings.TrimLeft(body, "\n")
	var out []Diagnostic
	line := func(key string) int {
		if n := keyLine([]byte(fm), key); n > 0 {
			return n + 1
		}
		return 1
	}
	if err := teammates.CheckTaskTitle(t.Title); err != nil {
		out = append(out, bad(line("title"), "title: %s", invalidText(err))...)
	}
	switch t.Status {
	case "", store.TaskOpen, store.TaskInProgress, store.TaskDone:
	default:
		out = append(out, bad(line("status"), "status: %q is open, in_progress or done", t.Status)...)
	}
	if t.Due != "" {
		if err := teammates.CheckTaskDue(t.Due); err != nil {
			out = append(out, bad(line("due"), "due: %s", invalidText(err))...)
		}
	}
	if err := teammates.CheckTaskDetails(t.Brief); err != nil {
		out = append(out, bad(0, "the brief: %s", invalidText(err))...)
	}
	if t.Model != "" {
		if err := teammates.CheckModel(t.Model); err != nil {
			out = append(out, bad(line("model"), "model: %s", invalidText(err))...)
		}
	}
	return t, out
}

func checkTaskFile(_ Input, ch Change) []Diagnostic {
	if TaskName(ch.Path) == CheckInsName {
		return []Diagnostic{{Path: ch.Path, Severity: Error, Code: CodeTask,
			Message: "tasks/check-ins/ holds the schedule of your check-ins; a task needs a name of its own"}}
	}
	_, ds := ParseTask(ch.Path, ch.New)
	return ds
}

// TaskName is the folder name of a task's file, tasks/<name>/…; "" outside tasks/.
func TaskName(p string) string {
	parts := strings.Split(p, "/")
	if len(parts) < 3 || parts[0] != "tasks" {
		return ""
	}
	return parts[1]
}

// checkTasks checks what a push changes across a task's files: a schedule needs its task.md,
// and a task.md's model is one the teammate offers, for a task that has a schedule.
func checkTasks(in Input) []Diagnostic {
	if in.Tip == nil {
		return nil
	}
	var out []Diagnostic
	// The models the teammate offers: teammate.yaml's as the push leaves it, which names none
	// besides the default when it has no model; without the file, what Studio knows of the
	// teammate (Facts); nil when neither says, and then any model goes.
	offered := in.Facts.Models
	if b, ok := in.Tip.Read(SettingsFile); ok {
		if s, ds := ParseSettings(b); Errors(ds) == 0 {
			offered = s.offered()
			if offered == nil {
				offered = []string{}
			}
		}
	}
	for _, ch := range in.Final {
		name := TaskName(ch.Path)
		if name == "" || name == CheckInsName {
			continue
		}
		dir := "tasks/" + name
		switch path.Base(ch.Path) {
		case "schedule":
			if file, _ := in.Tip.Stat(dir + "/task.md"); !ch.Deleted && !file {
				out = append(out, Diagnostic{Path: ch.Path, Severity: Error, Code: CodeTask,
					Message: "a schedule runs a task: write " + dir + "/task.md beside it, with its title and brief"})
			}
		case "task.md":
			if ch.Deleted {
				// Studio keeps every task, with its runs: one that is finished is done.
				out = append(out, Diagnostic{Path: ch.Path, Severity: Error, Code: CodeTask,
					Message: "a task stays, with its runs and notes: set status: done in its front matter when it is finished"})
				continue
			}
			t, ds := ParseTask(ch.Path, ch.New)
			if d, gated := userTaskChange(in, ch, t); gated {
				out = append(out, d)
			}
			if Errors(ds) > 0 || t.Model == "" {
				continue
			}
			if file, _ := in.Tip.Stat(dir + "/schedule"); !file {
				out = append(out, Diagnostic{Path: ch.Path, Line: keyLine(ch.New, "model"), Severity: Error, Code: CodeFrontMatter,
					Message: "model is the model of the task's scheduled runs, and it has no schedule; leave it out"})
			} else if offered != nil && !slices.Contains(offered, t.Model) {
				msg := fmt.Sprintf("model: %s is not a model you offer (%s)", t.Model, strings.Join(offered, ", "))
				if len(offered) == 0 {
					msg = fmt.Sprintf("model: %s is not a model you offer: you run on your default only; leave model out", t.Model)
				}
				out = append(out, Diagnostic{Path: ch.Path, Line: keyLine(ch.New, "model"), Severity: Error, Code: CodeFrontMatter, Message: msg})
			}
		}
	}
	return out
}

// userTaskChange refuses a change on main of the title or brief of a task the user made, now
// t: the user approves those (Facts.UserTasks), through a proposal, unless the teammate's Always
// approve is on. Its status, due and model stay the teammate's to change, and so do its own
// tasks.
func userTaskChange(in Input, ch Change, t Task) (Diagnostic, bool) {
	if !UserTaskFile(ch.Path, in) || !strings.EqualFold(in.Branch, Branch) || in.Gated || in.Facts.ApproveTasks || ch.Old == nil {
		return Diagnostic{}, false
	}
	old, ds := ParseTask(ch.Path, ch.Old)
	if Errors(ds) > 0 {
		return Diagnostic{}, false
	}
	what := taskChanges(old, t)
	if len(what) == 0 {
		return Diagnostic{}, false
	}
	return Diagnostic{Path: ch.Path, Severity: Error, Code: CodeGated, Message: "the user made this task: its " + strings.Join(what, " and ") +
		" change on main only with their approval: push the change to a branch propose/<name> (git push origin HEAD:propose/<name>), " +
		"and Studio shows it to them as a proposal. Its status and due are yours to change on main"}, true
}

// taskChanges names what of a task's title and brief differ between old and t.
func taskChanges(old, t Task) []string {
	var what []string
	if old.Title != t.Title {
		what = append(what, "title")
	}
	if strings.TrimSpace(old.Brief) != strings.TrimSpace(t.Brief) {
		what = append(what, "brief")
	}
	return what
}

// TaskTextChanged reports whether a task.md's title or brief differ between old and new, as
// far as both read as a task: what of the user's tasks they approve.
func TaskTextChanged(old, new []byte) bool {
	o, ods := ParseTask("task.md", old)
	n, nds := ParseTask("task.md", new)
	return Errors(ods) == 0 && Errors(nds) == 0 && len(taskChanges(o, n)) > 0
}

func clockOf(s string) (hour, minute int, ok bool) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		return 0, 0, false
	}
	return t.Hour(), t.Minute(), true
}
