//go:build linux

package guest

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// cachedPages is how many pages of the file at p are in the page cache.
func cachedPages(t *testing.T, p string) uint64 {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var st unix.Cachestat_t
	if err := unix.Cachestat(uint(f.Fd()), &unix.CachestatRange{}, &st, 0); err != nil {
		t.Skipf("cachestat: %v", err)
	}
	return st.Cache
}

// evict writes the file at p to the disk and drops it from the cache.
func evict(t *testing.T, p string) {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	must(t, f.Sync())
	must(t, unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED))
}

func TestCopiesLeaveTheirFilesOutOfTheCache(t *testing.T) {
	src := t.TempDir()
	var fs unix.Statfs_t
	must(t, unix.Statfs(src, &fs))
	if fs.Type == unix.TMPFS_MAGIC {
		t.Skip("a tmpfs keeps its files in the cache; set TMPDIR to a disk's directory")
	}
	if fs.Type == unix.OVERLAYFS_SUPER_MAGIC {
		t.Skip("cachestat sees no pages through an overlay; set TMPDIR to a disk's directory")
	}
	// A file of a few chunks, and more small files than are dropped at once.
	files := map[string]int{"big": 3*cacheChunk + 12345, "hot": 1 << 20}
	for i := range maxPending + 20 {
		files[fmt.Sprintf("small/%03d", i)] = 8 << 10
	}
	must(t, os.Mkdir(filepath.Join(src, "small"), 0o755))
	for name, size := range files {
		p := filepath.Join(src, name)
		must(t, os.WriteFile(p, bytes.Repeat([]byte{byte(len(name))}, size), 0o644))
		evict(t, p)
		if cachedPages(t, p) != 0 {
			t.Skip("this file system keeps files in the cache")
		}
	}
	// A file the sandbox has read keeps its pages.
	if _, err := os.ReadFile(filepath.Join(src, "hot")); err != nil {
		t.Fatal(err)
	}

	// FADV_DONTNEED is advice: a page the kernel holds just then stays, as two of a small
	// file's did once on a CI runner. A stray small file or two is that; more is a copy that
	// skipped its drop.
	const strays = 2
	var archive bytes.Buffer
	must(t, ExportWorkspaceAs(src, &archive, &bytes.Buffer{}, Zstd))
	var kept []string
	for name := range files {
		n := cachedPages(t, filepath.Join(src, name))
		switch {
		case name == "hot" && n == 0:
			t.Errorf("export: hot was dropped from the cache")
		case name != "hot" && n > 0 && strings.HasPrefix(name, "small/"):
			kept = append(kept, fmt.Sprintf("%s has %d", name, n))
		case name != "hot" && n > 0:
			t.Errorf("export: %s has %d pages in the cache", name, n)
		}
	}
	if len(kept) > strays {
		t.Errorf("export: %d small files have pages in the cache: %v", len(kept), kept)
	}

	dst := t.TempDir()
	must(t, ImportWorkspace(dst, &archive, nil))
	kept = nil
	for name, size := range files {
		p := filepath.Join(dst, name)
		if st, err := os.Stat(p); err != nil || st.Size() != int64(size) {
			t.Fatalf("import: %s: %v, %v", name, st, err)
		}
		n := cachedPages(t, p)
		switch {
		case n > 0 && strings.HasPrefix(name, "small/"):
			kept = append(kept, fmt.Sprintf("%s has %d", name, n))
		case n > 0:
			t.Errorf("import: %s has %d pages in the cache", name, n)
		}
	}
	if len(kept) > strays {
		t.Errorf("import: %d small files have pages in the cache: %v", len(kept), kept)
	}
}

// A sparse file an export reads as zeros takes no more on the disk it is imported to, whether its
// hole is in the middle or at the end.
func TestImportKeepsHoles(t *testing.T) {
	src := t.TempDir()
	const size = 64 << 20
	for name, at := range map[string]int64{"middle": size, "end": 0} {
		f, err := os.Create(filepath.Join(src, name))
		must(t, err)
		_, err = f.WriteAt([]byte("start"), at)
		must(t, err)
		must(t, f.Truncate(size+5))
		must(t, f.Close())
	}
	must(t, os.WriteFile(filepath.Join(src, "zeros"), make([]byte, 100), 0o644))
	var archive bytes.Buffer
	must(t, ExportWorkspaceAs(src, &archive, &bytes.Buffer{}, Zstd))

	dst := t.TempDir()
	must(t, ImportWorkspace(dst, &archive, nil))
	for name, at := range map[string]int64{"middle": size, "end": 0} {
		p := filepath.Join(dst, name)
		st, err := os.Stat(p)
		must(t, err)
		if st.Size() != size+5 {
			t.Errorf("%s: size %d", name, st.Size())
		}
		if taken := st.Sys().(*syscall.Stat_t).Blocks * 512; taken > 1<<20 {
			t.Errorf("%s takes %d bytes", name, taken)
		}
		f, err := os.Open(p)
		must(t, err)
		head := make([]byte, 5)
		_, err = f.ReadAt(head, at)
		must(t, err)
		must(t, f.Close())
		if string(head) != "start" {
			t.Errorf("%s: %q at %d", name, head, at)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dst, "zeros")); err != nil || !bytes.Equal(b, make([]byte, 100)) {
		t.Errorf("zeros: %d bytes, %v", len(b), err)
	}
}
