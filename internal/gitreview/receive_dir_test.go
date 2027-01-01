package gitreview

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/storage/memory"
)

// A new Studio's staging folder isn't there before its first push: reading a pack makes it.
func TestIngestPackMakesItsFolder(t *testing.T) {
	s := &Service{Dir: filepath.Join(t.TempDir(), "git-staging")}
	if err := s.ingestPack(memory.NewStorage(), strings.NewReader("no pack")); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a malformed pack in a new Studio: %v", err)
	}
	if left, err := os.ReadDir(s.Dir); err != nil || len(left) != 0 {
		t.Fatalf("the folder after it: %v %v", left, err)
	}
}
