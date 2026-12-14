package remote

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
)

// caWarnBefore is how long before the CA ends the doctor warns: every device installs a new
// one then.
const caWarnBefore = 90 * 24 * time.Hour

// Checks are remote access's doctor checks: while it is on, that the ticked interfaces have
// addresses it listens on, that its name resolves, and the CA's and the certificate's expiry.
func (s *Server) Checks(ctx context.Context) []doctor.Check {
	const name = "Remote access"
	s.mu.Lock()
	set, ca, leaf, off := s.settings, s.ca, s.leaf, s.Off
	names, router := slices.Clone(s.names), s.routerName
	listening := len(s.listeners)
	problems := make([]string, 0, len(s.problems))
	for k, p := range s.problems {
		if k != "" {
			p = k + ": " + p
		}
		problems = append(problems, p)
	}
	s.mu.Unlock()
	slices.Sort(problems)
	switch {
	case off:
		return []doctor.Check{{ID: "remote", Name: name, Status: doctor.OK, Message: "Off for this run: Studio was started with -remote=off."}}
	case !set.on() || ca == nil:
		return []doctor.Check{{ID: "remote", Name: name, Status: doctor.OK, Message: "Off. Studio answers only on this computer."}}
	}
	var out []doctor.Check

	addrs := doctor.Check{ID: "remote-addresses", Name: "Remote access: addresses", Status: doctor.OK}
	switch {
	case len(problems) > 0:
		addrs.Status, addrs.Message = doctor.Warn, strings.Join(problems, "; ")
		addrs.Fix = "Free the port, or choose another one in Settings → Remote access."
	case listening == 0:
		addrs.Status = doctor.Warn
		unticked := s.Unticked()
		if len(unticked) == 0 {
			addrs.Message = fmt.Sprintf("Remote access is on but listens on no network now: this computer isn't on a ticked one (%s).", set.describeNetworks())
			addrs.Fix = "Connect to a ticked network, or tick the one this computer is on in Settings → Remote access."
		} else {
			which := "which isn't ticked"
			if len(unticked) > 1 {
				which = "which aren't ticked"
			}
			addrs.Message = fmt.Sprintf("Remote access is on but listens on no network now: this computer is on %s, %s.", describeUnticked(unticked), which)
			addrs.Fix = fmt.Sprintf("Tick it in Settings → Remote access if you trust that network, or connect to a ticked one (%s).", set.describeNetworks())
		}
	default:
		addrs.Message = fmt.Sprintf("Listening on %d address(es) in %s.", listening, set.describeNetworks())
	}
	out = append(out, addrs)

	if listening > 0 && len(names) > 0 {
		nameCheck := doctor.Check{ID: "remote-name", Name: "Remote access: name", Status: doctor.OK}
		bound := s.boundAddrs()
		first := names[0]
		if _, err := netip.ParseAddr(first); err == nil {
			nameCheck.Status = doctor.Warn
			nameCheck.Message = "Devices use the address " + first + ", which changes when the router hands out another."
			nameCheck.Fix = "Give this computer a fixed address in the router, or a name your devices resolve."
		} else if got := s.lookup(ctx, first); resolvesTo(got, bound) {
			nameCheck.Message = first + " resolves to " + joinAddrs(got) + ", this computer."
		} else {
			nameCheck.Status = doctor.Warn
			if len(got) == 0 {
				nameCheck.Message = first + " doesn't resolve here."
			} else {
				nameCheck.Message = fmt.Sprintf("%s resolves to %s, which remote access doesn't listen on (it listens on %s).", first, joinAddrs(got), joinAddrs(bound))
			}
			nameCheck.Fix = "Check the name in Settings → Remote access. A .local name needs multicast DNS: Avahi with nss-mdns on Linux."
		}
		if router == "" && strings.HasSuffix(first, ".local") {
			nameCheck.Message += " A .local name works on the local network only, not over a VPN."
		}
		if _, err := netip.ParseAddr(first); err != nil {
			if v6 := routable6(s.lookup6(ctx, first)); len(v6) > 0 {
				nameCheck.Message += fmt.Sprintf(" %s also resolves to IPv6 addresses (%s), which remote access doesn't listen on: a client that tries those first may fail.",
					first, joinAddrs(v6))
			}
		}
		out = append(out, nameCheck)
	}

	now := time.Now()
	caCheck := doctor.Check{ID: "remote-ca", Name: "Remote access: CA", Status: doctor.OK,
		Message: "Valid until " + ca.Cert.NotAfter.Format(time.DateOnly) + "."}
	switch left := ca.Cert.NotAfter.Sub(now); {
	case left <= 0:
		caCheck.Status, caCheck.Message = doctor.Fail, "The CA ended on "+ca.Cert.NotAfter.Format(time.DateOnly)+": devices refuse the connection."
		caCheck.Fix = "Make a new CA in Settings → Remote access, and install it on every device."
	case left < caWarnBefore:
		caCheck.Status = doctor.Warn
		caCheck.Message = "The CA ends on " + ca.Cert.NotAfter.Format(time.DateOnly) + "."
		caCheck.Fix = "Make a new CA in Settings → Remote access before then, and install it on every device."
	}
	out = append(out, caCheck)

	if leaf != nil && listening > 0 {
		lc := doctor.Check{ID: "remote-certificate", Name: "Remote access: certificate", Status: doctor.OK,
			Message: "Valid until " + leaf.Leaf.NotAfter.Format(time.DateOnly) + "; Studio renews it 30 days before."}
		if leaf.Leaf.NotAfter.Sub(now) < leafRenewal-24*time.Hour {
			lc.Status = doctor.Warn
			lc.Message = "The certificate ends on " + leaf.Leaf.NotAfter.Format(time.DateOnly) + " and wasn't renewed."
			lc.Fix = "Check Studio's log for \"remote access\"."
		}
		out = append(out, lc)
	}

	s.mu.Lock()
	own := s.ownCertViewLocked(now)
	s.mu.Unlock()
	if own != nil {
		oc := doctor.Check{ID: "remote-own-certificate", Name: "Remote access: your own certificate", Status: doctor.OK}
		switch {
		case own.ExpiresAt == nil:
			oc.Status, oc.Message = doctor.Fail, own.Problem
			oc.Fix = "Fix the files, or choose others in Settings → Remote access. Until then devices get Studio's own certificate."
		case !now.Before(*own.ExpiresAt):
			oc.Status, oc.Message = doctor.Fail, "It expired on "+own.ExpiresAt.Format(time.DateOnly)+": devices that open "+strings.Join(own.Names, ", ")+" refuse the connection."
			oc.Fix = "Renew it, such as with tailscale cert. Studio reads the files again when they change."
		case own.Problem != "":
			oc.Status, oc.Message = doctor.Warn, own.Problem+" Studio serves the one it read before, until "+own.ExpiresAt.Format(time.DateOnly)+"."
			oc.Fix = "Fix the files, or choose others in Settings → Remote access."
		case own.Expiring:
			oc.Status, oc.Message = doctor.Warn, "It ends on "+own.ExpiresAt.Format(time.DateOnly)+" and hasn't been renewed."
			oc.Fix = "Renew it, such as with tailscale cert. Studio reads the files again when they change."
		default:
			oc.Message = "Serves " + strings.Join(own.Names, ", ") + " until " + own.ExpiresAt.Format(time.DateOnly) + "."
		}
		out = append(out, oc)
	}
	return out
}

// UntickedNetwork is a network this computer is on now that isn't ticked.
type UntickedNetwork struct {
	Interface string `json:"interface" doc:"The interface's name, such as wlp4s0"`
	Label     string `json:"label" doc:"What it is: Wi-Fi, Ethernet, VPN and the like"`
	Subnet    string `json:"subnet" doc:"The network, such as 192.168.1.0/24"`
}

// Unticked lists, while remote access is on and listens nowhere, the networks this computer is
// on now that it could listen on and that aren't ticked: a laptop on another Wi-Fi, or a
// router that hands out another subnet. Nil otherwise, and while the listener hasn't been
// set up yet or rebinds. Cheap: off, it lists nothing; on, the interfaces, no DNS.
func (s *Server) Unticked() []UntickedNetwork {
	s.mu.Lock()
	set, ca, off, listening, problems := s.settings, s.ca, s.Off, len(s.listeners), len(s.problems)
	settled := s.applied && s.applying == 0
	s.mu.Unlock()
	if off || ca == nil || !set.on() || listening > 0 || problems > 0 || !settled {
		return nil
	}
	list, err := s.interfaces()
	if err != nil {
		return nil
	}
	var out []UntickedNetwork
	for _, i := range list {
		if !i.Real {
			continue
		}
		for _, n := range i.Networks {
			if n.Bindable && !set.ticked(i.Name, n.Subnet) {
				out = append(out, UntickedNetwork{Interface: i.Name, Label: i.Label, Subnet: n.Subnet})
			}
		}
	}
	return out
}

// describeUnticked names networks as "192.168.1.0/24 (wlp4s0)".
func describeUnticked(list []UntickedNetwork) string {
	var out []string
	for _, n := range list {
		out = append(out, n.Subnet+" ("+n.Interface+")")
	}
	if len(out) > 1 {
		return strings.Join(out[:len(out)-1], ", ") + " and " + out[len(out)-1]
	}
	return strings.Join(out, "")
}

// routable6 keeps the global and unique local IPv6 addresses: a link-local one, which Avahi
// announces for every interface, no client on the network tries first.
func routable6(list []netip.Addr) []netip.Addr {
	var out []netip.Addr
	for _, a := range list {
		if a.Is6() && a.IsGlobalUnicast() {
			out = append(out, a)
		}
	}
	return out
}

func joinAddrs(list []netip.Addr) string {
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = a.String()
	}
	return strings.Join(out, ", ")
}

// boundAddrs are the addresses listened on.
func (s *Server) boundAddrs() []netip.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []netip.Addr
	for k := range s.listeners {
		if ap, err := netip.ParseAddrPort(k); err == nil {
			out = append(out, ap.Addr())
		}
	}
	return out
}
