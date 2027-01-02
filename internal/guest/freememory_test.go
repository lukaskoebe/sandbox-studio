//go:build linux

package guest

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeKernel is a root with the kernel files freeing memory uses.
func fakeKernel(t *testing.T, order string) (root string, read func(string) string) {
	t.Helper()
	root = t.TempDir()
	files := map[string]string{
		memInfoFile:    "MemTotal: 4000 kB\nBuffers:  100 kB\nCached:  900 kB\nShmem:  50 kB\nSReclaimable:  30 kB\n",
		dropCachesFile: "0\n",
	}
	if order != "" {
		files[reportOrderFile] = order + "\n"
	}
	for name, text := range files {
		p := filepath.Join(root, name)
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, []byte(text), 0o644))
	}
	return root, func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, name))
		must(t, err)
		return strings.TrimSpace(string(b))
	}
}

func TestFreeingMemoryDropsTheCacheAndReportsSmallBlocksForAWhile(t *testing.T) {
	root, read := fakeKernel(t, "9")
	var f memoryFreer
	got, err := f.free(root, time.Hour, slog.New(slog.DiscardHandler))
	must(t, err)
	if want := uint64(980 << 10); got.Before != want || got.After != want {
		t.Errorf("freed = %+v, want %d before and after", got, want)
	}
	if got := read(dropCachesFile); got != "3" {
		t.Errorf("drop_caches = %q", got)
	}
	if got := read(reportOrderFile); got != "0" {
		t.Errorf("order while freeing = %q", got)
	}
	// A second time meanwhile keeps the kernel's own order in mind, not the 0.
	_, err = f.free(root, time.Millisecond, slog.New(slog.DiscardHandler))
	must(t, err)
	for end := time.Now().Add(5 * time.Second); read(reportOrderFile) != "9"; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("order after = %q, want 9", read(reportOrderFile))
		}
	}
}

func TestFreeingMemoryWithoutTheReportingSetting(t *testing.T) {
	root, read := fakeKernel(t, "")
	var f memoryFreer
	_, err := f.free(root, time.Hour, slog.New(slog.DiscardHandler))
	must(t, err)
	if got := read(dropCachesFile); got != "3" {
		t.Errorf("drop_caches = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, reportOrderFile)); !os.IsNotExist(err) {
		t.Errorf("the setting was created: %v", err)
	}
}
