//go:build !linux && !windows

package mcp

import (
	"os"
	"os/exec"
)

// limitJQChild does nothing here (macOS has no address space limit that holds): the watchdog
// and Studio's deadline bound the process.
func limitJQChild(uint64) {}

// confineJQChild does nothing here.
func confineJQChild(*exec.Cmd) (func(), error) { return func() {}, nil }

// jqSelf is the path of Studio's own binary.
func jqSelf() (string, error) { return os.Executable() }
