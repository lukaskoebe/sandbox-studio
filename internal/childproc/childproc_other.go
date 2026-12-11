//go:build !linux && !windows

package childproc

import (
	"os"
	"os/exec"
)

// Self is the path of Studio's own binary.
func Self() (string, error) { return os.Executable() }

// Tie does nothing here: macOS has no Pdeathsig. A child ends when its stdin closes.
func Tie(*exec.Cmd) {}

// Contain does nothing here.
func Contain(*exec.Cmd, uint64) (func(), error) { return func() {}, nil }
