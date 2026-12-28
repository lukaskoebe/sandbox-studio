package oomkill

import "testing"

func TestNames(t *testing.T) {
	const vm = "ss-abc-g1"
	early := func(comm, args string) string {
		return `sending SIGTERM to process 12 uid 1000 "` + comm + `": oom_score 932, oom_score_adj 200, VmRSS 3430 MiB` + args
	}
	for name, tc := range map[string]struct {
		messages string
		want     bool
	}{
		"earlyoom, this VM": {"low memory! at or below SIGTERM limits: mem 10.00%, swap 10.00%\n" +
			early("libkrun VM", `, cmdline "/home/u/.microsandbox/bin/msb machine --name ss-abc-g1 --sandbox-id 24 --vcpus 2"`), true},
		"earlyoom, the name last": {early("libkrun VM", `, cmdline "msb machine --name ss-abc-g1"`), true},
		"earlyoom, another VM":    {early("libkrun VM", `, cmdline "msb machine --name ss-abc-g10 --sandbox-id 24"`), false},
		"earlyoom, no name":       {early("libkrun VM", `, cmdline "msb machine --name"`), false},
		"an older earlyoom":       {early("libkrun VM", ""), true},
		"earlyoom, not a VM":      {early("chrome", `, cmdline "chrome --name ss-abc-g1 x"`), false},
		"the kernel":              {"Out of memory: Killed process 12 (libkrun VM) total-vm:9000000kB, anon-rss:4000000kB", true},
		"a control group":         {"Memory cgroup out of memory: Killed process 12 (libkrun VM) total-vm:1kB", true},
		"the kernel, not a VM":    {"Out of memory: Killed process 12 (chrome) total-vm:1kB", false},
		"nothing":                 {"", false},
	} {
		if got := names(tc.messages, vm); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
