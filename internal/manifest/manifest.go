// Package manifest writes parts of an environment's configuration as they stand in the
// environment file in YAML (docs/design/gates-and-grants.md, stage 5). A proposal shows its
// change as lines of that file, so these are the objects proposals change: a network rule, a
// teammate's instructions, a task's schedule, a tool's policy and the computers of an MCP
// server. Reading the whole file from YAML, and applying one, comes with the manifest itself;
// until then the file Studio exports is the JSON one (internal/api/environment_files.go), and
// nothing here is read back.
package manifest

import (
	"bytes"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Paths of the file's objects, as proposals name them.
const (
	Rules = "network.rules"
)

// Instructions is the path of a teammate's instructions.
func Instructions(teammate string) string { return "teammates." + Key(teammate) + ".instructions" }

// Schedules is the path of the schedules of a teammate's tasks.
func Schedules(teammate string) string { return "teammates." + Key(teammate) + ".schedules" }

// Tools is the path of the policies of an MCP server's tools.
func Tools(server string) string { return "mcp.servers." + Key(server) + ".tools" }

// ToolNote is the path of the user's note on a tool of an MCP server.
func ToolNote(server, tool string) string { return Tools(server) + "." + Key(tool) + ".note" }

// Computers is the path of the computers an MCP server is given to.
func Computers(server string) string { return "mcp.servers." + Key(server) + ".computers" }

// Servers is the path of the environment's MCP servers.
const Servers = "mcp.servers"

// Key is a name as a key of the file: lower case, with a dash for whatever isn't a letter or
// a digit, so that a path such as teammates.ada.instructions reads as one.
func Key(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	if b.Len() == 0 {
		return "unnamed"
	}
	return b.String()
}

// Rule is a network rule in the file. An allow rule doesn't say its action. Computer and
// Teammate name whom it is for; neither is the whole environment.
type Rule struct {
	Host  string `yaml:"host"`
	Ports []int  `yaml:"ports,flow,omitempty"`
	// PortRanges are written as 8000-8100.
	PortRanges  []string `yaml:"portRanges,flow,omitempty"`
	Action      string   `yaml:"action,omitempty"`
	Method      string   `yaml:"method,omitempty"`
	Path        string   `yaml:"path,omitempty"`
	Computer    string   `yaml:"computer,omitempty"`
	Teammate    string   `yaml:"teammate,omitempty"`
	BrowserOnly bool     `yaml:"browserOnly,omitempty"`
	Until       string   `yaml:"until,omitempty"`
	Note        string   `yaml:"note,omitempty"`
}

// Schedule is a task's schedule in the file, as store.TaskSchedule has it, with the task it
// runs and the computer its runs go to.
type Schedule struct {
	Task       string   `yaml:"task"`
	Repeat     string   `yaml:"repeat"`
	Date       string   `yaml:"date,omitempty"`
	Time       string   `yaml:"time,omitempty"`
	Days       []string `yaml:"days,flow,omitempty"`
	EveryHours int      `yaml:"everyHours,omitempty"`
	FromHour   *int     `yaml:"fromHour,omitempty"`
	ToHour     *int     `yaml:"toHour,omitempty"`
	Until      string   `yaml:"until,omitempty"`
	Runs       int      `yaml:"runs,omitempty"`
	Quiet      bool     `yaml:"quiet,omitempty"`
	Thread     string   `yaml:"thread,omitempty"`
	Paused     bool     `yaml:"paused,omitempty"`
	Model      string   `yaml:"model,omitempty"`
	Computer   string   `yaml:"computer,omitempty"`
}

// ScheduleOf is the schedule s of the task named task, whose runs go to computer.
func ScheduleOf(task string, s store.TaskSchedule, computer string) Schedule {
	out := Schedule{Task: task, Repeat: s.Repeat, Date: s.Date, Time: s.Time, Days: s.Days, EveryHours: s.EveryHours,
		Until: s.Until, Runs: s.Runs, Quiet: s.Quiet, Paused: s.Paused, Model: s.Model, Computer: computer,
		Thread: s.Thread}
	if s.Repeat == store.RepeatHours {
		from, to := s.FromHour, s.ToHour
		out.FromHour, out.ToHour = &from, &to
	}
	return out
}

// YAML writes v, one of the file's objects or a list of them, as it stands in the file, with
// two spaces a level. Nothing, an empty list or an empty text is the empty string.
func YAML(v any) string {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	_ = enc.Close()
	out := strings.TrimRight(buf.String(), "\n")
	switch out {
	case "[]", "{}", "null", `""`:
		return ""
	}
	return out
}
