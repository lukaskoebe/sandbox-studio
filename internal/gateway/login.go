package gateway

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The network of an MCP login window (docs/mcp.md#the-login-window). Studio starts a browser VM
// (store.SandboxKindMCPLogin) for one sign-in of a local server's program, and its connections
// take this branch: no rule allows them, no card asks about them and no security level applies,
// and no secret or browser login is sent. The window reaches HTTPS on port 443 of public hosts,
// and of those only:
//
//   - the site of the page the sign-in started on, the authorize URL's host;
//   - a site that a page of an allowed site sends the browser to, by a redirect or by a
//     navigation it starts, as a form that posts to the identity provider does;
//   - for a page of an allowed site, what that page loads.
//
// Studio's own services, the user's local network, IP addresses and every other port are
// refused whatever the window allows, and so is a host a deny rule refuses. The sites last as
// long as the window, which ends with the sign-in: nothing is saved, and nobody is asked.
//
// Asking on the usual cards was the other way. It would stop a sign-in at every identity
// provider it passes through, with questions about hosts the user can't judge better than the
// provider's own page does, and the answers would have to be thrown away with the window.

// maxLoginSites bounds the sites one login window may reach, so a page can't open the network
// one site at a time.
const maxLoginSites = 24

// LoginSites are the sites an MCP login window may reach, by registrable domain. The window's
// owner makes them with NewLoginSites, and the gateway adds the sites the window is sent to.
type LoginSites struct {
	mu    sync.Mutex
	sites map[string]bool
}

// NewLoginSites returns the sites of a window that starts on a page of host.
func NewLoginSites(host string) *LoginSites {
	l := &LoginSites{sites: map[string]bool{}}
	l.addLocked(host)
	return l
}

// Sites lists the sites, sorted.
func (l *LoginSites) Sites() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, 0, len(l.sites))
	for s := range l.sites {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// addLocked adds the site of host, unless no login window reaches host or the window has
// maxLoginSites already. It reports whether the site is the window's now.
func (l *LoginSites) addLocked(host string) bool {
	host = policy.Normalize(host)
	if !validHost(host) || net.ParseIP(host) != nil || isVirtual(host) {
		return false
	}
	site := policy.Site(host)
	if l.sites[site] {
		return true
	}
	if len(l.sites) >= maxLoginSites {
		return false
	}
	l.sites[site] = true
	return true
}

// allow decides one of the window's requests to host: "" sends it, else it says why not.
func (l *LoginSites) allow(host string, r *http.Request) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sites[policy.Site(host)] {
		return ""
	}
	if from := loginInitiator(r); from != "" && l.sites[policy.Site(from)] {
		if r.Header.Get("Sec-Fetch-Mode") != "navigate" || l.addLocked(host) {
			return ""
		}
	}
	return fmt.Sprintf("Studio's login window reaches only the sites this sign-in goes through, and %s isn't one of them.", host)
}

// redirected hears an answer to one of the window's requests to host: a navigation that a page
// of an allowed site redirects to another https page adds that page's site.
func (l *LoginSites) redirected(host string, resp *http.Response) {
	if resp.StatusCode < 300 || resp.StatusCode > 399 || resp.Request == nil || resp.Request.Header.Get("Sec-Fetch-Mode") != "navigate" {
		return
	}
	loc, err := resp.Location()
	if err != nil || loc.Scheme != "https" || loc.Port() != "" && loc.Port() != "443" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sites[policy.Site(host)] {
		l.addLocked(loc.Hostname())
	}
}

// loginInitiator is the host of the page that sent r: its Referer's, else its Origin's. It is ""
// when r names neither, or a page that isn't https. Pages can't set either header themselves.
func loginInitiator(r *http.Request) string {
	for _, h := range []string{r.Header.Get("Referer"), r.Header.Get("Origin")} {
		if u, err := url.Parse(h); err == nil && u.Scheme == "https" && u.Hostname() != "" {
			return policy.Normalize(u.Hostname())
		}
	}
	return ""
}

// loginRefusal says why no login window reaches host on port, whatever its sites, or "".
func (g *Gateway) loginRefusal(sb store.Sandbox, host string, port int, proto string) string {
	switch {
	case isVirtual(host):
		return "Studio's login window reaches none of Studio's own services."
	case net.ParseIP(host) != nil:
		return fmt.Sprintf("Studio's login window reaches sites by their name, not the address %s.", host)
	case !validHost(host):
		return "Studio's login window reaches sites by their name alone."
	case port != 443 || proto != "tls":
		return fmt.Sprintf("Studio's login window reaches HTTPS on port 443 alone, not %s:%d.", host, port)
	case g.privateName(sb.EnvironmentID, host):
		return fmt.Sprintf("%s is on the environment's local network list, which Studio's login window doesn't reach.", host)
	}
	return ""
}

// serveLogin handles a connection of a login window's browser VM sb to host: it refuses one
// that no login window makes, and terminates the others, whose requests the window's sites
// decide one by one.
func (g *Gateway) serveLogin(c net.Conn, br *bufio.Reader, entry *Conn, sb store.Sandbox, host string, port int, proto string) (verdict, ruleID, problem string, sent, received int64) {
	if why := g.loginRefusal(sb, host, port, proto); why != "" {
		g.refuse(c, br, sb.EnvironmentID, host, proto, why)
		return VerdictDenied, "", why, 0, 0
	}
	var sites *LoginSites
	if g.Login != nil {
		sites = g.Login(sb)
	}
	if sites == nil {
		why := "This browser's sign-in has ended."
		g.refuse(c, br, sb.EnvironmentID, host, proto, why)
		return VerdictDenied, "", why, 0, 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	rule, refused, err := g.Policy.Refused(ctx, policy.Request{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Host: host, Port: port, Browser: true})
	cancel()
	switch {
	case err != nil:
		g.Log.Error("network policy", "sandbox", sb.ID, "host", host, "err", err)
		return VerdictFailed, "", err.Error(), 0, 0
	case refused:
		why := fmt.Sprintf("Connections to %s:%d are blocked by a Sandbox Studio network rule.", host, port)
		g.refuse(c, br, sb.EnvironmentID, host, proto, why)
		return VerdictDenied, rule.ID, why, 0, 0
	case g.CA == nil:
		return VerdictFailed, "", "no CA to intercept TLS with", 0, 0
	}
	g.Conns.opened(entry, "", true)
	gate := func(r *http.Request) string { return sites.allow(host, r) }
	// Nothing is recorded: the window's requests carry the user's password for the provider.
	sent, received, problem = g.intercept(c, br, sb.EnvironmentID, host, port, true, store.Rule{}, nil, nil, gate, nil, nil, nil, recordTo{}, sites)
	return VerdictAllowed, "", problem, sent, received
}

// publicDialer dials public addresses alone: not this computer's, and not those of the names
// on an environment's local network list. The e2e build's fake internet stands in for them.
func (g *Gateway) publicDialer() func(ctx context.Context, network, addr string) (net.Conn, error) {
	if g.Dial != nil {
		return g.Dial
	}
	d := &net.Dialer{Timeout: 15 * time.Second, Resolver: g.resolver, Control: checkGuest}
	return d.DialContext
}
