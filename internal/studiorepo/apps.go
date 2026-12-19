package studiorepo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The apps module (docs/design/apps.md): apps/<name>/app.yaml says what an app is called and
// what it shows, a page of this repository or a port of the teammate's computer, and is gated;
// jobs/<job>.yaml says which program serves it, and is free, as the app's code is.

// MaxApps is how many apps a teammate keeps.
const MaxApps = 8

const (
	// appDefaultIdle and appMaxIdle bound idle-stop.
	appDefaultIdle = 30 * time.Minute
	appMaxIdle     = 24 * time.Hour
	// maxAppTitle and maxAppFile bound an app's title, in characters, and its file, in bytes.
	maxAppTitle = 60
	maxAppFile  = 16 << 10
	// appRetries and appMaxRetries are jobs.DefaultRetries and jobs.MaxRetries.
	appRetries    = 5
	appMaxRetries = 20
)

// AppDoc is apps/<name>/app.yaml.
type AppDoc struct {
	Title string    `yaml:"title"`
	Icon  string    `yaml:"icon,omitempty"`
	Page  string    `yaml:"page,omitempty"`
	Serve *ServeDoc `yaml:"serve,omitempty"`
}

// ServeDoc is how a served app runs.
type ServeDoc struct {
	Job      string `yaml:"job"`
	Computer string `yaml:"computer,omitempty"`
	Start    string `yaml:"start,omitempty"`
	IdleStop string `yaml:"idle-stop,omitempty"`
}

// JobDoc is jobs/<name>.yaml: the program of a served app.
type JobDoc struct {
	Command    string `yaml:"command"`
	Dir        string `yaml:"dir,omitempty"`
	Port       int    `yaml:"port"`
	Restart    string `yaml:"restart,omitempty"`
	MaxRetries *int   `yaml:"max-retries,omitempty"`
}

// AppFile and JobFile are the files of the app and the job called name.
func AppFile(name string) string { return "apps/" + name + "/app.yaml" }

// JobFile is the file of the job called name.
func JobFile(name string) string { return "jobs/" + name + ".yaml" }

// appName is the app whose file p is, or "".
func appName(p string) string {
	if dir, file := path.Split(p); file == "app.yaml" && strings.HasPrefix(dir, "apps/") && strings.Count(p, "/") == 2 {
		return path.Base(dir)
	}
	return ""
}

// ValidAppName says why name can't name an app, or "".
func ValidAppName(name string) string {
	if !agentproto.ValidJobName(name) || !Match("<name>", name) {
		return fmt.Sprintf("%q can't name an app: use letters, digits, dots, dashes and underscores, starting with a letter or digit, at most %d", name, agentproto.MaxJobName)
	}
	return ""
}

// CheckApp completes a with the defaults and says why it can't be an app, or nil.
func CheckApp(a *store.App) error {
	if why := ValidAppName(a.Name); why != "" {
		return errors.New(why)
	}
	a.Title = strings.Join(strings.Fields(a.Title), " ")
	switch {
	case a.Title == "":
		return errors.New("an app needs a title")
	case utf8.RuneCountInString(a.Title) > maxAppTitle:
		return fmt.Errorf("title: at most %d characters", maxAppTitle)
	case strings.ContainsFunc(a.Title, unprintable):
		return errors.New("title: plain text, without control characters")
	case a.Icon != "" && !slices.Contains(agentproto.AppIcons, a.Icon):
		return fmt.Errorf("icon: %q is not one of %s", a.Icon, strings.Join(agentproto.AppIcons, ", "))
	case a.Page == "" && a.Serve == nil:
		return errors.New("an app shows a page of your Studio repository or serves a port: give page or serve")
	case a.Page != "" && a.Serve != nil:
		return errors.New("an app shows a page or serves a port, not both")
	}
	if a.Page != "" {
		if !pagePlace(a.Page) {
			return fmt.Errorf("page: %q is no page Studio shows: an HTML, markdown, SVG, picture, table or JSON file in projects/<name>/ or one-time/<date>/ of your Studio repository", a.Page)
		}
		return nil
	}
	return checkServe(a.Serve)
}

// pagePlace reports whether p is a file an app can show: an artifact, beside a run's notes. It
// names the places itself, as the layout's own check can't look them up in the layout.
func pagePlace(p string) bool {
	return cleanPath(p) && FileKind(p) != "" && (Match("projects/<name>/**", p) || Match("one-time/<date>/**", p))
}

// unprintable are the characters a title can't have: control characters, and those that turn
// the direction of the text around it.
func unprintable(r rune) bool {
	return r < 0x20 || r >= 0x7f && r < 0xa0 || r >= 0x200b && r <= 0x200f || r >= 0x2028 && r <= 0x202e || r >= 0x2066 && r <= 0x2069 || r == 0xfeff
}

func checkServe(s *store.AppServe) error {
	if !agentproto.ValidJobName(s.Job) {
		return fmt.Errorf("serve: %q is no job's name: use letters, digits, dot, dash and underscore, at most %d", s.Job, agentproto.MaxJobName)
	}
	if utf8.RuneCountInString(s.Computer) > 100 || strings.ContainsFunc(s.Computer, unprintable) {
		return errors.New("computer: give the name of one of your computers, or leave it out")
	}
	switch s.Start {
	case "":
		s.Start = store.AppOnOpen
	case store.AppOnOpen, store.AppKeep:
	default:
		return fmt.Errorf("start: %q is neither on-open nor keep", s.Start)
	}
	if s.Start == store.AppKeep {
		s.IdleStop = 0
	} else if s.IdleStop == 0 {
		s.IdleStop = int(appDefaultIdle / time.Minute)
	}
	if s.IdleStop < 0 || s.IdleStop > int(appMaxIdle/time.Minute) {
		return errors.New("idle-stop: from 1m to 24h")
	}
	return checkAppJob(s)
}

// checkAppJob checks the program of s, and completes it with the defaults.
func checkAppJob(s *store.AppServe) error {
	s.Command = strings.TrimSpace(s.Command)
	dir, err := jobDir(s.Dir)
	if err != nil {
		return err
	}
	if s.Dir = dir; s.Command == "" {
		return errors.New("command: an app needs the command that serves it")
	}
	if err := agentproto.CheckJobCommand([]string{s.Command}, s.Dir); err != nil {
		return err
	}
	if s.Port < 1 || s.Port > 65535 {
		return errors.New("port: an app needs the port it serves on, 1 to 65535")
	}
	switch s.Restart {
	case "":
		s.Restart = store.RestartOnFailure
	case store.RestartNever, store.RestartOnFailure, store.RestartAlways:
	default:
		return fmt.Errorf("restart: %q is neither never, on-failure nor always", s.Restart)
	}
	if s.Restart == store.RestartNever {
		s.MaxRetries = 0
	}
	if s.MaxRetries < 0 || s.MaxRetries > appMaxRetries {
		return fmt.Errorf("max-retries: 0 to %d", appMaxRetries)
	}
	return nil
}

// agentHome is the agent user's home directory in a computer (runtime.HomePath).
const agentHome = "/home/agent"

// jobDir is a job's directory in the computer: absolute, or from the home directory with ~/.
func jobDir(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	if dir == "~" {
		dir = agentHome
	} else if rest, ok := strings.CutPrefix(dir, "~/"); ok {
		dir = path.Join(agentHome, rest)
	}
	if !path.IsAbs(dir) || strings.ContainsFunc(dir, unprintable) || len(dir) > 1024 {
		return "", fmt.Errorf("dir: %q is neither absolute nor starts with ~/", dir)
	}
	return path.Clean(dir), nil
}

// ParseApp reads an app from its file and, for a served one, its job's, which read finds.
func ParseApp(name string, b []byte, read func(string) ([]byte, bool)) (store.App, []Diagnostic) {
	p := AppFile(name)
	a := store.App{Name: name}
	fail := func(p string, b []byte, msg string) (store.App, []Diagnostic) {
		key, _, _ := strings.Cut(msg, ":")
		return a, []Diagnostic{{Path: p, Line: keyLine(b, key), Severity: Error, Code: CodeYAML, Message: msg}}
	}
	var doc AppDoc
	if ds := strictYAML(p, b, &doc, map[string]string{
		"studiorepo.AppDoc": "an app: title, icon, page, serve", "studiorepo.ServeDoc": "serve: job, computer, start, idle-stop"}); ds != nil {
		return a, ds
	}
	a.Title, a.Icon, a.Page = doc.Title, doc.Icon, doc.Page
	if doc.Serve == nil {
		if err := CheckApp(&a); err != nil {
			return fail(p, b, err.Error())
		}
		return a, nil
	}
	s := store.AppServe{Job: doc.Serve.Job, Computer: doc.Serve.Computer, Start: doc.Serve.Start}
	if s.Job == "" {
		return fail(p, b, "serve: name the job that serves the app, jobs/<job>.yaml")
	}
	if v := doc.Serve.IdleStop; v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute || d > appMaxIdle {
			return fail(p, b, fmt.Sprintf("idle-stop: %q is no time from 1m to 24h, such as 30m", v))
		}
		if s.Start == store.AppKeep {
			return fail(p, b, "idle-stop: an app that keeps running doesn't stop when idle; leave it out, or start it on-open")
		}
		s.IdleStop = int(d / time.Minute)
	}
	a.Serve = &s
	if !agentproto.ValidJobName(s.Job) {
		return fail(p, b, fmt.Sprintf("job: %q is no job's name", s.Job))
	}
	jp := JobFile(s.Job)
	jb, ok := read(jp)
	if !ok {
		return fail(p, b, "job: write "+jp+" too, with its command and port")
	}
	job, ds := parseJob(jp, jb)
	if ds != nil {
		return a, ds
	}
	s.Command, s.Dir, s.Port, s.Restart, s.MaxRetries = job.Command, job.Dir, job.Port, job.Restart, job.MaxRetries
	if err := CheckApp(&a); err != nil {
		return fail(p, b, err.Error())
	}
	return a, nil
}

// parseJob reads jobs/<name>.yaml as the program of an app.
func parseJob(p string, b []byte) (store.AppServe, []Diagnostic) {
	var doc JobDoc
	if ds := strictYAML(p, b, &doc, map[string]string{"studiorepo.JobDoc": "a job: command, dir, port, restart, max-retries"}); ds != nil {
		return store.AppServe{}, ds
	}
	s := store.AppServe{Command: doc.Command, Dir: doc.Dir, Port: doc.Port, Restart: doc.Restart, MaxRetries: appRetries}
	if doc.MaxRetries != nil {
		s.MaxRetries = *doc.MaxRetries
	}
	if err := checkAppJob(&s); err != nil {
		key, _, _ := strings.Cut(err.Error(), ":")
		return s, []Diagnostic{{Path: p, Line: keyLine(b, key), Severity: Error, Code: CodeYAML, Message: err.Error()}}
	}
	return s, nil
}

// strictYAML decodes b into doc, refusing keys it doesn't know; keys name what the types have.
func strictYAML(p string, b []byte, doc any, keys map[string]string) []Diagnostic {
	if len(b) > maxAppFile {
		return []Diagnostic{{Path: p, Severity: Error, Code: CodeYAML, Message: fmt.Sprintf("the file is larger than %d bytes", maxAppFile)}}
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(doc); err != nil && !errors.Is(err, io.EOF) {
		ds := yamlProblems(p, err)
		for i := range ds {
			for typ, has := range keys {
				ds[i].Message = strings.Replace(ds[i].Message, " is not a key of "+typ, " is not a key of "+has, 1)
			}
		}
		return ds
	}
	return nil
}

// FormatApp writes an app's files: apps/<name>/app.yaml, and jobs/<job>.yaml for a served one.
func FormatApp(a store.App) map[string][]byte {
	doc := AppDoc{Title: a.Title, Icon: a.Icon, Page: a.Page}
	out := map[string][]byte{}
	if s := a.Serve; s != nil {
		doc.Serve = &ServeDoc{Job: s.Job, Computer: s.Computer, Start: s.Start}
		if s.Start == store.AppOnOpen && s.IdleStop > 0 {
			doc.Serve.IdleStop = idleText(s.IdleStop)
		}
		job := JobDoc{Command: s.Command, Dir: s.Dir, Port: s.Port, Restart: s.Restart}
		if rest, ok := strings.CutPrefix(s.Dir, agentHome+"/"); ok {
			job.Dir = "~/" + rest
		}
		if s.Restart != store.RestartNever {
			job.MaxRetries = &s.MaxRetries
		}
		out[JobFile(s.Job)] = yamlOf("# The program of the app "+a.Name+", which Studio starts as a job. Yours to change: push it to main.\n", job)
	}
	out[AppFile(a.Name)] = yamlOf("# An app you keep for the user. A change reaches main through a proposal the user approves.\n", doc)
	return out
}

// idleText is m minutes as idle-stop has them: 30m, 2h.
func idleText(m int) string {
	if m%60 == 0 {
		return fmt.Sprintf("%dh", m/60)
	}
	return fmt.Sprintf("%dm", m)
}

func yamlOf(header string, doc any) []byte {
	var b bytes.Buffer
	b.WriteString(header)
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(doc)
	_ = enc.Close()
	return b.Bytes()
}

// checkAppFile checks an app's file by itself; checkApps checks what it names.
func checkAppFile(_ Input, ch Change) []Diagnostic {
	if why := ValidAppName(appName(ch.Path)); why != "" {
		return []Diagnostic{{Path: ch.Path, Severity: Error, Code: CodeYAML, Message: why}}
	}
	return nil
}

// checkApps checks the apps a push leaves: those whose files it changes read, with the page or
// the job they name, and there are at most MaxApps.
func checkApps(in Input) []Diagnostic {
	if in.Tip == nil {
		return nil
	}
	names := in.Tip.List("apps")
	var out []Diagnostic
	changed := map[string]bool{}
	for _, ch := range in.Final {
		changed[ch.Path] = true
	}
	n, added := 0, ""
	for _, name := range names {
		p := AppFile(name)
		b, ok := in.Tip.Read(p)
		if !ok {
			continue
		}
		if n++; changed[p] {
			added = p
		}
		a, ds := ParseApp(name, b, in.Tip.Read)
		touched := changed[p] || a.Page != "" && changed[a.Page] || a.Serve != nil && changed[JobFile(a.Serve.Job)]
		if !touched {
			continue // an app that was broken before holds up no other push
		}
		out = append(out, ds...)
		if Errors(ds) == 0 && a.Page != "" {
			if file, _ := in.Tip.Stat(a.Page); !file {
				msg := "page: " + a.Page + " isn't in the repository"
				if !changed[p] {
					msg = "the app shows " + a.Page + ", which this push removes: point the app at another page first, or keep it"
				}
				out = append(out, Diagnostic{Path: p, Line: keyLine(b, "page"), Severity: Error, Code: CodeYAML, Message: msg})
			}
		}
	}
	if n > MaxApps && added != "" {
		out = append(out, Diagnostic{Path: added, Severity: Error, Code: CodeYAML,
			Message: fmt.Sprintf("these are %d apps; a teammate keeps at most %d", n, MaxApps)})
	}
	return out
}

// renderApp shows what an app is, and what changes.
func renderApp(r RenderInput) *approvals.ProposedFile {
	name := appName(r.Path)
	side := func(b []byte) *approvals.AppView {
		if b == nil {
			return nil
		}
		a, ds := ParseApp(name, b, r.Tree.Read)
		if Errors(ds) > 0 {
			return nil
		}
		v := AppViewOf(a)
		return &v
	}
	// Both sides read the job as the proposal leaves it: a change to the job alone is no change
	// of the app's file.
	before, after := side(r.Old), side(r.New)
	if r.New != nil && after == nil || r.New == nil && before == nil {
		return nil // the diff says more
	}
	return &approvals.ProposedFile{Renderer: approvals.RenderApp, App: &approvals.AppChange{Name: name, Before: before, After: after}}
}

// AppViewOf is an app as a proposal's card shows it.
func AppViewOf(a store.App) approvals.AppView {
	v := approvals.AppView{Title: a.Title, Icon: a.Icon, Page: a.Page}
	if s := a.Serve; s != nil {
		v.Command, v.Dir, v.Port, v.Computer, v.Start, v.IdleStop = s.Command, s.Dir, s.Port, s.Computer, s.Start, s.IdleStop
	}
	return v
}
