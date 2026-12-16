//go:build linux

package guest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Old copies go, and the oldest when the disk's share is full.
func TestPruneMCPFiles(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	put := func(name string, age time.Duration, size int64) {
		t.Helper()
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, name, "report.pdf")
		if err := os.WriteFile(file, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(file, size); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-age)
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	there := func() string {
		t.Helper()
		list, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var s string
		for _, e := range list {
			s += e.Name()
		}
		return s
	}
	put("a", 8*24*time.Hour, 1)
	put("b", 3*time.Hour, agentproto.MaxMCPFiles/2)
	put("c", 2*time.Hour, agentproto.MaxMCPFiles/4)
	if err := pruneMCPFiles(dir, now); err != nil || there() != "bc" {
		t.Fatalf("left %q, %v", there(), err)
	}
	put("d", time.Hour, agentproto.MaxMCPFiles/4)
	if err := pruneMCPFiles(dir, now); err != nil || there() != "cd" {
		t.Fatalf("left %q, %v", there(), err)
	}
}
