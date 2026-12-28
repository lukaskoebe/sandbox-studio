//go:build linux

package guest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

func TestPortNamesFile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, agentproto.PortNamesFile)
	if got := portNames(home).Of(3000); got != "" {
		t.Errorf("no file: %q", got)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const names = `{"names":{"3000":"Shop"}}`
	if err := os.WriteFile(path, []byte(names), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := portNames(home).Of(3000); got != "Shop" {
		t.Errorf("named: %q", got)
	}
	// Another file of the computer isn't read through a link.
	other := filepath.Join(home, "other.json")
	if err := os.Rename(path, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	if got := portNames(home).Of(3000); got != "" {
		t.Errorf("through a link: %q", got)
	}
}
