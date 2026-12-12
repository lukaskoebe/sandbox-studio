package studiorepo

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
)

// Listing a repository on disk leaves no file open: on Windows an open object file keeps a
// deleted teammate's repository from being removed. go-git's EncodedObjectSize leaves a loose
// object's file to the garbage collector, which is held off here.
func TestListClosesObjectFiles(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("counts open files in /proc")
	}
	dir := filepath.Join(t.TempDir(), "iris.git")
	repo, err := Init(dir, "Iris", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(Branch), true)
	if err != nil {
		t.Fatal(err)
	}
	c, err := repo.CommitObject(ref.Hash())
	if err != nil {
		t.Fatal(err)
	}
	open := func() int {
		fds, _ := os.ReadDir("/proc/self/fd")
		return len(fds)
	}
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	before := open()
	files, _, err := List(repo.Storer, c)
	if err != nil || len(files) == 0 {
		t.Fatalf("list: %d files, %v", len(files), err)
	}
	if files[0].Size == 0 {
		t.Errorf("no size: %+v", files[0])
	}
	if after := open(); after > before {
		t.Errorf("%d files left open by a listing", after-before)
	}
}
