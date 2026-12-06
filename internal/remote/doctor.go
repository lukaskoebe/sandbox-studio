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
	case len(set.Interfaces) == 0 || ca == nil:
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
		addrs.Message = fmt.Sprintf("None of %s has a private address now, so remote access listens nowhere.", strings.Join(set.Interfaces, ", "))
		addrs.Fix = "Connect to the network, or tick another interface in Settings → Remote access."
	default:
		addrs.Message = fmt.Sprintf("Listening on %d address(es) of %s.", listening, strings.Join(set.Interfaces, ", "))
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
		} else if resolvesTo(s.lookup(ctx, first), bound) {
			nameCheck.Message = first + " resolves to this computer."
		} else {
			nameCheck.Status = doctor.Warn
			nameCheck.Message = first + " doesn't resolve to an address remote access listens on, here."
			nameCheck.Fix = "Check the name in Settings → Remote access. A .local name needs multicast DNS: Avahi with nss-mdns on Linux."
		}
		if router == "" && strings.HasSuffix(first, ".local") {
			nameCheck.Message += " A .local name works on the local network only, not over a VPN."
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
	return out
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
