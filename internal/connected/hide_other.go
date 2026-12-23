//go:build !windows

package connected

import "os/exec"

func hideWindow(*exec.Cmd) {}
