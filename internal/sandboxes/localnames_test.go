package sandboxes

import (
	"context"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestLocalName(t *testing.T) {
	for host, want := range map[string]bool{
		"registry.company.local":  true,
		"*.company.local":         true,
		"*.Company.LOCAL.":        true,
		"local":                   true,
		"git.example.com":         false,
		"local.example.com":       false,
		"192.168.178.0/24":        false,
		"notlocal":                false,
		"printer.localdomain":     false,
		"registry.company.locals": false,
	} {
		if got := localName(host); got != want {
			t.Errorf("localName(%q) = %v; want %v", host, got, want)
		}
	}
}

// refusingRuntime is a runtime some of whose VMs can't look up a name under .local.
type refusingRuntime struct {
	*transferFake
	refuses map[string]bool
	asked   int
}

func (r *refusingRuntime) RefusesLocalNames(_ context.Context, name string) (bool, error) {
	r.asked++
	return r.refuses[name], nil
}

// A sandbox says that its VM can't look up .local names only where that matters: in an
// environment whose local network list has such a name. The runtime is asked once per VM, and
// not at all elsewhere.
func TestLocalNamesRefused(t *testing.T) {
	f := newCheckpointFixture(t)
	vm := VMName(f.sandbox)
	rt := &refusingRuntime{transferFake: newTransferFake(f), refuses: map[string]bool{vm: true}}
	f.manager.Runtime = rt
	get := func() View {
		t.Helper()
		v, err := f.manager.Get(f.ctx, f.env.ID, f.sandbox.ID)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	forget := func() {
		f.manager.localNames.mu.Lock()
		f.manager.localNames.envs = nil
		f.manager.localNames.mu.Unlock()
	}

	if err := f.store.SetPrivateHosts(f.ctx, f.env.ID, []store.PrivateHost{{Host: "nas.example.com"}, {Host: "192.168.178.20"}}); err != nil {
		t.Fatal(err)
	}
	if get().LocalNamesRefused || rt.asked != 0 {
		t.Fatalf("without a .local name on the list: refused, or the runtime was asked %d times", rt.asked)
	}

	if err := f.store.SetPrivateHosts(f.ctx, f.env.ID, []store.PrivateHost{{Host: "*.company.local", Ports: []int{443}}}); err != nil {
		t.Fatal(err)
	}
	// The list is read again once what was read is localNamesTTL old.
	if get().LocalNamesRefused {
		t.Fatal("the list was read again at once")
	}
	forget()
	for range 2 {
		if !get().LocalNamesRefused {
			t.Fatal("a VM that can't look up the .local name its environment lists doesn't say so")
		}
	}
	if rt.asked != 1 {
		t.Fatalf("the runtime was asked %d times about one VM", rt.asked)
	}

	// The next generation, as a rebase makes it, is another VM and is asked about anew.
	next := f.sandbox
	next.Generation++
	if f.manager.localNamesRefused(next) || rt.asked != 2 {
		t.Fatalf("a new generation: refused, or the runtime was asked %d times", rt.asked)
	}
}
