//go:build !windows

package agentbin

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The guest runs the agent as a user that doesn't own it, so its mode holds whatever umask Studio
// has, and a start repairs what an earlier one left, though the content is the same.
func TestInstallModesHoldUnderAnyUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	dst := filepath.Join(t.TempDir(), "bin", "studio-agent")
	check := func(when string) {
		t.Helper()
		for _, path := range []string{filepath.Dir(dst), dst} {
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o755 {
				t.Errorf("%s: %s has mode %v", when, filepath.Base(path), fi.Mode())
			}
		}
	}
	if err := install(dst, []byte("agent")); err != nil {
		t.Fatal(err)
	}
	check("installed")
	for _, path := range []string{dst, filepath.Dir(dst)} {
		if err := os.Chmod(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := install(dst, []byte("agent")); err != nil {
		t.Fatal(err)
	}
	check("installed again")
}
