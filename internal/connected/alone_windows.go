//go:build windows

package connected

import (
	"os/exec"
	"syscall"
)

// alone keeps ssh, a console program, from opening a console window.
func alone(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
}
