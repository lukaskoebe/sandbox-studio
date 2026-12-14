// Package diagnostics writes the report of Settings → Diagnostics: Studio's and msb's
// versions, the system, the host checks, how many computers, chats, teammates and MCP
// servers there are, and the last lines of Studio's log, anonymized before anyone sees it.
// Studio never sends it anywhere: the user copies or saves it (docs/diagnostics.md).
package diagnostics

import (
	"fmt"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
)

// LogLines is how many of the log's last lines a report has.
const LogLines = 500

// Counts are how many of each thing Studio keeps, in every environment.
type Counts struct {
	Environments int `json:"environments"`
	Computers    int `json:"computers"`
	Chats        int `json:"chats"`
	Teammates    int `json:"teammates"`
	MCPServers   int `json:"mcpServers"`
}

// Computer is one of the VMs Studio keeps, as a report lists it: its name is replaced like
// every other name.
type Computer struct {
	Name      string
	Kind      string // "" for a computer, else browser, mcp-broker, …
	Status    string // the VM's status: running, stopped, …
	CPUs      int
	MemoryMiB int
	DisksMiB  int // the workspace, Docker and home disks together
}

// Input is what a report says.
type Input struct {
	Studio, MSB string // versions
	OS, Arch    string
	Doctor      doctor.Report
	Counts      Counts
	// Computers are every VM Studio keeps; Live says their status is the running Studio's,
	// not what the catalog last recorded.
	Computers []Computer
	Live      bool
	// Schema is the catalog's schema version and KnownSchema the newest this binary knows;
	// 0 when unknown.
	Schema, KnownSchema int
	Log                 []string // the log's last lines, oldest first
	// Notes say what the report couldn't find out, such as a catalog it couldn't read.
	Notes []string
	// Names are what Studio knows could identify the user, as for agents' reports
	// (reports.Name): they are replaced along with hosts, paths, addresses and emails.
	Names []reports.Name
	// SecretValues says whether Names hold the vault's values (SecretValues); when they don't,
	// NoSecretValues says why, and the archive warns that they weren't replaced.
	SecretValues   bool
	NoSecretValues string
	At             time.Time
}

// Text is the report, anonymized, and how many things were replaced. One replacer covers
// the whole report, so the same host reads the same stand-in in the checks and in the log.
func Text(in Input) (string, int) {
	var r reports.Replacer
	return r.Anonymize(text(in), in.Names)
}

// text is the report before it is anonymized.
func text(in Input) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Sandbox Studio diagnostics report\n")
	fmt.Fprintf(&b, "Created %s. Names, hosts, paths, addresses and emails are replaced, the same value by the same stand-in.\n\n",
		in.At.UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintf(&b, "Versions\n  Studio  %s\n  msb     %s\n  System  %s/%s\n", orNone(in.Studio), orNone(in.MSB), in.OS, in.Arch)
	if in.Schema > 0 {
		fmt.Fprintf(&b, "  Schema  %d (this Studio knows %d)\n", in.Schema, in.KnownSchema)
	}
	b.WriteByte('\n')
	c := in.Counts
	fmt.Fprintf(&b, "Counts\n  environments %d · computers %d · chats %d · teammates %d · MCP servers %d\n\n",
		c.Environments, c.Computers, c.Chats, c.Teammates, c.MCPServers)
	if len(in.Computers) > 0 {
		state := "as Studio sees them now"
		if !in.Live {
			state = "as Studio last recorded them; it isn't running"
		}
		fmt.Fprintf(&b, "VMs, %s\n", state)
		for _, vm := range in.Computers {
			kind := vm.Kind
			if kind == "" {
				kind = "computer"
			}
			fmt.Fprintf(&b, "  %-10s %-10s %s · %d CPUs · %s memory · %s of disks\n", kind, orNone(vm.Status), vm.Name, vm.CPUs,
				mib(vm.MemoryMiB), mib(vm.DisksMiB))
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "Host checks: %s\n", DoctorSummary(in.Doctor))
	for _, ch := range in.Doctor.Checks {
		fmt.Fprintf(&b, "  %-4s  %s: %s\n", ch.Status, ch.Name, oneLine(ch.Message))
		if ch.Fix != "" && ch.Status != doctor.OK {
			fmt.Fprintf(&b, "        Fix: %s\n", oneLine(ch.Fix))
		}
	}
	for _, n := range in.Notes {
		fmt.Fprintf(&b, "\nNote: %s\n", oneLine(n))
	}
	log := in.Log
	if len(log) > LogLines {
		log = log[len(log)-LogLines:]
	}
	if !in.Live && len(log) == 0 {
		return b.String()
	}
	fmt.Fprintf(&b, "\nLog: the last %d lines\n", len(log))
	for _, l := range log {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}

func mib(n int) string {
	if n >= 1024 {
		return fmt.Sprintf("%.1f GiB", float64(n)/1024)
	}
	return fmt.Sprintf("%d MiB", n)
}

// DoctorSummary says how the host checks went in a line: "14 checks passed", with the
// warnings and failures named, as "13 checks passed · 1 warning: Disk space".
func DoctorSummary(r doctor.Report) string {
	var ok int
	var warns, fails []string
	for _, c := range r.Checks {
		switch c.Status {
		case doctor.OK:
			ok++
		case doctor.Warn:
			warns = append(warns, c.Name)
		default:
			fails = append(fails, c.Name)
		}
	}
	parts := []string{plural(ok, "check passed", "checks passed")}
	if len(fails) > 0 {
		parts = append(parts, plural(len(fails), "failure", "failures")+": "+strings.Join(fails, ", "))
	}
	if len(warns) > 0 {
		parts = append(parts, plural(len(warns), "warning", "warnings")+": "+strings.Join(warns, ", "))
	}
	return strings.Join(parts, " · ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func orNone(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
