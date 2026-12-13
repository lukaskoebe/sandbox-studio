package doctor

import (
	"fmt"
	"regexp"
	"strings"
)

// Out-of-memory killers. A host short of memory may run one in user space, earlyoom or
// systemd-oomd, which ends a process before the kernel has to. A computer's VM is among the
// largest processes on the host, so it is the one that goes, with every chat, job and server in
// it, unless the killer is told to spare it. Studio sees that as a computer that stopped
// unexpectedly (internal/sandboxes); this check says why before it happens. It changes nothing.

// VMProcess is the process name of a computer's VM, as /proc/<pid>/comm and earlyoom's
// patterns see it: msb names the process that runs a libkrun VM so.
const VMProcess = "libkrun VM"

// OOMKiller is an out-of-memory killer running on the host.
type OOMKiller struct {
	Name string   // earlyoom or systemd-oomd
	Args []string // its arguments, after the program
}

// MemInfo is what /proc/meminfo says of memory and swap, in bytes.
type MemInfo struct {
	Total, Available, SwapTotal, SwapFree uint64
}

// swapPressure is the share of swap in use from which the check warns: memory is short
// enough that a killer is close to acting.
const swapPressure = 0.5

func checkOOM(p Probes) Check {
	c := Check{ID: "oom", Name: "Out-of-memory killer"}
	killers, err := p.OOMKillers()
	if err != nil {
		return c.with(Warn, "The host's out-of-memory killers are unknown: "+err.Error(), "")
	}
	var msgs, fixes []string
	status := OK
	for _, k := range killers {
		switch k.Name {
		case "earlyoom":
			msg, fix := earlyoomVerdict(k.Args)
			msgs = append(msgs, msg)
			if fix != "" {
				status, fixes = Warn, append(fixes, fix)
			}
		case "systemd-oomd":
			msgs = append(msgs, "systemd-oomd runs: under long memory pressure it ends a whole group of processes, which can be Studio and its computers. `journalctl -u systemd-oomd` lists what it ended.")
		}
	}
	if len(killers) == 0 {
		msgs = append(msgs, "No out-of-memory killer runs in user space.")
	}
	if p.MemInfo != nil {
		if m, err := p.MemInfo(); err == nil && m.SwapTotal > 0 {
			used := float64(m.SwapTotal-min(m.SwapFree, m.SwapTotal)) / float64(m.SwapTotal)
			if used >= swapPressure {
				status = Warn
				msgs = append(msgs, fmt.Sprintf("Memory has run short: %.0f%% of %s of swap is in use (%s of memory is available now).", used*100, gib(m.SwapTotal), gib(m.Available)))
				fixes = append(fixes, "Run fewer computers at once, give them less memory in their settings, or close other programs.")
			}
		}
	}
	return c.with(status, strings.Join(msgs, " "), strings.Join(fixes, " "))
}

// earlyoomVerdict says whether earlyoom, run with args, spares the computers' VMs, and how to
// make it, by its --avoid and --prefer patterns, which it matches against process names.
func earlyoomVerdict(args []string) (msg, fix string) {
	avoid, prefer := flagValue(args, "--avoid"), flagValue(args, "--prefer")
	if prefer != "" && matches(prefer, VMProcess) {
		return fmt.Sprintf("earlyoom runs and prefers to end the computers' VMs (%q processes): its --prefer pattern %q names them.", VMProcess, prefer),
			"Take them out of earlyoom's --prefer pattern and add them to --avoid: --avoid '" + withVMs(avoid) + "'" + earlyoomWhere
	}
	if avoid != "" && matches(avoid, VMProcess) {
		return "earlyoom runs and spares the computers' VMs: its --avoid pattern names them.", ""
	}
	why := "has no --avoid pattern"
	if avoid != "" {
		why = fmt.Sprintf("its --avoid pattern %q doesn't name them", avoid)
	}
	return fmt.Sprintf("earlyoom runs and would end a computer first when memory runs low: its VMs (%q processes) are the largest processes, and %s.", VMProcess, why),
		"Add the VMs to earlyoom's --avoid pattern: --avoid '" + withVMs(avoid) + "'" + earlyoomWhere +
			" A lower oom_score_adj for the VMs spares them too."
}

// earlyoomWhere says where earlyoom's arguments are set, and how they take effect.
const earlyoomWhere = " (EARLYOOM_ARGS in /etc/default/earlyoom on Debian and Ubuntu), then `sudo systemctl restart earlyoom`."

// flagValue is the value of a flag in args, given as "--flag value" or "--flag=value"; the
// last one counts, as earlyoom's does.
func flagValue(args []string, flag string) string {
	v := ""
	for i, a := range args {
		switch {
		case a == flag && i+1 < len(args):
			v = args[i+1]
		case strings.HasPrefix(a, flag+"="):
			v = strings.TrimPrefix(a, flag+"=")
		}
	}
	return v
}

// matches reports whether the pattern, an extended regular expression as earlyoom takes,
// matches name. One that Go can't read doesn't.
func matches(pattern, name string) bool {
	re, err := regexp.Compile(pattern)
	return err == nil && re.MatchString(name)
}

// withVMs is the avoid pattern with the VMs' process name added: inside the usual
// ^(a|b)$ group, or as an alternative of its own.
func withVMs(avoid string) string {
	switch {
	case avoid == "":
		return "^(" + VMProcess + ")$"
	case strings.HasPrefix(avoid, "^(") && strings.HasSuffix(avoid, ")$") && strings.Count(avoid, "(") == 1:
		return strings.TrimSuffix(avoid, ")$") + "|" + VMProcess + ")$"
	}
	return "(" + avoid + ")|^" + VMProcess + "$"
}
