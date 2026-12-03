package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLostDisksFindsMsbsDirectoryOrWhatARepairKeptAside(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MSB_HOME", home)
	if _, err := LostDisks("ss-a-g2"); !errors.Is(err, ErrNoDisks) {
		t.Fatalf("no directory: %v, want ErrNoDisks", err)
	}
	// A directory without owned disks is a leftover, not the VM's disks.
	dir := filepath.Join(home, "sandboxes", "ss-a-g2")
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LostDisks("ss-a-g2"); !errors.Is(err, ErrNoDisks) {
		t.Fatalf("a leftover: %v, want ErrNoDisks", err)
	}
	// What an interrupted repair kept aside, the newest first.
	for _, at := range []string{"20261113T100000Z", "20261114T100000Z"} {
		if err := os.MkdirAll(filepath.Join(home, adoptDir, "ss-a-g2."+at, "disks", "owned-volumes"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, adoptDir, "ss-a-g20.20261115T100000Z", "disks", "owned-volumes"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := LostDisks("ss-a-g2")
	if want := filepath.Join(home, adoptDir, "ss-a-g2.20261114T100000Z", "disks"); err != nil || got != want {
		t.Fatalf("kept aside: %q, %v; want %q", got, err, want)
	}
	// msb's own directory wins.
	if err := os.MkdirAll(filepath.Join(dir, "owned-volumes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := LostDisks("ss-a-g2"); err != nil || got != dir {
		t.Fatalf("msb's directory: %q, %v; want %q", got, err, dir)
	}
}

// vmDisks makes dir a VM's directory whose workspace disk holds data.
func vmDisks(t *testing.T, dir, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "owned-volumes", "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "owned-volumes", "workspace", "disk.raw"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func diskData(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "owned-volumes", "workspace", "disk.raw"))
	return string(b)
}

// A repair cut short, at each point AdoptDisks can stop at once msb may have made the new
// record, is settled with the VM's own disks in msb's directory and nothing left aside.
func TestSettleAdoptionPutsTheDisksBackWhereverTheRepairStopped(t *testing.T) {
	const name = "ss-a-g2"
	for _, tc := range []struct {
		name                 string
		record, fresh, moved bool // msb's record around empty disks; its directory moved aside; the disks swapped in
		removes              int
	}{
		{name: "before msb made the record", removes: 1},
		{name: "with the new record", record: true, removes: 1},
		{name: "with the new VM's directory aside", fresh: true},
		{name: "after the swap", fresh: true, moved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, "sandboxes", name)
			aside := filepath.Join(home, adoptDir, name+".20261203T100000Z")
			for _, d := range []string{aside, filepath.Dir(dir)} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.moved {
				vmDisks(t, dir, "data")
			} else {
				vmDisks(t, filepath.Join(aside, "disks"), "data")
			}
			if tc.record {
				vmDisks(t, dir, "")
			}
			if tc.fresh {
				vmDisks(t, filepath.Join(aside, "new"), "")
			}
			if err := writeAdoptMarker(aside); err != nil {
				t.Fatal(err)
			}
			removes := 0
			removeRecord := func() error {
				removes++
				return os.RemoveAll(dir) // as msb does
			}
			if err := settleAdoptions(home, name, removeRecord); err != nil {
				t.Fatal(err)
			}
			if got := diskData(dir); got != "data" || removes != tc.removes {
				t.Fatalf("msb's directory holds %q after %d removals; want the disks after %d", got, removes, tc.removes)
			}
			if _, err := os.Lstat(filepath.Join(home, adoptDir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s is left: %v", adoptDir, err)
			}
			// Settled, nothing is pending.
			if found, err := pendingAdoptions(home, name); err != nil || len(found) != 0 {
				t.Fatalf("pending after settling: %v, %v", found, err)
			}
		})
	}
}

// The disks of a lost VM go with its sandbox: msb's directory and what repairs kept aside,
// and nothing of another VM's.
func TestRemoveLostDisksRemovesOnlyThatVMsDisks(t *testing.T) {
	const name = "ss-a-g2"
	home := t.TempDir()
	dir := filepath.Join(home, "sandboxes", name)
	vmDisks(t, dir, "data")
	vmDisks(t, filepath.Join(home, adoptDir, name+".20261203T100000Z", "disks"), "older")
	others := []string{filepath.Join(home, "sandboxes", "ss-a-g20"), filepath.Join(home, adoptDir, "ss-a-g20.20261203T100000Z", "disks")}
	for _, d := range others {
		vmDisks(t, d, "other")
	}
	// Not while disks handed over to it or a repair of it are unsettled.
	if err := os.MkdirAll(filepath.Dir(journalPath(home, name)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath(home, name), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeLostDisks(home, name); !errors.Is(err, ErrDisksHandedOver) {
		t.Fatalf("with a hand-over: %v, want ErrDisksHandedOver", err)
	}
	if err := os.RemoveAll(filepath.Join(home, handOverDir)); err != nil {
		t.Fatal(err)
	}
	if err := writeAdoptMarker(filepath.Join(home, adoptDir, name+".20261203T100000Z")); err != nil {
		t.Fatal(err)
	}
	if err := removeLostDisks(home, name); err == nil {
		t.Fatal("removed the disks of a pending repair")
	}
	if diskData(dir) != "data" {
		t.Fatal("refusing, it removed the disks")
	}
	if err := os.Remove(filepath.Join(home, adoptDir, name+".20261203T100000Z", adoptMarker)); err != nil {
		t.Fatal(err)
	}

	if err := removeLostDisks(home, name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("msb's directory is left: %v", err)
	}
	if found, _ := filepath.Glob(filepath.Join(home, adoptDir, name+".*")); len(found) != 0 {
		t.Fatalf("kept aside: %v", found)
	}
	for _, d := range others {
		if diskData(d) != "other" {
			t.Fatalf("another VM's disks in %s went too", d)
		}
	}
	if err := removeLostDisks(home, "../sandboxes"); err == nil {
		t.Fatal("took a path for a VM's name")
	}
}

func TestSettleAdoptionLeavesTheDisksAsideWhileItCant(t *testing.T) {
	const name = "ss-a-g2"
	home := t.TempDir()
	dir := filepath.Join(home, "sandboxes", name)
	aside := filepath.Join(home, adoptDir, name+".20261203T100000Z")
	vmDisks(t, filepath.Join(aside, "disks"), "data")
	vmDisks(t, dir, "")
	if err := writeAdoptMarker(aside); err != nil {
		t.Fatal(err)
	}
	// msb refuses to remove the new record.
	if err := settleAdoptions(home, name, func() error { return errors.New("catalog busy") }); err == nil {
		t.Fatal("settled although msb kept its record")
	}
	// msb says it removed it but keeps its directory with disks.
	if err := settleAdoptions(home, name, func() error { return nil }); err == nil {
		t.Fatal("settled over the new record's directory")
	}
	if diskData(filepath.Join(aside, "disks")) != "data" || diskData(dir) != "" {
		t.Fatal("the disks moved")
	}
	if found, err := pendingAdoptions(home, name); err != nil || len(found) != 1 {
		t.Fatalf("pending %v, %v; want the repair still pending", found, err)
	}
	// A repair without the marker, left by an older Studio, isn't touched: LostDisks finds it.
	if err := os.Remove(filepath.Join(aside, adoptMarker)); err != nil {
		t.Fatal(err)
	}
	if err := settleAdoptions(home, name, func() error { t.Fatal("removed a record"); return nil }); err != nil {
		t.Fatal(err)
	}
}
