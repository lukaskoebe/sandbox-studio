//go:build e2e

package main

import (
	"context"
	"net/netip"
	"sync/atomic"

	"github.com/lukaskoebe/sandbox-studio/internal/remote"
)

// The e2e build's "LAN": loopback addresses, which no other build may bind. The real
// interfaces are never listed, so a test binds nothing on a network. At home the fake Wi-Fi
// is 127.0.0.2 on 127.0.0.0/24; away, as on a café's Wi-Fi, it's 127.0.1.2 on 127.0.1.0/24.
var (
	e2eHome = netip.MustParsePrefix("127.0.0.2/24")
	e2eAway = netip.MustParsePrefix("127.0.1.2/24")
	e2eOut  atomic.Bool
)

// moveE2EWifi puts the fake Wi-Fi on another network, or back home.
func moveE2EWifi(away bool) { e2eOut.Store(away) }

// remoteHooks gives remote access a fake network: a Wi-Fi interface at 127.0.0.2, and a
// Docker bridge with no private address, for Show all. The router's domain is lan, and
// studio-e2e.lan resolves to 127.0.0.2, as Chromium is told with --host-resolver-rules.
func remoteHooks(s *remote.Server) {
	s.CanBind = func(a netip.Addr) bool { return a == e2eHome.Addr() || a == e2eAway.Addr() }
	s.FirstAppPort = s.DefaultPort + 10000 // clear of the Studios of the other test workers
	s.FirstPreviewPort = s.DefaultPort + 20000
	s.Interfaces = func(bindable func(netip.Addr) bool) ([]remote.Interface, error) {
		wifi := e2eHome
		if e2eOut.Load() {
			wifi = e2eAway
		}
		a := wifi.Addr().String()
		lan := remote.Interface{Name: "wlan0", Label: "Wi-Fi", Real: true, Addrs: []string{a}, Bindable: []string{},
			Networks: []remote.InterfaceNetwork{{Subnet: wifi.Masked().String(), Addrs: []string{a}}}}
		if bindable(wifi.Addr()) {
			lan.Bindable = []string{a}
			lan.Networks[0].Bindable = true
		}
		bridge := remote.Interface{Name: "br-5f3a9c", Label: "Docker", Addrs: []string{"198.18.0.1"}, Bindable: []string{},
			Networks: []remote.InterfaceNetwork{{Subnet: "198.18.0.0/16", Addrs: []string{"198.18.0.1"}}}}
		return []remote.Interface{bridge, lan}, nil
	}
	s.PairRequests = 1000 // the specs' phones pair one after the other, all from 127.0.0.1
	s.Discover = func(context.Context) (string, []string) { return "studio-e2e", []string{"lan"} }
	// The router answers at home only. The tailnet's name, which the tests have a certificate
	// for, leads to the fake Wi-Fi too.
	s.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch {
		case host == "studio-e2e.lan" && !e2eOut.Load():
			return []netip.Addr{e2eHome.Addr()}, nil
		case host == "studio-e2e.tail0e2e.ts.net":
			return []netip.Addr{e2eHome.Addr()}, nil
		}
		return nil, nil
	}
}
