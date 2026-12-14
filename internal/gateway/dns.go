package gateway

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/dnsproxy"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// dnsHooks shape how a sandbox's resolver answers. A name that a deny rule refuses gets NXDOMAIN,
// so tools fail at once instead of waiting on a held connection. A name on the environment's
// private hosts list gets virtual addresses, which the gateway maps back to the name: a sandbox's
// network reaches only public addresses, so it couldn't use the real, private ones.
// A lookup reaches the host's resolvers only for a name the sandbox may already connect to. Any
// other name would reach whoever runs its domain before anyone had a say, carrying what the
// sandbox put in it, so it stays here and gets a virtual address: a connection to that is held and
// asked about by name, like any other.
func (g *Gateway) dnsHooks(sb store.Sandbox) dnsproxy.Hooks {
	return dnsproxy.Hooks{
		Deny:       func(name string) bool { return g.refuseLookup(sb, name) },
		Virtualize: func(name string) bool { return g.privateName(sb.EnvironmentID, name) },
		Withhold:   func(name string) bool { return !g.resolvable(sb, name) },
		Withheld:   func(name, kind string) { g.logWithheld(sb, name, kind) },
		Private:    func(name string, addr netip.Addr) bool { return g.privateAnswer(sb, name, addr) },
	}
}

// nat64 is the well-known prefix a DNS64 resolver puts IPv4 addresses in (RFC 6052).
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// privateAnswer reports whether addr, which the host's resolvers answered for name, must stay
// from sb: an address that isn't public. A sandbox reaches one only by a name on the local
// network list, whose lookups never come here (Virtualize), so this is a name that is allowed
// but not listed, or a public name pointed at the local network. Its lookup fails, which would
// look like a name that doesn't exist: the sandbox's connection log says what it is, once a
// minute per name.
func (g *Gateway) privateAnswer(sb store.Sandbox, name string, addr netip.Addr) bool {
	// DNS64 answers an IPv4-only name with its address inside the NAT64 prefix: that is the
	// name's public address, not a way into the local network.
	if nat64.Contains(addr) {
		b := addr.As16()
		addr = netip.AddrFrom4([4]byte(b[12:]))
	}
	if policy.Public(addr) {
		return false
	}
	if g.Conns != nil && validHost(name) && g.logRefusal(sb.ID, name) {
		entry := g.Conns.add(sb.ID, Conn{Host: name, Address: name, Source: "dns"})
		g.Conns.finish(entry, VerdictDenied, "", fmt.Sprintf("the name resolves to %s, which isn't a public address, so the sandbox wasn't told it: "+
			"it reaches the host once the name is on the local network list in Settings → Ports and LAN", addr), 0, 0)
	}
	return true
}

// resolvable reports whether sb's lookups of name may leave Studio. If that can't be told, they
// don't.
func (g *Gateway) resolvable(sb store.Sandbox, name string) bool {
	decider := g.decider(sb)
	ok, err := g.Policy.Resolvable(context.Background(), g.brokerRequest(sb, policy.Request{
		EnvironmentID: decider.EnvironmentID, SandboxID: decider.ID, Host: name,
		Browser: sb.Kind == store.SandboxKindBrowser,
		Allowed: policy.SystemHosts(sb.Kind), Preapproved: g.preapproved(sb, g.terminalOnly(sb)),
	}))
	if err != nil {
		g.Log.Error("network policy", "sandbox", sb.ID, "host", name, "err", err)
		return false
	}
	return ok
}

// logWithheld notes in the sandbox's connection log, once a minute per name, a lookup that got an
// empty answer and that no connection follows from, which would otherwise look like a name with
// no such records.
func (g *Gateway) logWithheld(sb store.Sandbox, name, kind string) {
	if g.Conns == nil || !validHost(name) || !g.logRefusal(sb.ID, name) {
		return
	}
	entry := g.Conns.add(sb.ID, Conn{Host: name, Address: name, Source: "dns"})
	g.Conns.finish(entry, VerdictDenied, "", "this "+kind+" lookup wasn't sent, as no rule allows the name yet", 0, 0)
}

// refuseLookup reports whether a deny rule refuses sb's connections to name on every port. The
// refusal goes in the sandbox's connection log, once a minute per name.
func (g *Gateway) refuseLookup(sb store.Sandbox, name string) bool {
	ctx := context.Background()
	decider := g.decider(sb)
	rule, refused, err := g.Policy.Refused(ctx, policy.Request{
		EnvironmentID: decider.EnvironmentID, SandboxID: decider.ID, Host: name,
		Browser: sb.Kind == store.SandboxKindBrowser,
	})
	if err != nil || !refused {
		return false
	}
	if g.logRefusal(sb.ID, name) && g.Conns != nil {
		entry := g.Conns.add(sb.ID, Conn{Host: name, Address: name, Source: "dns"})
		g.Conns.finish(entry, VerdictDenied, rule.ID, "the name is refused by a deny rule, so its lookup failed", 0, 0)
	}
	return true
}

// logRefusal reports whether a refused lookup of name by sandboxID should be logged: not if one
// was logged within the last minute.
func (g *Gateway) logRefusal(sandboxID, name string) bool {
	g.refusedMu.Lock()
	defer g.refusedMu.Unlock()
	now := time.Now()
	key := sandboxID + " " + name
	if last, ok := g.refusedLog[key]; ok && now.Sub(last) < time.Minute {
		return false
	}
	if g.refusedLog == nil || len(g.refusedLog) >= 4096 {
		g.refusedLog = map[string]time.Time{}
	}
	g.refusedLog[key] = now
	return true
}

// privateName reports whether name is on the environment's private hosts list, for any port.
// Its lookups are answered with virtual addresses; the connections are still checked per port.
func (g *Gateway) privateName(envID, name string) bool {
	if g.PrivateHosts == nil {
		return false
	}
	list, err := g.PrivateHosts(context.Background(), envID)
	return err == nil && listedName(list, name)
}
