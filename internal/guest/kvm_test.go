//go:build linux

package guest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenKVM(t *testing.T) {
	dir := t.TempDir()
	if err := openKVM(filepath.Join(dir, "kvm")); err != nil {
		t.Fatalf("no device: %v", err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := openKVM(file); err == nil {
		t.Fatal("a plain file was taken for the device")
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 {
		t.Fatalf("a plain file was changed to %v", info.Mode())
	}
	// /dev/null is a character device that is 0666 already, so it is left as it is.
	if err := openKVM("/dev/null"); err != nil {
		t.Fatalf("/dev/null: %v", err)
	}
}
