package remote

import (
	"net"
	"net/netip"
	"slices"
	"strings"
)

// Interface is a network interface the listener can bind, as Settings lists it.
type Interface struct {
	Name  string `json:"name" doc:"The system's name, such as wlp4s0 or en0"`
	Label string `json:"label" doc:"What it is, as far as its name tells: Wi-Fi, Ethernet, WireGuard, Tailscale, VPN, Docker, Bridge, Virtual"`
	// Real is a network a device can be on. Docker and VM bridges, veths and the like aren't:
	// Settings lists them under Show all.
	Real  bool     `json:"real" doc:"A real network: Wi-Fi, Ethernet or a VPN. Docker and VM bridges are false, and listed under Show all"`
	Addrs []string `json:"addrs" doc:"Its IPv4 addresses"`
	// Bindable are the addresses the listener may bind: private and CGNAT ones.
	Bindable []string `json:"bindable" doc:"Its addresses the listener may bind: private and CGNAT ones only"`
	// Networks are its IPv4 networks. The listener binds only those the owner ticked, so a
	// laptop's Wi-Fi ticked at home doesn't listen on a café's.
	Networks []InterfaceNetwork `json:"networks" nullable:"false" doc:"Its IPv4 networks, each with its addresses in it"`
}

// InterfaceNetwork is one of an interface's networks.
type InterfaceNetwork struct {
	Subnet   string   `json:"subnet" doc:"The network as address/prefix, such as 192.168.178.0/24"`
	Addrs    []string `json:"addrs" nullable:"false" doc:"The interface's addresses in it"`
	Bindable bool     `json:"bindable" doc:"One of the addresses is private, so the listener may bind it"`
}

// virtualPrefixes name interfaces that aren't a network a device is on: container and VM
// bridges and their veths. A host with Docker has dozens of these with private addresses.
var virtualPrefixes = []string{"br-", "docker", "veth", "virbr", "vnet", "lxc", "lxd", "cni", "flannel", "cali", "vmnet", "vboxnet",
	"bridge", "podman", "kube", "tap", "vmenet", "anpi", "awdl", "llw", "ap1", "gif", "stf", "isatap", "teredo", "dummy", "ip6tnl", "sit"}

// label tells what an interface is from its name, and whether it is a real network.
func label(name string) (string, bool) {
	n := strings.ToLower(name)
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(n, p) {
			switch {
			case strings.HasPrefix(n, "docker") || strings.HasPrefix(n, "br-"):
				return "Docker", false
			case strings.HasPrefix(n, "veth"):
				return "Container link", false
			default:
				return "Bridge", false
			}
		}
	}
	switch {
	case strings.HasPrefix(n, "wl") || strings.HasPrefix(n, "wi-fi") || strings.HasPrefix(n, "wifi") || strings.Contains(n, "wireless"):
		return "Wi-Fi", true
	case strings.HasPrefix(n, "wg"):
		return "WireGuard", true
	case strings.HasPrefix(n, "tailscale"):
		return "Tailscale", true
	case strings.HasPrefix(n, "utun") || strings.HasPrefix(n, "tun") || strings.HasPrefix(n, "ppp") || strings.HasPrefix(n, "zt") || strings.HasPrefix(n, "ipsec"):
		return "VPN", true
	case strings.HasPrefix(n, "en") || strings.HasPrefix(n, "eth") || strings.HasPrefix(n, "ethernet") || strings.HasPrefix(n, "bond") || strings.HasPrefix(n, "lan"):
		return "Ethernet", true
	}
	return "Network", true
}

// HostInterfaces lists the host's interfaces that are up and have an IPv4 address, real
// networks first. It never lists loopback.
func HostInterfaces(bindable func(netip.Addr) bool) ([]Interface, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []Interface
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		var list []netip.Prefix
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if p, ok := prefixOf(n); ok {
					list = append(list, p)
				}
			}
		}
		if i, ok := describe(ifc.Name, list, bindable); ok {
			out = append(out, i)
		}
	}
	SortInterfaces(out)
	return out, nil
}

// prefixOf is an interface address with its prefix length, such as 192.168.178.20/24.
func prefixOf(n *net.IPNet) (netip.Prefix, bool) {
	ip, ok := netip.AddrFromSlice(n.IP)
	if !ok {
		return netip.Prefix{}, false
	}
	ones, bits := n.Mask.Size()
	if bits == 128 && ip.Is4In6() {
		ones -= 96
	}
	ip = ip.Unmap()
	if bits == 0 {
		ones = ip.BitLen() // a mask that isn't a prefix: the address alone
	}
	p := netip.PrefixFrom(ip, ones)
	return p, p.IsValid()
}

// describe makes the Interface of name with addrs, each an address with its prefix length,
// unless it has no IPv4 address that isn't link-local or loopback.
func describe(name string, addrs []netip.Prefix, bindable func(netip.Addr) bool) (Interface, bool) {
	lbl, real := label(name)
	i := Interface{Name: name, Label: lbl, Real: real, Addrs: []string{}, Bindable: []string{}, Networks: []InterfaceNetwork{}}
	for _, p := range addrs {
		a := p.Addr()
		if !a.Is4() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast() || (a.IsLoopback() && !bindable(a)) {
			continue
		}
		i.Addrs = append(i.Addrs, a.String())
		subnet := p.Masked().String()
		at := slices.IndexFunc(i.Networks, func(n InterfaceNetwork) bool { return n.Subnet == subnet })
		if at < 0 {
			i.Networks = append(i.Networks, InterfaceNetwork{Subnet: subnet, Addrs: []string{}})
			at = len(i.Networks) - 1
		}
		i.Networks[at].Addrs = append(i.Networks[at].Addrs, a.String())
		if bindable(a) {
			i.Bindable = append(i.Bindable, a.String())
			i.Networks[at].Bindable = true
		}
	}
	return i, len(i.Addrs) > 0
}

// SortInterfaces puts real networks first, then by name.
func SortInterfaces(list []Interface) {
	slices.SortStableFunc(list, func(a, b Interface) int {
		if a.Real != b.Real {
			if a.Real {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// Bindable reports whether the listener may bind a: a private or CGNAT IPv4 address, never
// the unspecified address, loopback or a public one.
func Bindable(a netip.Addr) bool {
	a = a.Unmap()
	return a.Is4() && !a.IsUnspecified() && !a.IsLoopback() && Private(a)
}
