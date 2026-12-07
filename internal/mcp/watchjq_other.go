//go:build !linux

package mcp

import "os"

// limitJQChild does nothing here: the watchdog and Studio's deadline bound the process.
func limitJQChild(uint64) {}

// jqSelf is the path of Studio's own binary.
func jqSelf() (string, error) { return os.Executable() }
