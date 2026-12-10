package manifest

import (
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestKey(t *testing.T) {
	for name, want := range map[string]string{
		"Ada":              "ada",
		"Finn the Second":  "finn-the-second",
		"  issue_tracker ": "issue_tracker",
		"R&D / ops":        "r-d-ops",
		"":                 "unnamed",
		"!!!":              "unnamed",
	} {
		if got := Key(name); got != want {
			t.Errorf("Key(%q) = %q; want %q", name, got, want)
		}
	}
	if got := Instructions("Ada"); got != "teammates.ada.instructions" {
		t.Errorf("Instructions: %q", got)
	}
}

func TestYAML(t *testing.T) {
	rules := []Rule{
		{Host: "registry.npmjs.org"},
		{Host: "api.example.com", Ports: []int{443}, Computer: "ada-dev"},
		{Host: "ads.example.com", Action: "deny", Teammate: "Ada", Note: "no trackers: ever"},
	}
	want := `- host: registry.npmjs.org
- host: api.example.com
  ports: [443]
  computer: ada-dev
- host: ads.example.com
  action: deny
  teammate: Ada
  note: 'no trackers: ever'`
	if got := YAML(rules); got != want {
		t.Errorf("rules:\n%s\nwant:\n%s", got, want)
	}
	for _, empty := range []any{[]Rule{}, []Rule(nil), map[string]string{}, ""} {
		if got := YAML(empty); got != "" {
			t.Errorf("YAML(%#v) = %q; want nothing", empty, got)
		}
	}

	days := ScheduleOf("Dependency updates", store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "07:00"}, "finn-dev")
	want = `- task: Dependency updates
  repeat: days
  time: "07:00"
  days: [mon]
  computer: finn-dev`
	if got := YAML([]Schedule{days}); got != want {
		t.Errorf("schedule:\n%s\nwant:\n%s", got, want)
	}
	// An hourly schedule says its hours, midnight too.
	hours := ScheduleOf("Check the queue", store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 2, FromHour: 0, ToHour: 24, Runs: 10}, "")
	want = `- task: Check the queue
  repeat: hours
  everyHours: 2
  fromHour: 0
  toHour: 24
  runs: 10`
	if got := YAML([]Schedule{hours}); got != want {
		t.Errorf("hourly schedule:\n%s\nwant:\n%s", got, want)
	}
}
