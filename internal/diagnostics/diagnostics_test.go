package diagnostics

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
)

func TestReportIsAnonymized(t *testing.T) {
	var log []string
	for i := range 600 {
		log = append(log, fmt.Sprintf("time=2026-12-11T10:00:%02d level=INFO msg=line%d", i%60, i))
	}
	log = append(log,
		`level=WARN msg="sandbox stopped" sandbox=checkout-service teammate=Maximiliane data=/home/sam/.local/share/sandbox-studio`,
		`level=INFO msg="forge reached" url=https://git.corp.internal/team/app ip=192.168.178.20 from=nas.local`,
		`level=INFO msg="identity" email=sam.k@example.com sandbox=checkout-service host=git.corp.internal`,
		`level=INFO msg="data" dir=/srv/studio-data/sandboxes`,
	)
	in := Input{
		Studio: "v0.40.0", MSB: "0.8.3", OS: "linux", Arch: "amd64",
		Doctor: doctor.Report{Checks: []doctor.Check{
			{ID: "msb", Name: "microsandbox", Status: doctor.OK, Message: "msb 0.8.3 at /home/sam/.local/bin/msb"},
			{ID: "disk", Name: "Disk space", Status: doctor.Warn, Message: "4 GiB free in /home/sam", Fix: "Free some space on devbox."},
		}},
		Counts: Counts{Environments: 1, Computers: 3, Chats: 12, Teammates: 2, MCPServers: 1},
		Log:    log,
		Names: []reports.Name{{Text: "checkout-service", Label: "computer"}, {Text: "Maximiliane", Label: "teammate"},
			{Text: "devbox", Label: "machine"}, {Text: "/srv/studio-data", Label: "path"}},
		At: time.Date(2026, 12, 11, 14, 2, 0, 0, time.UTC),
	}
	text, n := Text(in)
	for _, leak := range []string{"/home/sam", "sam.k", "checkout-service", "Maximiliane", "git.corp.internal", "nas.local", "192.168.178.20",
		"example.com", "devbox", "/srv/studio-data", "/team/app"} {
		if strings.Contains(text, leak) {
			t.Errorf("%q survives:\n%s", leak, text)
		}
	}
	if n == 0 {
		t.Error("nothing counted as replaced")
	}
	for _, want := range []string{
		"Studio  v0.40.0", "msb     0.8.3", "System  linux/amd64",
		"environments 1 · computers 3 · chats 12 · teammates 2 · MCP servers 1",
		"Host checks: 1 check passed · 1 warning: Disk space",
		"Fix: Free some space on <machine-1>.",
		"Log: the last 500 lines",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	// The same value reads the same stand-in everywhere: the user's home in the checks and the
	// log, the computer and the host on two lines each.
	for _, re := range []string{`(?s)/home/<user-1>/\.local/bin/msb.*/home/<user-1>/\.local/share`, `(?s)sandbox=<computer-1>.*sandbox=<computer-1>`,
		`(?s)https://<host-1>/<path-1>.*host=<host-1>`, `dir=<path-\d>/sandboxes`} {
		if !regexp.MustCompile(re).MatchString(text) {
			t.Errorf("no match for %s in\n%s", re, text)
		}
	}
	if strings.Contains(text, "msg=line99\n") || !strings.Contains(text, "msg=line599") {
		t.Error("the log isn't its last 500 lines")
	}
}

func TestDoctorSummary(t *testing.T) {
	r := doctor.Report{Checks: []doctor.Check{{Name: "a", Status: doctor.OK}, {Name: "b", Status: doctor.OK}, {Name: "Ports", Status: doctor.Fail}, {Name: "Disk", Status: doctor.Warn}}}
	if got := DoctorSummary(r); got != "2 checks passed · 1 failure: Ports · 1 warning: Disk" {
		t.Errorf("summary %q", got)
	}
	if got := DoctorSummary(doctor.Report{Checks: []doctor.Check{{Status: doctor.OK}}}); got != "1 check passed" {
		t.Errorf("summary %q", got)
	}
}
