//go:build linux

package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A codex typed in a terminal runs without its own sandbox, unless the user chose one.
func TestCodexByHand(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "codex")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nfor a in \"$@\"; do printf '[%s]' \"$a\"; done\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	const open = "[--dangerously-bypass-approvals-and-sandbox]"
	for call, want := range map[string]string{
		`codex`:                                 open,
		`codex resume --last "a b"`:             open + "[resume][--last][a b]",
		`codex --sandbox read-only`:             "[--sandbox][read-only]",
		`codex -s read-only hi`:                 "[-s][read-only][hi]",
		`codex resume x -a on-request`:          "[resume][x][-a][on-request]",
		`codex -c 'sandbox_mode="read-only"'`:   `[-c][sandbox_mode="read-only"]`,
		`codex --dangerously-bypass-hook-trust`: "[--dangerously-bypass-hook-trust]",
	} {
		for _, shell := range []string{"bash", "sh"} {
			cmd := exec.Command(shell, "-c", codexByHand+call)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			out, err := cmd.Output()
			if cmd.ProcessState.ExitCode() != 3 || strings.TrimSpace(string(out)) != want {
				t.Errorf("%s: %s: %q, %v, want %q", shell, call, out, err, want)
			}
		}
	}
}
