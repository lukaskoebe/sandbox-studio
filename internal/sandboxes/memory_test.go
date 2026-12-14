package sandboxes

import (
	"strings"
	"testing"
)

// A computer that takes the running VMs past 90% of the host's memory starts anyway, and its
// answer says how much they take.
func TestMemoryWarningOnStart(t *testing.T) {
	f := newCheckpointFixture(t)
	f.runtime.guestBoots = true
	running, n, err := f.manager.RunningMemory(f.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	host := uint64(64 << 30)
	f.manager.HostMemory = func() (uint64, error) { return host, nil }

	v, err := f.manager.Create(f.ctx, f.env.ID, CreateRequest{Name: "roomy", MemoryMiB: 4096})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Wait(f.ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if v.MemoryWarning != "" {
		t.Fatalf("64 GB host: %q", v.MemoryWarning)
	}
	after, m, err := f.manager.RunningMemory(f.ctx, "")
	if err != nil || after != running+4096 || m != n+1 {
		t.Fatalf("running memory %d MiB in %d VMs, was %d in %d: %v", after, m, running, n, err)
	}

	host = (after + 4096) << 20 // the next 4 GiB fills it
	v, err = f.manager.Create(f.ctx, f.env.ID, CreateRequest{Name: "tight", MemoryMiB: 4096})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Wait(f.ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Together with the " + plural(m, "computer", "computers") + " already running, tight brings the memory the computers are given to ",
		"more than 90% of this machine's", "Stop computers you don't need"} {
		if !strings.Contains(v.MemoryWarning, want) {
			t.Errorf("no %q in %q", want, v.MemoryWarning)
		}
	}

	if _, err := f.manager.Stop(f.ctx, f.env.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	started, err := f.manager.Start(f.ctx, f.env.ID, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(started.MemoryWarning, "already running, tight brings the memory the computers are given to") {
		t.Errorf("start: %q", started.MemoryWarning)
	}
}
