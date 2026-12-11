//go:build linux

package childproc

import (
	"os/exec"
	"syscall"
)

// Self is the path that runs Studio's own binary: /proc/self/exe, which still does after an
// update replaced the file.
func Self() (string, error) { return "/proc/self/exe", nil }

// Tie has the kernel end the child with SIGKILL when the thread that starts it ends, which in
// Go is the process (only a goroutine that locked its thread and returned ends a thread).
// Call it before Start.
func Tie(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}

// Contain does nothing here: Tie did, and a child limits its own memory (setrlimit).
func Contain(*exec.Cmd, uint64) (func(), error) { return func() {}, nil }
