//go:build !windows

package connected

import (
	"os/exec"
	"syscall"
)

// alone starts ssh in a session of its own: it has no terminal to ask on, and what it started
// itself, a jump host's ssh, ends with it.
func alone(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}
