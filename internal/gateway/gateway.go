// Package gateway is the SOCKS5 endpoint every sandbox connection goes through,
// including those of containers inside the sandbox. It names the destination (TLS SNI,
// HTTP Host, or the sandbox's own DNS answers), asks the policy what to do, and then
// connects, refuses or holds the connection until the user decides.
package gateway

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/caddyrule"
	"github.com/lukaskoebe/sandbox-studio/internal/dnsproxy"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Gateway serves SOCKS5 for sandboxes. Each sandbox authenticates with its ID as the
// user name and a password derived from Key, which only Studio and microsandbox know.
type Gateway struct {
	Addr   string // where sandboxes' VMs reach the gateway
	Key    []byte
	Policy interface {
		Decide(context.Context, policy.Request) (store.Rule, error)
		// Terminates reports whether a rule names methods or paths for the connection's host, so
		// its requests are checked one by one even where a host rule would splice it.
		Terminates(context.Context, policy.Request) bool
		Refused(ctx context.Context, req policy.Request) (store.Rule, bool, error)
		Resolvable(ctx context.Context, req policy.Request) (bool, error)
	}
	Sandbox   func(ctx context.Context, id string) (store.Sandbox, error)
	Resolvers *Resolvers
	Conns     *ConnLog
	Records   *Recorder // the recordings of intercepted traffic; nil records nothing
	Log       *slog.Logger
	// Dial connects upstream, replacing the dialer of upstreamDialer; nil uses that dialer, which
	// refuses non-public addresses except for the names on the private hosts list.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// PrivateHosts returns the private hosts of an environment (private.go); nil means none.
	PrivateHosts func(ctx context.Context, envID string) ([]store.PrivateHost, error)
	// HostPorts returns the ports of this computer an environment opened to its sandboxes
	// (host.go); nil means none.
	HostPorts func(ctx context.Context, envID string) ([]int, error)
	// Own are Studio's own listeners as host:port. No private host is dialed on their ports.
	Own []string
	// Listening returns Studio's listeners whose port can change while it runs, as host:port,
	// such as remote access's; their ports are reserved like Own's. nil has none.
	Listening func() []string
	// CA issues the certificates presented to sandboxes on intercepted connections.
	CA interface {
		Leaf(ctx context.Context, envID, host string) (*tls.Certificate, error)
	}
	// Secrets are the secrets a sandbox sees, in the scope of the sandbox deciding its
	// connections.
	Secrets interface {
		Bindings(ctx context.Context, sb store.Sandbox) ([]secrets.Binding, error)
	}
	// Caddy runs the caddy rules. Its Dial must refuse what Dial refuses.
	Caddy *caddyrule.Engine
	// Virtual are Studio's own services under dnsproxy.VirtualDomain.
	Virtual []VirtualHost
	// Driver, if set, names the sandbox whose rules decide a sandbox's connections. A
	// teammate's browser VM is decided by the agent sandbox driving it, or by its teammate
	// while the user drives (internal/browser).
	Driver func(ctx context.Context, sb store.Sandbox) store.Sandbox
	// Turns, if set, changes whenever who drives browser VM sb changes. A browser keeps its
	// connections open, so one opened before is refused at its next request: the browser
	// opens a new one, decided by the new driver and sending its logins (internal/browser).
	Turns func(sb store.Sandbox) uint64
	// Rejected, if set, is told when an upstream answers 401 to a request whose secrets the
	// gateway swapped in, with the names of those secrets. sb is the sandbox the secrets are
	// the scope of.
	Rejected func(sb store.Sandbox, host string, names []string)
	// Answered, if set, is told what an upstream answered a request that carried secrets, such as
	// an AI provider's key: path is the request's, and status 0 when the upstream couldn't be
	// reached.
	Answered func(sb store.Sandbox, host, path string, status int, h http.Header)
	// BrowserLogins, if set, returns the browser logins of a teammate, which the gateway sends
	// as Basic credentials to the pages of their hosts that ask in the teammate's browser.
	BrowserLogins func(ctx context.Context, envID, teammateID string) ([]secrets.BrowserLogin, error)
	// SignIn, if set, is told whether a page of browser VM sb on host asks for Basic
	// credentials: ask is nil once one didn't.
	SignIn func(sb store.Sandbox, host string, ask *BasicAsk)
	// Broker, if set, describes the MCP broker VM sb (internal/mcp): the name its cards show,
	// and the registry hosts it reaches without asking while its install runs, else none.
	Broker func(ctx context.Context, sb store.Sandbox) (name string, install []string)
	// ClaudeCode, if set, says whether computer sb's owner teammate runs Claude Code, and whether
	// it is terminal only (teammates.TerminalOnly): such a computer reaches Claude Code's install
	// hosts without asking, and a terminal-only one its sign-in host, and it tunnels Anthropic's
	// hosts unopened once they are allowed (policy.ClaudeCodeHosts, policy.ClaudeTunnelled).
	ClaudeCode func(ctx context.Context, sb store.Sandbox) (runs, terminal bool)
	// ClaudeInstalling, if set, reports whether Claude Code's install runs in computer id: npm's
	// registry is reached without asking only then, for its chat adapter.
	ClaudeInstalling func(id string) bool
	// Updating, if set, names the coding agent Studio updates by itself in computer id now, "" for
	// none: the computer then reaches that one's download hosts without asking, and what it would
	// otherwise ask the user is refused instead (policy.HarnessHosts, policy.Request.Unasked).
	Updating func(id string) string
	// ClaudeGuard, when set, is the format guard on each request a terminal-only computer makes
	// on a connection the gateway terminates: what to refuse the request with, or "".
	ClaudeGuard func(r *http.Request, sb store.Sandbox, host string) string
	// Login, if set, returns the sites of the MCP login window whose browser VM sb is, or nil
	// when sb serves no window that is open (internal/mcp, login.go here).
	Login func(sb store.Sandbox) *LoginSites
	// UpstreamRoots, if set, replaces the system roots that intercepted connections check their
	// upstream's certificate against: for tests, and the e2e build's fake internet.
	UpstreamRoots *x509.CertPool

	names    func(sandboxID string) Names // replaces Resolvers.Names in tests
	resolver *net.Resolver                // resolves names for upstream dials; nil is the system's

	refusedMu  sync.Mutex
	refusedLog map[string]time.Time // when a refused lookup was last logged, by sandbox and name

	// MaxConns is how many connections one sandbox may have open through the gateway; 0 uses
	// maxConns. It is read under connsMu.
	MaxConns int
	connsMu  sync.Mutex
	open     map[string]int       // each sandbox's open connections
	full     map[string]time.Time // when a sandbox at MaxConns was last noted in the log
}

// maxConns is how many connections one sandbox may have open at once. Each takes two of
// Studio's file descriptors, so a sandbox that opens connections and never closes them would
// otherwise run Studio out of them, for every sandbox. A busy build stays far below it.
const maxConns = 2048

// admit counts a connection of the sandbox as open, unless it has its limit open already. The
// returned function closes it.
func (g *Gateway) admit(sandboxID string) (release func(), ok bool) {
	g.connsMu.Lock()
	defer g.connsMu.Unlock()
	limit := g.MaxConns
	if limit <= 0 {
		limit = maxConns
	}
	if g.open == nil {
		g.open, g.full = map[string]int{}, map[string]time.Time{}
	}
	if g.open[sandboxID] >= limit {
		if time.Since(g.full[sandboxID]) >= time.Minute {
			g.full[sandboxID] = time.Now()
			g.Log.Warn("gateway: the sandbox has its limit of connections open; refusing more until some close", "sandbox", sandboxID, "limit", limit) // at most once a minute
		}
		return nil, false
	}
	g.open[sandboxID]++
	return func() {
		g.connsMu.Lock()
		defer g.connsMu.Unlock()
		if g.open[sandboxID]--; g.open[sandboxID] <= 0 {
			delete(g.open, sandboxID)
			delete(g.full, sandboxID)
		}
	}, true
}

// ErrNoNetwork is returned for sandboxes created before Studio routed their traffic.
var ErrNoNetwork = errors.New("this sandbox was created before network rules existed; recreate it")

// Attach starts a sandbox's resolver and makes its gateway password available to
// microsandbox, which reads it from Studio's environment when the VM starts.
func (g *Gateway) Attach(sb store.Sandbox) (runtime.Egress, error) {
	if sb.DNSPort == 0 {
		return runtime.Egress{}, ErrNoNetwork
	}
	if err := g.Resolvers.Start(sb.ID, sb.DNSPort, g.dnsHooks(sb)); err != nil {
		return runtime.Egress{}, fmt.Errorf("sandbox resolver: %w", err)
	}
	env := PasswordEnv(sb.ID)
	if err := os.Setenv(env, Password(g.Key, sb.ID)); err != nil {
		return runtime.Egress{}, err
	}
	return runtime.Egress{
		Nameserver:  net.JoinHostPort("127.0.0.1", strconv.Itoa(sb.DNSPort)),
		Proxy:       g.Addr,
		User:        sb.ID,
		PasswordEnv: env,
	}, nil
}

// Detach stops the resolver of a deleted sandbox and forgets its connections.
func (g *Gateway) Detach(sandboxID string) {
	g.Resolvers.Stop(sandboxID)
	os.Unsetenv(PasswordEnv(sandboxID))
	g.Conns.Forget(sandboxID)
	g.Records.Forget(sandboxID)
}

// Password returns the SOCKS5 password of a sandbox.
func Password(key []byte, sandboxID string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("socks5:" + sandboxID))
	return hex.EncodeToString(m.Sum(nil))
}

// PasswordEnv names the environment variable microsandbox reads a sandbox's SOCKS5
// password from. It must be set in Studio's environment whenever a sandbox is created or
// started.
func PasswordEnv(sandboxID string) string { return "STUDIO_GW_" + strings.ToUpper(sandboxID) }

// Serve accepts connections until l is closed. Any other failure to accept, such as running out
// of file descriptors, is waited out as net/http does: from 5 ms, doubling up to a second, and
// logged once per streak, so the gateway never stops for good while Studio runs.
func (g *Gateway) Serve(l net.Listener) error {
	var delay time.Duration
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			if delay == 0 {
				delay = 5 * time.Millisecond
				g.Log.Warn("gateway: accepting a connection failed; trying again", "err", err)
			} else {
				delay = min(2*delay, time.Second)
			}
			time.Sleep(delay)
			continue
		}
		if delay != 0 {
			g.Log.Info("gateway: accepting connections again")
			delay = 0
		}
		go g.handle(c)
	}
}

// socksOpen and socksFailed are the replies to a CONNECT: the connection is open, or the
// gateway can't take it (a general failure).
var (
	socksOpen   = []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	socksFailed = []byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0}
)

// Sniff timeouts: web ports always speak first; on other ports a server may speak first
// (SSH, SMTP), so wait only briefly, and barely at all when DNS already gave a name.
const (
	sniffWeb   = 5 * time.Second
	sniffNamed = 300 * time.Millisecond
	sniffOther = time.Second
)

func (g *Gateway) handle(c net.Conn) {
	defer c.Close()
	br := bufio.NewReaderSize(c, peekSize)
	c.SetDeadline(time.Now().Add(10 * time.Second))
	sb, target, err := g.handshake(c, br)
	if err != nil {
		g.Log.Debug("socks handshake", "remote", c.RemoteAddr(), "err", err)
		return
	}
	release, ok := g.admit(sb.ID)
	if !ok {
		_, _ = c.Write(socksFailed)
		host := target.domain
		if host == "" {
			host = target.addr.String()
		}
		entry := g.Conns.add(sb.ID, Conn{Host: host, Port: int(target.port), Address: target.String(), Source: "socks"})
		g.Conns.finish(entry, VerdictFailed, "", "too many connections open", 0, 0)
		return
	}
	defer release()
	if _, err := c.Write(socksOpen); err != nil {
		return
	}
	c.SetDeadline(time.Time{})

	host, source := target.domain, "socks"
	if host == "" {
		host, source = target.addr.String(), "ip"
		if names := g.lookupNames(sb.ID); names != nil {
			if name, ok := names.Lookup(target.addr); ok && validHost(name) {
				host, source = name, "dns"
			}
		}
	}
	timeout := sniffOther
	switch {
	case target.port == 80 || target.port == 443:
		timeout = sniffWeb
	case source != "ip":
		timeout = sniffNamed
	}
	name, proto := sniff(c, br, timeout)
	if name = policy.Normalize(name); validHost(name) {
		host, source = name, proto
	}
	host = standsFor(host)
	port := int(target.port)
	entry := g.Conns.add(sb.ID, Conn{Host: host, Port: port, Address: target.String(), Source: source})
	verdict, ruleID, problem := VerdictFailed, "", ""
	var sent, received int64
	defer func() { g.Conns.finish(entry, verdict, ruleID, problem, sent, received) }()

	// A login window's browser takes a branch of its own, before Studio's services: it reaches
	// none of them (login.go).
	if sb.Kind == store.SandboxKindMCPLogin {
		verdict, ruleID, problem, sent, received = g.serveLogin(c, br, entry, sb, host, port, proto)
		return
	}
	if isVirtual(host) && !isHost(host) {
		verdict, sent, received, problem = g.serveVirtual(c, br, entry, sb, host, proto)
		return
	}

	var turn uint64
	if g.Turns != nil {
		turn = g.Turns(sb) // before the decider: a change in between ends the connection early, never late
	}
	decider := g.decider(sb)
	terminal := g.terminalOnly(sb)
	if terminal && policy.ClaudeRefused(host) {
		verdict, problem = VerdictDenied, "claude.ai connectors are off for terminal-only teammates"
		g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("Sandbox Studio keeps claude.ai's connectors off in this computer: they would reach your account's services past Studio. Add MCP servers in Studio instead (%s).", host))
		return
	}
	// A browser VM's HTTPS is always terminated, whatever rule allows it: the browser trusts the
	// environment's CA, and its requests are checked one by one (docs/network.md).
	browserTLS := sb.Kind == store.SandboxKindBrowser && proto == "tls"
	rule, err := g.Policy.Decide(context.Background(), g.brokerRequest(sb, policy.Request{
		EnvironmentID: decider.EnvironmentID, SandboxID: decider.ID, SandboxName: decider.Name, Host: host, Port: port,
		Browser: sb.Kind == store.SandboxKindBrowser, Deferred: browserTLS,
		// A system VM reaches only the hosts its kind needs, and nobody is asked (store/system.go).
		Allowed: policy.SystemHosts(sb.Kind),
		// A template build's VM reaches what its own steps download without asking, and so
		// does a computer Claude Code's install and sign-in.
		Preapproved: g.preapproved(sb, terminal),
		Unasked:     g.updating(sb) != "",
	}))
	ruleID = rule.ID
	// Without a rule, a browser VM's HTTPS is not held here: its requests are decided one by one
	// once the connection is terminated (decideRequest).
	if browserTLS && errors.Is(err, policy.ErrPerRequest) {
		err = nil
	}
	switch {
	case errors.Is(err, policy.ErrUpdating):
		verdict, problem = VerdictUndecided, "Studio was updating a coding agent, and asks nothing meanwhile"
		g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("Sandbox Studio is updating a coding agent in this computer and doesn't ask about connections to %s:%d meanwhile. Try again in a few minutes.", host, port))
		return
	case errors.Is(err, policy.ErrNotAsked):
		verdict = VerdictUndecided
		g.refuse(c, br, sb.EnvironmentID, host, proto, notAsked(err).Refusal(fmt.Sprintf("A connection to %s:%d", host, port))+".")
		return
	case errors.Is(err, policy.ErrUndecided):
		verdict = VerdictUndecided
		g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("Connections to %s:%d are waiting for approval in Sandbox Studio. Retry once the user has allowed them.", host, port)+retryHint(err))
		return
	case errors.Is(err, policy.ErrDismissed):
		verdict = VerdictDenied
		g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("The user dismissed the request to connect to %s:%d.", host, port))
		return
	case errors.Is(err, policy.ErrDenied):
		verdict = VerdictDenied
		g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("The user denied the request to connect to %s:%d.", host, port))
		return
	case errors.Is(err, policy.ErrTracker):
		verdict, problem = VerdictDenied, "tracker"
		g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("%s is on the tracker list that Sandbox Studio blocks in browsers. A network rule that allows it lets the browser through.", host))
		return
	case errors.Is(err, store.ErrTooManyAsks):
		verdict, problem = VerdictUndecided, "too many requests wait for approval"
		g.refuse(c, br, sb.EnvironmentID, host, proto, tooManyAsks(fmt.Sprintf("connecting to %s:%d", host, port)))
		return
	case errors.Is(err, policy.ErrScan):
		// Refused at once, without a card: the scan's card counts it (policy/scan.go).
		verdict, problem = VerdictDenied, "part of a scan"
		if se := (*policy.ScanError)(nil); errors.As(err, &se) {
			problem = "part of a scan of " + se.Scan.What()
		}
		g.refuse(c, br, sb.EnvironmentID, host, proto, err.Error())
		return
	case err != nil:
		problem = err.Error()
		g.Log.Error("network policy", "sandbox", sb.ID, "host", host, "err", err)
		return
	case rule.Action == store.ActionDeny:
		verdict = VerdictDenied
		g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("Connections to %s:%d are blocked by a Sandbox Studio network rule.", host, port))
		return
	case rule.Action == store.ActionCaddy && g.Caddy == nil:
		problem = "caddy rules are not available"
		return
	}

	all, err := g.bindings(decider)
	if err != nil {
		problem = err.Error()
		g.Log.Error("secrets", "sandbox", sb.ID, "err", err)
		return
	}
	web := proto == "tls" || proto == "http"
	handled := rule.Action == store.ActionProxy || rule.Action == store.ActionCaddy || browserTLS
	// A request-level rule for an allowed host needs the requests, so the connection is
	// terminated. One whose requests can't be read, as its first bytes aren't HTTP or TLS, can't
	// be checked and doesn't go through: it would pass the rule by not looking like web traffic.
	curated := rule.Origin == store.OriginCurated
	checked := rule.Action == store.ActionAllow && g.Policy.Terminates(context.Background(), policy.Request{
		EnvironmentID: decider.EnvironmentID, SandboxID: decider.ID, Host: host, Port: port, Browser: sb.Kind == store.SandboxKindBrowser, Curated: curated,
	})
	// A terminal-only teammate's sign-in travels to Anthropic's hosts: those connections, once
	// allowed, are spliced, so the gateway never sees it (policy.ClaudeTunnelled). Where the
	// user asked for the requests to be read, by a proxy or Caddy rule, a rule that names
	// methods or paths, or the AI reviewer, they can't be and the connection is refused rather
	// than passed unread.
	tunnel := terminal && policy.ClaudeTunnelled(host) && rule.Action != store.ActionDeny
	if tunnel && (handled || checked || rule.Origin == store.OriginReviewer) {
		verdict, problem = VerdictDenied, "Anthropic's hosts are tunnelled for terminal-only teammates; this one's requests would be read"
		g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("Sandbox Studio can't look inside this computer's connections to %s, as Claude Code's sign-in travels in them, "+
			"but a network rule or the AI reviewer would have their requests read. Allow the host with a plain rule to let them through unread.", host))
		return
	}
	if bound, _ := boundTo(all, host); !tunnel && (handled || checked || len(bound) > 0 && web) {
		if !web {
			problem = rule.Action + " rules only handle HTTP and TLS connections"
			if checked {
				problem = "this host's requests are checked, which only works on HTTP and TLS connections"
			}
			return
		}
		if proto == "tls" && g.CA == nil {
			problem = "no CA to intercept TLS with"
			return
		}
		var caddy *caddyrule.Compiled
		if rule.Action == store.ActionCaddy {
			compiled, err := g.Caddy.Ensure(rule)
			if err != nil {
				problem = "caddy rule: " + err.Error()
				g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("The Sandbox Studio Caddy rule for %s doesn't work: %v", host, err))
				return
			}
			caddy = &compiled
		}
		var gate func(*http.Request) string
		switch {
		case browserTLS:
			gate = func(r *http.Request) string { return g.decideRequest(r, decider, host, port, all) }
		case rule.Action == store.ActionProxy || checked:
			gate = func(r *http.Request) string { return g.ruleRequest(r, decider, host, port, curated) }
		}
		// The format guard: a terminal-only computer's request that carries what looks like
		// Claude Code's sign-in to a host that isn't Anthropic's is held (internal/claudesub).
		if terminal && g.ClaudeGuard != nil {
			rest := gate
			gate = func(r *http.Request) string {
				if msg := g.ClaudeGuard(r, sb, host); msg != "" {
					return msg
				}
				if rest != nil {
					return rest(r)
				}
				return ""
			}
		}
		g.Conns.opened(entry, ruleID, true)
		verdict = VerdictAllowed
		answered := func(path string, status int, h http.Header, names []string) {
			if status == http.StatusUnauthorized && g.Rejected != nil {
				g.Rejected(decider, host, names)
			}
			if g.Answered != nil {
				g.Answered(decider, host, path, status, h)
			}
		}
		var auth *browserAuth
		if browserTLS && caddy == nil {
			auth = g.browserAuth(sb, decider, host)
		}
		var stale func() bool
		if browserTLS && g.Turns != nil {
			stale = func() bool { return g.Turns(sb) != turn }
		}
		sent, received, problem = g.intercept(c, br, sb.EnvironmentID, host, port, proto == "tls", rule, all, caddy, gate, stale, answered, auth, recordTo{g.Records, sb.ID, entry.ID}, nil)
		return
	}

	// Dial the name, not the address the sandbox picked: a sandbox can't get a connection
	// to one host approved by naming another in its SNI or Host header.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	up, err := g.upstreamDialer(sb.EnvironmentID)(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	cancel()
	if err != nil {
		problem = err.Error()
		// A port of this computer the environment didn't open: say so, rather than hang up
		// on a client that then reports only a dropped connection.
		var closed HostPortError
		if errors.As(err, &closed) {
			g.refuse(c, br, sb.EnvironmentID, host, proto, fmt.Sprintf("Port %d of the computer Sandbox Studio runs on is not open to sandboxes. The user opens it in Sandbox Studio's Settings → Ports and LAN.", closed.Port))
		}
		return
	}
	defer up.Close()
	g.Conns.opened(entry, ruleID, false)
	verdict = VerdictAllowed
	sent, received = splice(c, br, up)
}

// browserAuth returns the browser logins a connection of browser VM sb to host may send,
// decided by decider.
func (g *Gateway) browserAuth(sb, decider store.Sandbox, host string) *browserAuth {
	auth := &browserAuth{agent: decider.ID != sb.ID}
	if g.SignIn != nil {
		auth.signIn = func(ask *BasicAsk) { g.SignIn(sb, host, ask) }
	}
	if g.BrowserLogins != nil && sb.TeammateID != "" {
		logins, err := g.BrowserLogins(context.Background(), sb.EnvironmentID, sb.TeammateID)
		if err != nil {
			g.Log.Error("browser logins", "sandbox", sb.ID, "err", err)
		}
		auth.logins = logins
	}
	return auth
}

// terminalOnly reports whether computer sb's teammate is terminal only (ClaudeCode).
func (g *Gateway) terminalOnly(sb store.Sandbox) bool {
	if g.ClaudeCode == nil || sb.Kind != "" {
		return false
	}
	_, terminal := g.ClaudeCode(context.Background(), sb)
	return terminal
}

// preapproved are the hosts sb reaches on ports 80 and 443 without asking: a template build's
// downloads, or Claude Code's install, and for a terminal-only teammate its sign-in host.
func (g *Gateway) preapproved(sb store.Sandbox, terminal bool) []string {
	if hosts := policy.BuildHosts(sb); hosts != nil {
		return hosts
	}
	var hosts []string
	if h := g.updating(sb); h != "" {
		hosts = policy.HarnessHosts(h)
	}
	if g.ClaudeCode == nil || sb.Kind != "" {
		return hosts
	}
	if runs, _ := g.ClaudeCode(context.Background(), sb); !runs && !terminal {
		return hosts
	}
	return append(hosts, policy.ClaudeCodeHosts(terminal, g.ClaudeInstalling != nil && g.ClaudeInstalling(sb.ID))...)
}

// updating is the coding agent Studio updates by itself in computer sb now, or "" (Updating).
func (g *Gateway) updating(sb store.Sandbox) string {
	if g.Updating == nil || sb.Kind != "" {
		return ""
	}
	return g.Updating(sb.ID)
}

// brokerRequest adds to req what an MCP broker VM's connections are decided with: no security
// level, the name of its server on the cards, and the registry hosts of its install while that
// runs. req is unchanged for any other sandbox.
func (g *Gateway) brokerRequest(sb store.Sandbox, req policy.Request) policy.Request {
	if sb.Kind != store.SandboxKindMCPBroker {
		return req
	}
	req.NoLevel, req.Preapproved = true, nil
	if g.Broker != nil {
		req.SandboxName, req.Preapproved = g.Broker(context.Background(), sb)
	}
	return req
}

// decider returns the sandbox whose rules decide sb's connections: sb itself, unless the
// Driver names another sandbox of the same environment.
func (g *Gateway) decider(sb store.Sandbox) store.Sandbox {
	if g.Driver != nil {
		if d := g.Driver(context.Background(), sb); d.EnvironmentID == sb.EnvironmentID {
			return d
		}
	}
	return sb
}

// standsFor returns the host that a name a sandbox connects to stands for. A name under
// lan.studio.internal stands for the local network address it spells, which rules, approvals and
// the log name; any other name stands for itself. An intercepted connection is decided as the
// address but still serves the name: its Host header and its certificate name it.
func standsFor(name string) string {
	if ip, ok := dnsproxy.LANAddr(name); ok {
		return ip.String()
	}
	return name
}

// Names maps addresses a sandbox resolved back to the names it asked for.
type Names interface {
	Lookup(netip.Addr) (string, bool)
}

func (g *Gateway) lookupNames(sandboxID string) Names {
	if g.names != nil {
		return g.names(sandboxID)
	}
	return g.Resolvers.Names(sandboxID)
}

// splice copies both ways until both directions are done, passing on half-closes.
// Bytes the gateway peeked at are still in br and go upstream first.
func splice(c net.Conn, br io.Reader, up net.Conn) (sent, received int64) {
	done := make(chan int64)
	go func() {
		n, _ := io.Copy(up, br)
		closeWrite(up)
		done <- n
	}()
	received, _ = io.Copy(c, up)
	closeWrite(c)
	return <-done, received
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	} else {
		c.Close()
	}
}

func (g *Gateway) bindings(sb store.Sandbox) ([]secrets.Binding, error) {
	if g.Secrets == nil {
		return nil, nil
	}
	return g.Secrets.Bindings(context.Background(), sb)
}

// refuse tells an HTTP or TLS client why its request failed. Other protocols only see the
// connection close.
func (g *Gateway) refuse(c net.Conn, br *bufio.Reader, envID, host, proto, msg string) {
	if proto == "tls" && g.CA != nil {
		g.refuseTLS(c, br, envID, host, msg)
		return
	}
	if proto != "http" {
		return
	}
	msg += "\n"
	fmt.Fprintf(c, "HTTP/1.1 403 Forbidden\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\nX-Sandbox-Studio: refused\r\n\r\n%s", len(msg), msg)
}

// --- SOCKS5 (RFC 1928, RFC 1929) -------------------------------------------------------

type socksTarget struct {
	domain string     // set for ATYP domain
	addr   netip.Addr // set for ATYP IPv4/IPv6
	port   uint16
}

func (t socksTarget) String() string {
	if t.domain != "" {
		return net.JoinHostPort(t.domain, strconv.Itoa(int(t.port)))
	}
	return netip.AddrPortFrom(t.addr, t.port).String()
}

var errAuth = errors.New("authentication failed")

// handshake authenticates the sandbox and reads its CONNECT request. On success the client
// waits for the reply to the CONNECT, which handle sends: socksOpen once it may start sending.
func (g *Gateway) handshake(c net.Conn, br *bufio.Reader) (store.Sandbox, socksTarget, error) {
	var sb store.Sandbox
	var t socksTarget
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(br, hdr); err != nil || hdr[0] != 5 {
		return sb, t, fmt.Errorf("not SOCKS5: %v", err)
	}
	offered := make([]byte, hdr[1])
	if _, err := io.ReadFull(br, offered); err != nil {
		return sb, t, err
	}
	if !strings.ContainsRune(string(offered), 2) {
		_, _ = c.Write([]byte{5, 0xff})
		return sb, t, errors.New("client does not offer user/password authentication")
	}
	if _, err := c.Write([]byte{5, 2}); err != nil {
		return sb, t, err
	}

	user, pass, err := readCredentials(br)
	if err != nil {
		return sb, t, err
	}
	want := Password(g.Key, user)
	if !hmac.Equal([]byte(pass), []byte(want)) {
		_, _ = c.Write([]byte{1, 1})
		return sb, t, errAuth
	}
	if sb, err = g.Sandbox(context.Background(), user); err != nil {
		_, _ = c.Write([]byte{1, 1})
		return sb, t, fmt.Errorf("sandbox %q: %w", user, err)
	}
	if _, err := c.Write([]byte{1, 0}); err != nil {
		return sb, t, err
	}

	req := make([]byte, 4)
	if _, err := io.ReadFull(br, req); err != nil {
		return sb, t, err
	}
	if req[0] != 5 || req[1] != 1 { // CONNECT only
		_, _ = c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
		return sb, t, fmt.Errorf("unsupported command %d", req[1])
	}
	switch req[3] {
	case 1, 4:
		ip := make([]byte, map[byte]int{1: 4, 4: 16}[req[3]])
		if _, err := io.ReadFull(br, ip); err != nil {
			return sb, t, err
		}
		t.addr, _ = netip.AddrFromSlice(ip)
		t.addr = t.addr.Unmap()
	case 3:
		n, err := br.ReadByte()
		if err != nil {
			return sb, t, err
		}
		name := make([]byte, n)
		if _, err := io.ReadFull(br, name); err != nil {
			return sb, t, err
		}
		if t.domain = clientHost(string(name)); t.domain == "" {
			_, _ = c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0})
			return sb, t, fmt.Errorf("invalid destination %q", name)
		}
		if ip, err := netip.ParseAddr(t.domain); err == nil {
			t.domain, t.addr = "", ip.Unmap()
		}
	default:
		_, _ = c.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return sb, t, fmt.Errorf("unsupported address type %d", req[3])
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(br, port); err != nil {
		return sb, t, err
	}
	t.port = binary.BigEndian.Uint16(port)
	return sb, t, nil
}

func readCredentials(br *bufio.Reader) (user, pass string, err error) {
	read := func() (string, error) {
		n, err := br.ReadByte()
		if err != nil {
			return "", err
		}
		b := make([]byte, n)
		_, err = io.ReadFull(br, b)
		return string(b), err
	}
	if v, err := br.ReadByte(); err != nil || v != 1 {
		return "", "", fmt.Errorf("bad auth version: %v", err)
	}
	if user, err = read(); err != nil {
		return "", "", err
	}
	pass, err = read()
	return user, pass, err
}

// --- dialing ---------------------------------------------------------------------------

// publicDialer only connects to public addresses. Names are resolved on the host, so
// without this a sandbox could reach the host's loopback services (Studio's own API) or
// the LAN through any approved name that resolves there.
var publicDialer = &net.Dialer{Timeout: 15 * time.Second, Control: checkPublic}

// DialPublic connects to public addresses only, for Studio's own calls: a login refresh, a
// provider's models, a forge.
func DialPublic(ctx context.Context, network, addr string) (net.Conn, error) {
	return publicDialer.DialContext(ctx, network, addr)
}

// guestDialer is publicDialer for a sandbox's connections: not to this computer's own
// addresses either.
var guestDialer = &net.Dialer{Timeout: 15 * time.Second, Control: checkGuest}

// DialGuest connects the way the gateway does for a sandbox: to public addresses that aren't
// this computer's.
func DialGuest(ctx context.Context, network, addr string) (net.Conn, error) {
	return guestDialer.DialContext(ctx, network, addr)
}

// public reports whether ip is on the public Internet (policy.Public).
func public(ip netip.Addr) bool { return policy.Public(ip) }
