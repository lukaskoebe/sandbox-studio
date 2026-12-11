//go:build windows

package mcp

// limitJQChild does nothing in the child here: Studio puts it in a job object with a memory
// limit (childproc.Contain).
func limitJQChild(uint64) {}
