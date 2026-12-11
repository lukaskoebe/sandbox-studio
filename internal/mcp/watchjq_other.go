//go:build !linux && !windows

package mcp

// limitJQChild does nothing here (macOS has no address space limit that holds): the watchdog
// and Studio's deadline bound the process.
func limitJQChild(uint64) {}
