// Package oomkill finds out whether the host ended a computer's VM because it ran out of
// memory. The killer's own words in the journal are the evidence; without them, or without a
// journal this user may read, nothing is claimed.
package oomkill

import (
	"regexp"
	"strings"
)

// vmComm is the process name of a VM (doctor.VMProcess).
const vmComm = "libkrun VM"

// earlyoomKill is earlyoom's line for a process it ends. Since 1.7 it ends with the process's
// command line:
//
//	sending SIGTERM to process 12 uid 1000 "libkrun VM": oom_score 932, …, cmdline "…/msb machine --name ss-x-g1 --sandbox-id 24"
var earlyoomKill = regexp.MustCompile(`^sending SIG\w+ to process \d+ uid \d+ "([^"]*)"`)

// kernelKill is the kernel's, for the host's memory or a control group's.
var kernelKill = regexp.MustCompile(`(?i)out of memory: Killed process \d+ \((.*?)\)`)

// names reports whether one of the journal's messages says that a killer ended the VM vm. One
// that names no VM, of an older earlyoom or the kernel, counts for any: the caller asks about
// the seconds in which vm went.
func names(messages, vm string) bool {
	for line := range strings.SplitSeq(messages, "\n") {
		if m := earlyoomKill.FindStringSubmatch(line); m != nil && m[1] == vmComm {
			_, cmdline, ok := strings.Cut(line, `, cmdline "`)
			if !ok {
				return true
			}
			f := strings.Fields(strings.TrimRight(cmdline, `"`))
			for i := range f[:max(len(f)-1, 0)] {
				if f[i] == "--name" && f[i+1] == vm {
					return true
				}
			}
		}
		if m := kernelKill.FindStringSubmatch(line); m != nil && m[1] == vmComm {
			return true
		}
	}
	return false
}
