//go:build e2e

package main

import (
	"context"
	"net/netip"

	"github.com/lukaskoebe/sandbox-studio/internal/remote"
)

// e2eRemoteAddr is the e2e build's "LAN" address: a loopback address, which no other build
// may bind. The real interfaces are never listed, so a test binds nothing on a network.
var e2eRemoteAddr = netip.MustParseAddr("127.0.0.2")

// remoteHooks gives remote access a fake network: a Wi-Fi interface at 127.0.0.2, and a
// Docker bridge with nothing it may bind, for Show all. The router's domain is fritz.box, and
// studio-e2e.fritz.box resolves to 127.0.0.2, as Chromium is told with --host-resolver-rules.
func remoteHooks(s *remote.Server) {
	s.CanBind = func(a netip.Addr) bool { return a == e2eRemoteAddr }
	s.Interfaces = func(bindable func(netip.Addr) bool) ([]remote.Interface, error) {
		lan := remote.Interface{Name: "wlan0", Label: "Wi-Fi", Real: true, Addrs: []string{e2eRemoteAddr.String()}, Bindable: []string{}}
		if bindable(e2eRemoteAddr) {
			lan.Bindable = []string{e2eRemoteAddr.String()}
		}
		bridge := remote.Interface{Name: "br-5f3a9c", Label: "Docker", Addrs: []string{"172.18.0.1"}, Bindable: []string{}}
		return []remote.Interface{bridge, lan}, nil
	}
	s.Discover = func(context.Context) (string, []string) { return "studio-e2e", []string{"fritz.box"} }
	s.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "studio-e2e.fritz.box" {
			return []netip.Addr{e2eRemoteAddr}, nil
		}
		return nil, nil
	}
}
