//go:build !windows

package runtime

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestOwnedDiskIDMatchesMicrosandbox(t *testing.T) {
	// The ids msb 0.7.15 and 0.8.3 give these mounts on disk.
	for guest, want := range map[string]string{
		"/workspace":      "workspace_c52ddf65",
		"/var/lib/docker": "var_lib_doc_ce73cd33",
		"/home/agent":     "home_agent_e08c2bf6",
		"/data":           "data_bd47413b",
	} {
		if got := ownedDiskID(guest); got != want {
			t.Errorf("ownedDiskID(%q) = %q, want %q", guest, got, want)
		}
	}
}

const testDiskSize = 1 << 20

// handOverHome makes a microsandbox home with the VMs src and dst, each with a raw disk at
// /workspace and /home/agent whose first bytes name its VM.
func handOverHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("MSB_HOME", home)
	for _, vm := range []string{"src", "dst"} {
		for _, guest := range []string{"/workspace", HomePath} {
			writeRawDisk(t, home, vm, guest, vm+guest, testDiskSize)
		}
	}
	return home
}

func diskFolder(home, vm, guest string) string {
	return filepath.Join(home, "sandboxes", vm, "owned-volumes", ownedDiskID(guest))
}

func writeRawDisk(t *testing.T, home, vm, guest, mark string, size int64) {
	t.Helper()
	dir := diskFolder(home, vm, guest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "disk.raw")
	if err := os.WriteFile(path, []byte(mark), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".disk-owner"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeChain turns vm's disk at guest into a checkpointed chain: disk.raw under a qcow2 head of
// size bytes, listed in msb's journal of the disk.
func writeChain(t *testing.T, home, vm, guest string, size uint64) {
	t.Helper()
	id := ownedDiskID(guest)
	header := make([]byte, 64)
	copy(header, "QFI\xfb")
	binary.BigEndian.PutUint32(header[4:], 3)
	binary.BigEndian.PutUint64(header[24:], size)
	if err := os.WriteFile(filepath.Join(diskFolder(home, vm, guest), "head_1.qcow2"), header, 0o644); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(home, "sandboxes", vm, "owned-disks", id, "disk.json"), map[string]any{
		"schema":    ownedDiskSchema,
		"device_id": id,
		"layers": []map[string]string{
			{"path": "owned-volumes/" + id + "/disk.raw", "format": "raw"},
			{"path": "owned-volumes/" + id + "/head_1.qcow2", "format": "qcow2"},
		},
	})
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// diskMark returns the mark at the start of vm's disk at guest, or "" when there is none.
func diskMark(t *testing.T, home, vm, guest string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(diskFolder(home, vm, guest), "disk.raw"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimRight(string(b[:min(len(b), 64)]), "\x00")
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestHandOverDisksMovesTheDisksAndFinishDropsTheTargetsOwn(t *testing.T) {
	home := handOverHome(t)
	r := &Runtime{}
	paths := []string{"/workspace", HomePath}
	for _, c := range r.CanHandOverDisks("src", "dst", paths) {
		if c.Reason != "" {
			t.Fatalf("%s: %s", c.Path, c.Reason)
		}
	}
	if err := r.HandOverDisks("src", "dst", paths); err != nil {
		t.Fatal(err)
	}
	for _, guest := range paths {
		if got := diskMark(t, home, "dst", guest); got != "src"+guest {
			t.Errorf("dst's disk at %s holds %q, want src's", guest, got)
		}
		if exists(diskFolder(home, "src", guest)) {
			t.Errorf("src still has its disk at %s", guest)
		}
	}
	if err := r.Remove(context.Background(), "dst"); !errors.Is(err, ErrDisksHandedOver) {
		t.Fatalf("Remove(dst) = %v, want ErrDisksHandedOver", err)
	}
	if err := r.HandOverDisks("src", "dst", paths); err == nil {
		t.Fatal("a second hand-over to dst before the first was settled went ahead")
	}

	if err := r.FinishHandOver("dst"); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(home, handOverDir)) {
		t.Error("the finished hand-over left its folder")
	}
	if handedOver("dst") {
		t.Error("dst still counts as holding handed-over disks")
	}
	if got := diskMark(t, home, "dst", "/workspace"); got != "src/workspace" {
		t.Errorf("after the finish dst's workspace holds %q", got)
	}
	// Settled again, a finish and an undo do nothing.
	if err := r.FinishHandOver("dst"); err != nil {
		t.Fatal(err)
	}
	if err := r.UndoHandOver("dst"); err != nil {
		t.Fatal(err)
	}
	if got := diskMark(t, home, "dst", "/workspace"); got != "src/workspace" {
		t.Errorf("an undo after the finish changed dst's workspace to %q", got)
	}
}

func TestUndoHandOverPutsBackEveryDisk(t *testing.T) {
	home := handOverHome(t)
	writeChain(t, home, "src", "/workspace", testDiskSize)
	r := &Runtime{}
	paths := []string{"/workspace", HomePath}
	if err := r.HandOverDisks("src", "dst", paths); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(home, "sandboxes", "dst", "owned-disks", ownedDiskID("/workspace"), "disk.json")
	if !exists(journal) {
		t.Fatal("msb's journal of the chain didn't go with the disk")
	}
	if err := r.UndoHandOver("dst"); err != nil {
		t.Fatal(err)
	}
	for _, vm := range []string{"src", "dst"} {
		for _, guest := range paths {
			if got := diskMark(t, home, vm, guest); got != vm+guest {
				t.Errorf("after the undo %s's disk at %s holds %q", vm, guest, got)
			}
		}
	}
	if exists(journal) {
		t.Error("the undo left src's journal of its chain in dst")
	}
	if !exists(filepath.Join(home, "sandboxes", "src", "owned-disks", ownedDiskID("/workspace"), "disk.json")) {
		t.Error("the undo didn't put src's journal of its chain back")
	}
	if exists(filepath.Join(home, handOverDir)) {
		t.Error("the undo left the hand-over's folder")
	}
}

func TestUndoHandOverFinishesAnUndoCutShort(t *testing.T) {
	home := handOverHome(t)
	r := &Runtime{}
	if err := r.HandOverDisks("src", "dst", []string{"/workspace", HomePath}); err != nil {
		t.Fatal(err)
	}
	// An undo that put back only the home's src disk before Studio stopped.
	rec, err := readJournal(home, "dst")
	if err != nil || rec == nil {
		t.Fatalf("journal: %v %v", rec, err)
	}
	last := rec.Steps[len(rec.Steps)-1]
	if err := os.Rename(filepath.Join(home, last.To), filepath.Join(home, last.From)); err != nil {
		t.Fatal(err)
	}
	if err := r.UndoHandOver("dst"); err != nil {
		t.Fatal(err)
	}
	for _, vm := range []string{"src", "dst"} {
		for _, guest := range []string{"/workspace", HomePath} {
			if got := diskMark(t, home, vm, guest); got != vm+guest {
				t.Errorf("%s's disk at %s holds %q", vm, guest, got)
			}
		}
	}
}

func TestHandOverDisksThatFailsHalfwayPutsBackWhatItMoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root renames out of a read-only folder")
	}
	home := handOverHome(t)
	// src's disks can't leave their folder, once dst's workspace went aside.
	homeVolumes := filepath.Join(home, "sandboxes", "src", "owned-volumes")
	if err := os.Chmod(homeVolumes, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(homeVolumes, 0o755) })
	r := &Runtime{}
	if err := r.HandOverDisks("src", "dst", []string{"/workspace", HomePath}); err == nil {
		t.Fatal("the hand-over went ahead")
	}
	for _, vm := range []string{"src", "dst"} {
		for _, guest := range []string{"/workspace", HomePath} {
			if got := diskMark(t, home, vm, guest); got != vm+guest {
				t.Errorf("%s's disk at %s holds %q", vm, guest, got)
			}
		}
	}
	if handedOver("dst") || exists(filepath.Join(home, handOverDir)) {
		t.Error("the failed hand-over left its journal")
	}
}

func TestCanHandOverDisksRefusesWhatMsbWouldNotStart(t *testing.T) {
	r := &Runtime{}
	id := ownedDiskID("/workspace")
	for name, tc := range map[string]struct {
		setup func(t *testing.T, home string)
		want  string
	}{
		"other size": {func(t *testing.T, home string) {
			writeRawDisk(t, home, "dst", "/workspace", "dst", 2*testDiskSize)
		}, "1 MiB and the new VM's disk 2 MiB"},
		"layers without a journal": {func(t *testing.T, home string) {
			if err := os.WriteFile(filepath.Join(diskFolder(home, "src", "/workspace"), "head_1.qcow2"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "no journal"},
		"journal of another version": {func(t *testing.T, home string) {
			writeChain(t, home, "src", "/workspace", testDiskSize)
			writeJSON(t, filepath.Join(home, "sandboxes", "src", "owned-disks", id, "disk.json"), map[string]any{
				"schema": "microsandbox.runtime-owned-disk/2", "device_id": id,
				"layers": []map[string]string{{"path": "owned-volumes/" + id + "/disk.raw", "format": "raw"}},
			})
		}, "doesn't know"},
		"layer outside the disk's folder": {func(t *testing.T, home string) {
			writeJSON(t, filepath.Join(home, "sandboxes", "src", "owned-disks", id, "disk.json"), map[string]any{
				"schema": ownedDiskSchema, "device_id": id,
				"layers": []map[string]string{{"path": "../dst/owned-volumes/" + id + "/disk.raw", "format": "raw"}},
			})
		}, "outside the disk's folder"},
		"layer through a symlink": {func(t *testing.T, home string) {
			if err := os.Symlink(filepath.Join(diskFolder(home, "dst", "/workspace"), "disk.raw"), filepath.Join(diskFolder(home, "src", "/workspace"), "other.raw")); err != nil {
				t.Fatal(err)
			}
			writeJSON(t, filepath.Join(home, "sandboxes", "src", "owned-disks", id, "disk.json"), map[string]any{
				"schema": ownedDiskSchema, "device_id": id,
				"layers": []map[string]string{{"path": "owned-volumes/" + id + "/other.raw", "format": "raw"}},
			})
		}, "symlink"},
		"chain of another size": {func(t *testing.T, home string) {
			writeChain(t, home, "src", "/workspace", 2*testDiskSize)
		}, "differ in size"},
		"no disk": {func(t *testing.T, home string) {
			os.RemoveAll(diskFolder(home, "src", "/workspace"))
		}, "no such file"},
	} {
		t.Run(name, func(t *testing.T) {
			home := handOverHome(t)
			tc.setup(t, home)
			checks := r.CanHandOverDisks("src", "dst", []string{"/workspace", HomePath})
			if !strings.Contains(checks[0].Reason, tc.want) {
				t.Errorf("workspace: %q, want it to say %q", checks[0].Reason, tc.want)
			}
			if checks[1].Reason != "" {
				t.Errorf("the home, which is fine: %q", checks[1].Reason)
			}
			if err := r.HandOverDisks("src", "dst", []string{"/workspace"}); err == nil {
				t.Error("HandOverDisks went ahead")
			}
		})
	}
}

func TestHandOverDisksWaitsForNoVM(t *testing.T) {
	home := handOverHome(t)
	// A running VM holds its disk's lock.
	f, err := os.Open(filepath.Join(diskFolder(home, "dst", HomePath), ".disk-owner"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	defer func(d time.Duration) { diskWait = d }(diskWait)
	diskWait = 300 * time.Millisecond
	r := &Runtime{}
	err = r.HandOverDisks("src", "dst", []string{"/workspace", HomePath})
	if !errors.Is(err, errDiskInUse) {
		t.Fatalf("HandOverDisks = %v, want a refusal", err)
	}
	if got := diskMark(t, home, "dst", "/workspace"); got != "dst/workspace" {
		t.Errorf("dst's workspace holds %q", got)
	}
}
