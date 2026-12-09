package gateway

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestUnreachableRules(t *testing.T) {
	fakeHostAddrs(t, "192.168.178.40", "1.2.3.63")
	g := &Gateway{
		Addr: "127.0.0.1:7879",
		PrivateHosts: func(context.Context, string) ([]store.PrivateHost, error) {
			return []store.PrivateHost{{Host: "192.168.178.20", Ports: []int{22}}, {Host: "10.1.0.0/16"}}, nil
		},
		HostPorts: func(context.Context, string) ([]int, error) { return []int{22, 7879}, nil },
	}
	cases := []struct {
		host   string
		ports  []int
		action string
		want   string // a fragment of the warning, or "" for none
	}{
		{"github.com", nil, store.ActionAllow, ""},
		{"8.8.8.8", []int{53}, store.ActionAllow, ""},
		{"git.company.local", nil, store.ActionAllow, ""}, // a name may resolve anywhere
		{"192.168.178.40", []int{22}, store.ActionAllow, "an address of this computer"},
		{"1.2.3.63", []int{443}, store.ActionAllow, "an address of this computer"},
		{"192.168.178.40", []int{22}, store.ActionDeny, ""},
		{"localhost", []int{3000}, store.ActionAllow, "stay inside the sandbox"},
		{"127.0.0.1", nil, store.ActionProxy, "stay inside the sandbox"},
		{"169.254.169.254", nil, store.ActionAllow, "never reach"},
		{"fd00::5", nil, store.ActionAllow, "only IPv4"},
		{"192.168.178.20", []int{22}, store.ActionAllow, ""},
		{"192.168.178.20", nil, store.ActionAllow, ""},
		{"192.168.178.20", []int{22, 443}, store.ActionAllow, "on port 443 only once"},
		{"192.168.178.21", []int{22}, store.ActionAllow, "only once it is on the local network list"},
		{"10.1.2.3", []int{443}, store.ActionAllow, ""},
		{"192-168-178-20.lan.studio.internal", []int{22}, store.ActionAllow, "make the rule for 192.168.178.20"},
		{"host.studio.internal", []int{22}, store.ActionAllow, ""},
		{"host.studio.internal", nil, store.ActionAllow, ""},
		{"host.studio.internal", []int{22, 5432}, store.ActionAllow, "Port 5432 of this computer is not open"},
		{"host.studio.internal", []int{7879}, store.ActionAllow, "Port 7879"}, // Studio's own, listed or not
	}
	for _, c := range cases {
		got := g.Unreachable(context.Background(), store.Rule{EnvironmentID: "env", Host: c.host, Ports: c.ports, Action: c.action})
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s %v %s: %q, want %q", c.host, c.ports, c.action, got, c.want)
		}
	}
	closed := &Gateway{}
	if got := closed.Unreachable(context.Background(), store.Rule{Host: "host.studio.internal", Action: store.ActionAllow}); !strings.Contains(got, "No port") {
		t.Errorf("no open ports: %q", got)
	}
}

// A local network entry for an address of this computer does nothing, since the dial guard
// refuses it: the list marks it, and a range says which of its addresses stay out. Names aren't
// looked up, and nothing is said while the host's addresses can't be read.
func TestPrivateHostUnreachable(t *testing.T) {
	fakeHostAddrs(t, "192.168.178.40", "192.168.178.1", "10.1.2.3", "1.2.3.63", "fd00::40")
	g := &Gateway{}
	const toHost = "For a service on this machine, open its port under This machine and connect to host.studio.internal instead."
	cases := []struct {
		host, want string
	}{
		{"192.168.178.40", "192.168.178.40 is this machine's own address, which computers never reach by address. " + toHost},
		{"192.168.178.20", ""},
		{"192.168.178.0/24", "Computers reach every address in 192.168.178.0/24 except this machine's own, 192.168.178.1 and 192.168.178.40. " + toHost},
		{"10.1.0.0/16", "Computers reach every address in 10.1.0.0/16 except this machine's own, 10.1.2.3. " + toHost},
		{"172.16.0.0/12", ""},
		{"git.company.local", ""},
		{"*.company.local", ""},
	}
	for _, c := range cases {
		if got := g.PrivateHostUnreachable(store.PrivateHost{Host: c.host, Ports: []int{8123}}); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.host, got, c.want)
		}
	}

	fakeHostAddrs(t, "192.168.0.1", "192.168.16.1", "192.168.32.1", "192.168.48.1", "192.168.178.40")
	if got, want := g.PrivateHostUnreachable(store.PrivateHost{Host: "192.168.0.0/16"}),
		"Computers reach every address in 192.168.0.0/16 except this machine's own, 192.168.0.1, 192.168.16.1, 192.168.32.1 and 2 more. "+toHost; got != want {
		t.Errorf("many:\n got %q\nwant %q", got, want)
	}

	interfaceAddrs = func() ([]net.Addr, error) { return nil, errors.New("no interfaces") }
	ownAddrs.ok = false
	if got := g.PrivateHostUnreachable(store.PrivateHost{Host: "192.168.178.40"}); got != "" {
		t.Errorf("an unreadable address list marked an entry: %q", got)
	}
	if !hostAddr(netip.MustParseAddr("192.168.178.20")) {
		t.Error("the dial guard no longer fails closed")
	}
}
