package studiorepo

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// The settings modules' files: soul.md, the teammate's instructions as they are, and
// teammate.yaml, the settings a teammate's work depends on. What stays in Studio's settings
// only: the name (the repository is named by it), the avatar, the harness and provider (keys),
// the approval scope the cards preselect, the repository switches themselves, and the turns a
// day (a budget the user sets for the teammate, not the teammate's to propose).

// Settings are teammate.yaml.
type Settings struct {
	Role     string   `yaml:"role,omitempty"`
	Model    string   `yaml:"model,omitempty"`
	Models   []string `yaml:"models,flow,omitempty"`
	Effort   string   `yaml:"effort,omitempty"`
	Security string   `yaml:"security,omitempty"`
	Browser  struct {
		Stealth      bool `yaml:"stealth"`
		SharePages   bool `yaml:"share-pages"`
		OwnTab       bool `yaml:"own-tab"`
		OwnLocalhost bool `yaml:"own-localhost"`
		// WebGPU is left out while off, so a teammate.yaml without it stays as it was.
		WebGPU bool `yaml:"webgpu,omitempty"`
	} `yaml:"browser"`
	Memory struct {
		Learn bool `yaml:"learn"`
		Dream bool `yaml:"dream"`
	} `yaml:"memory"`
	Git struct {
		Name         string `yaml:"name,omitempty"`
		Email        string `yaml:"email,omitempty"`
		HostIdentity bool   `yaml:"host-identity"`
	} `yaml:"git"`
	// Tasks.AlwaysApprove lets the teammate change the title and brief of the user's tasks on
	// main without a proposal; left out while off, so a teammate.yaml without it stays as it was.
	Tasks struct {
		AlwaysApprove bool `yaml:"always-approve,omitempty"`
	} `yaml:"tasks,omitempty"`
	// OnItsOwn is how far it goes without the user, store.OwnSuggests or store.OwnActs; left out
	// while off. How many steps of its own a day it starts stays the user's setting in Studio.
	OnItsOwn string `yaml:"on-its-own,omitempty"`
}

// OwnLevels are the values of on-its-own, the lower first; left out is off.
var OwnLevels = []string{store.OwnSuggests, store.OwnActs}

// SettingsOf are a teammate's settings as teammate.yaml has them.
func SettingsOf(tm store.Teammate) Settings {
	var s Settings
	s.Role, s.Model, s.Models, s.Security = tm.Role, tm.Model, slices.Clone(tm.Models), tm.SecurityLevel
	s.Effort = tm.Effort
	s.Browser.Stealth, s.Browser.SharePages, s.Browser.OwnTab, s.Browser.OwnLocalhost = tm.BrowserStealth, tm.BrowserSharePages, tm.BrowserOwnTab, tm.BrowserOwnLocalhost
	s.Browser.WebGPU = tm.BrowserWebGPU
	s.Memory.Learn, s.Memory.Dream = tm.MemoryLearn, tm.MemoryDream
	s.Git.Name, s.Git.Email, s.Git.HostIdentity = tm.GitName, tm.GitEmail, tm.UseHostGitIdentity
	s.Tasks.AlwaysApprove = tm.AlwaysApproveTasks
	s.OnItsOwn = tm.OnItsOwn
	return s
}

// Equal reports whether s and o say the same.
func (s Settings) Equal(o Settings) bool { return bytes.Equal(FormatSettings(s), FormatSettings(o)) }

// Apply writes s into tm's fields.
func (s Settings) Apply(tm *store.Teammate) {
	tm.Role, tm.Model, tm.Effort, tm.SecurityLevel = s.Role, s.Model, s.Effort, s.Security
	tm.Models = []string{}
	for _, m := range s.Models {
		if m != s.Model && !slices.Contains(tm.Models, m) {
			tm.Models = append(tm.Models, m)
		}
	}
	tm.BrowserStealth, tm.BrowserSharePages, tm.BrowserOwnTab, tm.BrowserOwnLocalhost = s.Browser.Stealth, s.Browser.SharePages, s.Browser.OwnTab, s.Browser.OwnLocalhost
	tm.BrowserWebGPU = s.Browser.WebGPU
	tm.MemoryLearn, tm.MemoryDream = s.Memory.Learn, s.Memory.Dream
	tm.GitName, tm.GitEmail, tm.UseHostGitIdentity = s.Git.Name, s.Git.Email, s.Git.HostIdentity
	tm.AlwaysApproveTasks = s.Tasks.AlwaysApprove
	tm.OnItsOwn = s.OnItsOwn
}

// settingsHeader opens teammate.yaml.
const settingsHeader = "# Your settings in Studio. A change reaches main through a proposal the user approves:\n" +
	"# push it to a branch propose/<name>. security is locked, guarded, assisted or open; left out, the\n" +
	"# environment's. models are offered in chats besides model, the default. effort is how long you\n" +
	"# think: low, medium, high, xhigh or max; left out, the model's own default. on-its-own is how\n" +
	"# far you go without the user: suggests or acts; left out, off.\n"

// FormatSettings writes teammate.yaml.
func FormatSettings(s Settings) []byte {
	var b bytes.Buffer
	b.WriteString(settingsHeader)
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(s)
	_ = enc.Close()
	return b.Bytes()
}

// ParseSettings reads teammate.yaml, with what is wrong in it.
func ParseSettings(b []byte) (Settings, []Diagnostic) {
	var s Settings
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil && !errors.Is(err, io.EOF) {
		return s, yamlProblems(SettingsFile, err)
	}
	var out []Diagnostic
	bad := func(key, format string, args ...any) {
		out = append(out, Diagnostic{Path: SettingsFile, Line: keyLine(b, key), Severity: Error, Code: CodeYAML, Message: key + ": " + fmt.Sprintf(format, args...)})
	}
	if s.Security != "" && !slices.Contains(store.Levels, s.Security) {
		bad("security", "%q is not a security level: locked, guarded, assisted or open, or leave it out for the environment's", s.Security)
	}
	if s.Effort != "" && !slices.Contains(harness.Efforts, s.Effort) {
		bad("effort", "%q is not a thinking level: low, medium, high, xhigh or max, or leave it out for the model's own", s.Effort)
	}
	if s.OnItsOwn != store.OwnOff && !slices.Contains(OwnLevels, s.OnItsOwn) {
		bad("on-its-own", "%q is neither suggests nor acts; leave it out for off", s.OnItsOwn)
	}
	for key, err := range map[string]error{"role": teammates.CheckRole(s.Role), "name": checkIfSet(s.Git.Name, teammates.CheckGitName),
		"email": checkIfSet(s.Git.Email, teammates.CheckGitEmail), "model": checkIfSet(s.Model, teammates.CheckModel)} {
		if err != nil {
			bad(key, "%s", invalidText(err))
		}
	}
	for _, m := range s.Models {
		if err := teammates.CheckModel(m); err != nil {
			bad("models", "%s", invalidText(err))
		}
	}
	var tm store.Teammate
	s.Apply(&tm)
	if len(tm.Models) > 20 {
		bad("models", "a teammate offers at most 20 models besides its default")
	}
	slices.SortStableFunc(out, func(a, b Diagnostic) int { return a.Line - b.Line })
	return s, out
}

func checkIfSet(v string, check func(string) error) error {
	if v == "" {
		return nil
	}
	return check(v)
}

// offered are the models a teammate.yaml offers: its default and the others.
func (s Settings) offered() []string {
	out := slices.Clone(s.Models)
	if s.Model != "" {
		out = append(out, s.Model)
	}
	return out
}

func checkSettingsFile(_ Input, ch Change) []Diagnostic {
	_, ds := ParseSettings(ch.New)
	return ds
}

// yamlLine is the line yaml.v3 names in its errors.
var yamlLine = regexp.MustCompile(`line (\d+): `)

// yamlProblems are a YAML file's parse errors as diagnostics.
func yamlProblems(p string, err error) []Diagnostic {
	var msgs []string
	var te *yaml.TypeError
	if errors.As(err, &te) {
		msgs = te.Errors
	} else {
		msgs = []string{err.Error()}
	}
	var out []Diagnostic
	for _, m := range msgs {
		m = strings.TrimPrefix(m, "yaml: ")
		line := 0
		if sm := yamlLine.FindStringSubmatch(m); sm != nil {
			line, _ = strconv.Atoi(sm[1])
			m = strings.Replace(m, sm[0], "", 1)
		}
		m = strings.Replace(m, " not found in type studiorepo.Settings", " is not a setting", 1)
		m = strings.Replace(m, " not found in type ", " is not a key of ", 1)
		out = append(out, Diagnostic{Path: p, Line: line, Severity: Error, Code: CodeYAML, Message: m})
	}
	return out
}

// keyLine is the first line of b that sets key, or 0.
func keyLine(b []byte, key string) int {
	n := 0
	for l := range strings.Lines(string(b)) {
		n++
		if strings.HasPrefix(strings.TrimSpace(l), key+":") {
			return n
		}
	}
	return 0
}

// renderSettings shows a change of teammate.yaml as the settings it changes.
func renderSettings(r RenderInput) *approvals.ProposedFile {
	before, _ := ParseSettings(r.Old)
	after, ds := ParseSettings(r.New)
	if Errors(ds) > 0 {
		return nil
	}
	var out []approvals.SettingChange
	add := func(key, label, b, a string) {
		if a != b {
			out = append(out, approvals.SettingChange{Key: key, Label: label, Before: b, After: a})
		}
	}
	onOff := func(v bool) string {
		if v {
			return "on"
		}
		return "off"
	}
	effortName := func(e string) string { return cmp.Or(e, "the model's own") }
	level := func(l string) string {
		if l == "" {
			return "the environment's"
		}
		return l
	}
	add("role", "Role", before.Role, after.Role)
	add("model", "Default model", before.Model, after.Model)
	add("models", "Other models", strings.Join(before.Models, ", "), strings.Join(after.Models, ", "))
	add("effort", "Thinking level", effortName(before.Effort), effortName(after.Effort))
	add("security", "Security level", level(before.Security), level(after.Security))
	add("browser.stealth", "Browser stealth mode", onOff(before.Browser.Stealth), onOff(after.Browser.Stealth))
	add("browser.share-pages", "Share the pages you visited", onOff(before.Browser.SharePages), onOff(after.Browser.SharePages))
	add("browser.own-tab", "A tab of its own", onOff(before.Browser.OwnTab), onOff(after.Browser.OwnTab))
	add("browser.own-localhost", "Its own localhost without asking", onOff(before.Browser.OwnLocalhost), onOff(after.Browser.OwnLocalhost))
	add("browser.webgpu", "WebGPU in the browser", onOff(before.Browser.WebGPU), onOff(after.Browser.WebGPU))
	add("memory.learn", "Learn from chats", onOff(before.Memory.Learn), onOff(after.Memory.Learn))
	add("memory.dream", "Dream", onOff(before.Memory.Dream), onOff(after.Memory.Dream))
	add("git.name", "Git name", before.Git.Name, after.Git.Name)
	add("git.email", "Git email", before.Git.Email, after.Git.Email)
	add("git.host-identity", "Commit as you", onOff(before.Git.HostIdentity), onOff(after.Git.HostIdentity))
	add("tasks.always-approve", "Always approve changes to your tasks", onOff(before.Tasks.AlwaysApprove), onOff(after.Tasks.AlwaysApprove))
	own, ownLevel := "On its own", func(l string) string { return cmp.Or(l, "off") }
	if slices.Index(OwnLevels, after.OnItsOwn) > slices.Index(OwnLevels, before.OnItsOwn) {
		own += RelaxedMark
	}
	add("on-its-own", own, ownLevel(before.OnItsOwn), ownLevel(after.OnItsOwn))
	if len(out) == 0 {
		return nil
	}
	return &approvals.ProposedFile{Renderer: approvals.RenderSettings, Settings: out}
}

func checkSoul(_ Input, ch Change) []Diagnostic {
	if err := teammates.CheckSoul(string(ch.New)); err != nil {
		return []Diagnostic{{Path: ch.Path, Severity: Error, Code: CodePage, Message: invalidText(err)}}
	}
	return nil
}

// invalidText is a validator's message without its ErrInvalid prefix.
func invalidText(err error) string {
	return strings.TrimPrefix(err.Error(), teammates.ErrInvalid.Error()+": ")
}

// renderSoul shows a change of the instructions as the two texts, which the card compares
// word by word.
func renderSoul(r RenderInput) *approvals.ProposedFile {
	return &approvals.ProposedFile{Renderer: approvals.RenderText, Before: string(r.Old), After: string(r.New)}
}
