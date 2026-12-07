//go:build linux

package mcp

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// limitJQChild puts the condition's process first in the OOM killer's line, and limits its
// address space to what it has mapped at its start plus space: past it, the Go runtime can't
// map more and the process ends ("out of memory") rather than the host's memory filling.
func limitJQChild(space uint64) {
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return
	}
	pages, err := strconv.ParseUint(strings.Fields(string(b) + " 0")[0], 10, 64)
	if err != nil || pages == 0 {
		return
	}
	limit := pages*uint64(os.Getpagesize()) + space
	_ = syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: limit, Max: limit})
}

// jqSelf is the path that runs Studio's own binary: /proc/self/exe, which still does after an
// update replaced the file.
func jqSelf() (string, error) { return "/proc/self/exe", nil }
