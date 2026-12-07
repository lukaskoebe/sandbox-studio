package mcp

import (
	"os"
	"testing"
)

// TestMain lets the test binary run watch conditions as Studio's does: in a process of
// itself, with JQChildCommand.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == JQChildCommand {
		os.Exit(RunJQChild(os.Stdin, os.Stdout))
	}
	if err := UseOwnJQChild(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
