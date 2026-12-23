// Package remote is Studio's remote access (docs/remote-access.md): a second listener, TLS
// only, on the private addresses the owner ticks, for phones and other computers paired from
// the host. It has its own handler chain: Guard checks the Host and Origin, the device check
// takes only a paired device's cookie, and Tiers refuses a device what only the host may do.
// The loopback listener stays as it is.
package remote

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	// settingsKey stores Settings as JSON.
	settingsKey = "remote-access"
	// namesKey stores the router's names the listener has used, as a JSON list, latest first:
	// a DHCP lease without a search domain hides the router's name from discover, while the
	// router still resolves it and paired devices still open it.
	namesKey = "remote-access-names"
	// maxKnownNames bounds the router's names kept.
	maxKnownNames = 8
	// forgetAfter is how many lookups in a row must send a kept name to another computer
	// before it is forgotten.
	forgetAfter = 3
	// lookupWithin bounds the lookups of one round of the listener's names, all told.
	lookupWithin = 3 * time.Second
	// watchEvery is how often the listener reads the interfaces' addresses again: a new
	// DHCP lease rebinds it and issues a new leaf.
	watchEvery = 30 * time.Second
	// resolveEvery is how often the router's name is looked up again while nothing changes.
	resolveEvery = 10 * time.Minute
	// caAAD binds the sealed CA key to its use.
	caAAD = "remote-ca/v1"
)

// Settings are what the owner chose. With no network ticked, remote access is off.
type Settings struct {
	Networks []Network `json:"networks" doc:"The networks to listen on, each an interface with its subnet when it was ticked; none is off"`
	Port     int       `json:"port,omitempty" doc:"The port; 0 is -addr's port + 3"`
	Name     string    `json:"name,omitempty" doc:"The name devices use; empty is the router's name for this computer when it has one, else <hostname>.local"`
}

// Network is a ticked network: an interface, and its subnet when it was ticked. The listener
// binds the interface's addresses in that subnet only. When the interface joins another
// network, such as a café's Wi-Fi, Studio doesn't listen there until that one is ticked too.
type Network struct {
	Interface string `json:"interface" doc:"The interface's name, such as wlp4s0 or en0"`
	Subnet    string `json:"subnet" doc:"Its network when ticked, as address/prefix, such as 192.168.178.0/24"`
}

// prefix is n's subnet. An entry without a valid IPv4 subnet, which no build writes, counts
// as unticked.
func (n Network) prefix() (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(n.Subnet)
	if err != nil || !p.Addr().Is4() || n.Interface == "" {
		return netip.Prefix{}, false
	}
	return p.Masked(), true
}

// ticked reports whether the network subnet on the interface named iface is ticked.
func (set Settings) ticked(iface, subnet string) bool {
	return slices.ContainsFunc(set.Networks, func(n Network) bool {
		p, ok := n.prefix()
		return ok && n.Interface == iface && p.String() == subnet
	})
}

// on reports whether a network is ticked.
func (set Settings) on() bool {
	return slices.ContainsFunc(set.Networks, func(n Network) bool { _, ok := n.prefix(); return ok })
}

// describeNetworks names the ticked networks, for the doctor.
func (set Settings) describeNetworks() string {
	var out []string
	for _, n := range set.Networks {
		if p, ok := n.prefix(); ok {
			out = append(out, n.Interface+" "+p.String())
		}
	}
	return strings.Join(out, ", ")
}

// Sealer encrypts the CA's key at rest: the secrets vault.
type Sealer interface {
	Seal(plaintext, aad []byte) []byte
	Unseal(sealed, aad []byte) ([]byte, error)
}

// Server is the remote listener with its devices and pairings.
type Server struct {
	Store  *store.Store
	Sealer Sealer
	Bus    *events.Bus
	Log    *slog.Logger
	// DefaultPort is the port when none is set: -addr's port + 3.
	DefaultPort int
	// Reserved are ports the listener must not take: Studio's own.
	Reserved []int
	// Off keeps the listener closed for this run, whatever the settings say (-remote=off).
	Off bool
	// Interfaces lists the interfaces; nil lists the host's (HostInterfaces).
	Interfaces func(bindable func(netip.Addr) bool) ([]Interface, error)
	// CanBind says which addresses the listener may bind; nil is Bindable. The e2e build adds
	// a loopback address.
	CanBind func(netip.Addr) bool
	// PairRequests is how many requests a minute one address may send to pair; 0 is the
	// default. The e2e build raises it: its phones share an address.
	PairRequests int
	// Lookup resolves a name; nil uses the system's resolver.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// Discover finds the hostname and the network's DNS domains; nil uses Hostname and
	// DNSDomains.
	Discover func(ctx context.Context) (host string, domains []string)

	// Apps are the apps devices may open, each on a port of its own (apps.go). Nil has none.
	Apps Apps
	// FirstAppPort is the first of the AppPortCount ports apps get; 0 is DefaultPort + 19, 7900.
	FirstAppPort int
	// DialPreview connects to a port of a computer for a preview on a device (previews.go), and
	// CountPreview counts its answers. FirstPreviewPort is the first of the PreviewPortCount ports
	// previews get; 0 is DefaultPort + 10019, 17900.
	DialPreview      func(ctx context.Context, sandboxID string, port int) (net.Conn, error)
	CountPreview     func(sandboxID string, port, status int)
	FirstPreviewPort int

	// Devices are the paired devices; New gives them the store, bus and log.
	Devices  Devices
	Pairings Pairings

	applyMu  sync.Mutex // one apply at a time
	updateMu sync.Mutex // one change of the settings or the CA at a time: two would each make a CA

	mu         sync.Mutex
	handler    http.Handler
	settings   Settings
	offline    *int // days devices keep offline copies (offline.go); nil before it is loaded
	ca         *CA
	leaf       *tls.Certificate
	own        ownCert  // the owner's own certificate, served for its names (owncert.go)
	names      []string // the listener's names, the one devices should use first: the leaf's and the own certificate's
	ownReach   []string // the own certificate's names that resolve to an address the listener binds
	port       int
	routerName string // the router's name for the host when one resolves, used or not
	// routerAlso are the router's other names for the host that still resolve to the
	// listener's addresses: ones it used before, served beside routerName.
	routerAlso []string
	// knownNames are the router's names the listener has used, latest first (namesKey).
	knownNames []string
	// knownMisses counts, per kept name, the lookups in a row that sent it to another
	// computer.
	knownMisses map[string]int
	// applied: the listener was brought in line with the settings once; applying counts the
	// applies under way. Until the one and during the other, Unticked says nothing, so Home
	// doesn't flash its notice while the listener rebinds.
	applied  bool
	applying int
	// published: something was published since the last apply ended.
	published atomic.Bool
	// localElsewhere: <hostname>.local resolves, here, only to addresses the listener doesn't
	// bind, such as a Docker bridge's that Avahi announces; it isn't the name devices use then.
	localElsewhere bool
	hostname       string
	domains        []string
	resolvedAt     time.Time
	resolvedOn     string                      // the addresses and settings the names were found for
	listeners      map[string]*trackedListener // by address:port
	problems       map[string]string           // by address:port: why it doesn't listen
	srv            *http.Server
	pairs          *limiter
	appPorts       map[string]*appPort    // by address:port
	appProblems    map[string]string      // by app: why devices don't reach it
	previewsOn     bool                   // devices may open previews (previews.go)
	previews       map[string]openPreview // by app: the previews devices have open
	// byName: devices reach Studio by its names only, as its addresses are the apps' (apps.go).
	byName bool
	kick   chan struct{} // AppsChanged: apply again now
	door   appDoor
	// listenHook opens a socket in tests, after listen's own checks.
	listenHook func(addrPort string) (net.Listener, error)
}

// New returns remote access on st, its CA's key sealed by sealer. It is off until Run starts it
// and the settings tick an interface.
func New(st *store.Store, sealer Sealer, bus *events.Bus, log *slog.Logger) *Server {
	return &Server{Store: st, Sealer: sealer, Bus: bus, Log: log, Devices: Devices{Store: st, Bus: bus, Log: log}, kick: make(chan struct{}, 1)}
}

func (s *Server) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Server) canBind(a netip.Addr) bool {
	if s.CanBind != nil {
		return s.CanBind(a)
	}
	return Bindable(a)
}

// Run loads the settings and the CA, starts listening if remote access is on, and watches
// the interfaces until ctx ends; then it closes the listener. app is the mux both listeners
// share; tier names the tier of a request's route.
func (s *Server) Run(ctx context.Context, app http.Handler, tier func(*http.Request) Tier) error {
	s.mu.Lock()
	s.handler = s.nameOnly(Guard(s.Hosts, s.deviceCheck(Tiers(tier, app))))
	s.srv = &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
		ErrorLog:          slog.NewLogLogger(s.logger().Handler(), slog.LevelDebug),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
		// HTTP/1.1 only, as on loopback: WebSockets upgrade the way coder/websocket expects.
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
	s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		if ctx.Err() != nil {
			return nil // Studio stopped while it loaded: not an error, as below.
		}
		return err
	}
	s.apply(ctx)
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.closeAll()
			shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := s.srv.Shutdown(shutdown); err != nil {
				s.logger().Warn("remote access: requests still running when Studio stopped", "err", err)
			}
			return nil
		case <-t.C:
			s.apply(ctx)
		case <-s.kick:
			s.apply(ctx)
		}
	}
}

// Refresh reads the interfaces again now, rather than at the next check.
func (s *Server) Refresh(ctx context.Context) { s.apply(ctx) }

type connKey struct{}

func connFrom(ctx context.Context) net.Conn {
	c, _ := ctx.Value(connKey{}).(net.Conn)
	return c
}

// load reads the settings and the CA. It holds updateMu: a change made while it reads, such as
// turning remote access on as Studio starts, would be undone by what it read before.
func (s *Server) load(ctx context.Context) error {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	var set Settings
	if raw, err := s.Store.Setting(ctx, settingsKey); err == nil {
		if err := json.Unmarshal(raw, &set); err != nil {
			s.logger().Warn("remote access: unreadable settings; it stays off", "err", err)
			set = Settings{}
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	// A tick without a subnet, which no build writes, is no tick: Studio can't tell which
	// network it meant.
	set.Networks = slices.DeleteFunc(set.Networks, func(n Network) bool { _, ok := n.prefix(); return !ok })
	ca, err := s.loadCA(ctx)
	if err != nil {
		s.logger().Warn("remote access: can't read its CA; it stays off until a new one is made in Settings", "err", err)
	}
	var known []string
	if raw, err := s.Store.Setting(ctx, namesKey); err == nil {
		if err := json.Unmarshal(raw, &known); err != nil {
			s.logger().Warn("remote access: unreadable names it used; it starts over", "err", err)
			known = nil
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	s.mu.Lock()
	s.settings, s.ca, s.knownNames = set, ca, known
	s.mu.Unlock()
	if err := s.loadOffline(ctx); err != nil {
		return err
	}
	if err := s.loadPreviews(ctx); err != nil {
		return err
	}
	return s.loadOwnCert(ctx)
}

func (s *Server) loadCA(ctx context.Context) (*CA, error) {
	row, err := s.Store.RemoteCA(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	key, err := s.Sealer.Unseal(row.SealedKey, []byte(caAAD))
	if err != nil {
		return nil, err
	}
	return ParseCA(row.Cert, key, row.Suffix)
}

// makeCA makes and stores a new CA, which replaces the one before.
func (s *Server) makeCA(ctx context.Context, suffix string) (*CA, error) {
	host := s.discover(ctx).host
	ca, err := NewCA(host, suffix, time.Now())
	if err != nil {
		return nil, err
	}
	key, err := MarshalKey(ca.Key)
	if err != nil {
		return nil, err
	}
	if err := s.Store.SetRemoteCA(ctx, store.RemoteCA{Cert: ca.Cert.Raw, SealedKey: s.Sealer.Seal(key, []byte(caAAD)), Suffix: ca.Suffix, CreatedAt: time.Now()}); err != nil {
		return nil, err
	}
	return ca, nil
}

type discovery struct {
	host    string
	domains []string
}

func (s *Server) discover(ctx context.Context) discovery {
	if s.Discover != nil {
		h, d := s.Discover(ctx)
		return discovery{dnsLabel(h), cleanDomains(d)}
	}
	return discovery{Hostname(), DNSDomains(ctx)}
}

func (s *Server) lookup(ctx context.Context, host string) []netip.Addr {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.lookupNet(ctx, "ip4", host)
}

// lookupMany resolves names at once, within lookupWithin all told.
func (s *Server) lookupMany(ctx context.Context, names []string) map[string][]netip.Addr {
	ctx, cancel := context.WithTimeout(ctx, lookupWithin)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := map[string][]netip.Addr{}
	for _, n := range names {
		// A name asked twice, such as a kept router's name the network hands out again, is
		// looked up once: marking it again would wipe an answer already in.
		mu.Lock()
		_, seen := out[n]
		if !seen {
			out[n] = nil
		}
		mu.Unlock()
		if seen {
			continue
		}
		wg.Go(func() {
			got := s.lookup(ctx, n)
			mu.Lock()
			out[n] = got
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// hostAddrs are every IPv4 address of this computer's interfaces, bound or not.
func (s *Server) hostAddrs() []netip.Addr {
	list, err := s.interfaces()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, i := range list {
		for _, a := range i.Addrs {
			if ip, err := netip.ParseAddr(a); err == nil {
				out = append(out, ip)
			}
		}
	}
	return out
}

// lookup6 resolves host's IPv6 addresses, which the listener never binds: the doctor says so.
func (s *Server) lookup6(ctx context.Context, host string) []netip.Addr {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.lookupNet(ctx, "ip6", host)
}

func (s *Server) lookupNet(ctx context.Context, network, host string) []netip.Addr {
	var ips []netip.Addr
	if s.Lookup != nil {
		ips, _ = s.Lookup(ctx, host)
	} else {
		var err error
		if ips, err = net.DefaultResolver.LookupNetIP(ctx, network, host); err != nil {
			return nil
		}
	}
	var out []netip.Addr
	for _, ip := range ips {
		if ip = ip.Unmap(); ip.Is4() == (network == "ip4") {
			out = append(out, ip)
		}
	}
	return out
}

// interfaces lists the interfaces, real networks first.
func (s *Server) interfaces() ([]Interface, error) {
	if s.Interfaces != nil {
		list, err := s.Interfaces(s.canBind)
		SortInterfaces(list)
		return list, err
	}
	return HostInterfaces(s.canBind)
}

// wanted returns the addresses to bind: the bindable addresses in the ticked networks. An
// interface that moved to another network has none: its new network isn't ticked.
func (s *Server) wanted(set Settings) ([]netip.Addr, error) {
	if !set.on() {
		return nil, nil
	}
	list, err := s.interfaces()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, i := range list {
		for _, n := range i.Networks {
			if !set.ticked(i.Name, n.Subnet) {
				continue
			}
			for _, a := range n.Addrs {
				if ip, err := netip.ParseAddr(a); err == nil && s.canBind(ip) && !slices.Contains(out, ip) {
					out = append(out, ip)
				}
			}
		}
	}
	return out, nil
}

// apply brings the listener in line with the settings and the interfaces: it opens and
// closes sockets per address, and issues a new leaf when the names change or the leaf nears
// its end. It looks the names up before it takes applyMu, so a slow DNS server holds up no
// other apply; settings that changed meanwhile make it look again.
func (s *Server) apply(ctx context.Context) {
	s.mu.Lock()
	s.applying++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.applying--
		last := s.applying == 0
		s.mu.Unlock()
		// The pages hear of it again once no apply is under way: what they read during one,
		// such as Unticked, waits for its end.
		if last && s.published.Swap(false) {
			s.publishBus()
		}
	}()
	for range 3 {
		if s.applyOnce(ctx) {
			return
		}
	}
}

// applyOnce is one try of apply. It reports false when the settings, the CA or -remote=off
// changed while it looked the names up, and nothing was applied.
func (s *Server) applyOnce(ctx context.Context) bool {
	s.mu.Lock()
	set, ca, off, started := s.settings, s.ca, s.Off, s.srv != nil
	s.mu.Unlock()
	if !started {
		return true // Run applies the settings once it starts
	}
	if off || ca == nil || !set.on() {
		s.applyMu.Lock()
		defer s.applyMu.Unlock()
		s.closeAll()
		s.mu.Lock()
		s.applied = true
		s.mu.Unlock()
		return true
	}
	addrs, err := s.wanted(set)
	if err != nil {
		s.logger().Warn("remote access: list the network interfaces", "err", err)
		return true
	}
	now := time.Now()
	s.applyMu.Lock()
	s.refreshOwnCert(now)
	s.applyMu.Unlock()
	names, router := s.namesFor(ctx, set, ca, addrs, now)
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	s.mu.Lock()
	same := s.ca == ca && s.Off == off && reflect.DeepEqual(s.settings, set)
	s.mu.Unlock()
	if !same {
		return false
	}
	apps := s.deviceApps(ctx)
	// Studio's own leaf has the names its CA may sign for; the own certificate the rest.
	var leafNames []string
	for _, n := range names {
		if ca.Permits(n) {
			leafNames = append(leafNames, n)
		}
	}
	port := set.Port
	if port == 0 {
		port = s.DefaultPort
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	if len(addrs) == 0 {
		names = nil
	} else if needsLeaf(s.leaf, leafNames, now) {
		leaf, err := ca.Leaf(leafNames, now)
		if err != nil {
			s.logger().Warn("remote access: issue the listener's certificate", "names", leafNames, "err", err)
			s.closeAllLocked()
			s.problems = map[string]string{"": err.Error()}
			s.applied = true
			return true
		}
		s.leaf, changed = leaf, true
		s.logger().Info("remote access: new certificate", "names", leafNames, "until", leaf.Leaf.NotAfter.Format(time.DateOnly))
	}
	if !slices.Equal(s.names, names) || s.port != port || s.routerName != router {
		changed = true
	}
	s.names, s.port, s.routerName = names, port, router
	want := map[string]bool{}
	for _, a := range addrs {
		want[netip.AddrPortFrom(a, uint16(port)).String()] = true
	}
	for key, l := range s.listeners {
		if !want[key] {
			// What came in on it ends too: its pages, event streams and terminals.
			l.closeAll()
			delete(s.listeners, key)
			changed = true
			s.logger().Info("remote access: stopped listening", "addr", key)
		}
	}
	if s.listeners == nil {
		s.listeners = map[string]*trackedListener{}
	}
	problems := map[string]string{}
	for key := range want {
		if _, ok := s.listeners[key]; ok {
			continue
		}
		raw, err := s.listen(key)
		if err != nil {
			problems[key] = err.Error()
			continue
		}
		l := &trackedListener{Listener: raw, conns: map[*trackedConn]struct{}{}}
		s.listeners[key] = l
		changed = true
		s.logger().Info("remote access: listening", "url", "https://"+key)
		go func() {
			if err := s.srv.Serve(tls.NewListener(l, s.tlsConfig())); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				s.logger().Warn("remote access: listener stopped", "addr", key, "err", err)
			}
		}()
	}
	if !maps(problems, s.problems) {
		changed = true
	}
	if s.openAppsLocked(addrs, apps) {
		changed = true
	}
	s.problems = problems
	s.applied = true
	if changed {
		s.publish()
	}
	return true
}

func maps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// listen opens one socket. It refuses any address CanBind doesn't allow, the unspecified
// address above all: the listener never takes all interfaces, where a new one, such as a
// café's Wi-Fi or a Docker bridge, would pick it up unseen.
func (s *Server) listen(addrPort string) (net.Listener, error) {
	ap, err := netip.ParseAddrPort(addrPort)
	if err != nil {
		return nil, err
	}
	if ap.Addr().IsUnspecified() || !s.canBind(ap.Addr()) {
		return nil, fmt.Errorf("refusing to listen on %s: only private addresses", ap.Addr())
	}
	if slices.Contains(s.Reserved, int(ap.Port())) {
		return nil, fmt.Errorf("port %d is one of Studio's own", ap.Port())
	}
	if s.listenHook != nil {
		return s.listenHook(addrPort)
	}
	return net.Listen("tcp4", addrPort)
}

func (s *Server) tlsConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.leaf == nil {
				return nil, errors.New("remote access is off")
			}
			// A device that asks for a name of the owner's certificate gets it; any other name,
			// an address or none gets Studio's own leaf.
			if s.own.covers(hello.ServerName, time.Now()) {
				return s.own.cert, nil
			}
			return s.leaf, nil
		},
	}
}

// closeAll stops listening, and ends what devices have under way: turning remote access off
// closes their event streams and terminals too.
func (s *Server) closeAll() {
	s.mu.Lock()
	was := len(s.listeners) > 0
	if was || len(s.names) > 0 {
		s.publish()
	}
	s.closeAllLocked()
	s.mu.Unlock()
	if was {
		s.Devices.endAll()
	}
}

func (s *Server) closeAllLocked() {
	for key, l := range s.listeners {
		l.closeAll()
		delete(s.listeners, key)
		s.logger().Info("remote access: stopped listening", "addr", key)
	}
	s.closeAppsLocked()
	s.names, s.problems = nil, nil
}

// trackedListener is a socket of the listener with the connections it accepted, so that they
// close with it: a network that stops being ticked, or that the computer left, keeps nothing
// open, keep-alive connections and taken-over WebSockets included.
type trackedListener struct {
	net.Listener
	mu     sync.Mutex
	conns  map[*trackedConn]struct{}
	closed bool
}

func (l *trackedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		_ = c.Close()
		return nil, net.ErrClosed
	}
	tc := &trackedConn{Conn: c, l: l}
	l.conns[tc] = struct{}{}
	return tc, nil
}

// closeAll closes the socket and every connection it accepted.
func (l *trackedListener) closeAll() {
	l.mu.Lock()
	l.closed = true
	conns := make([]*trackedConn, 0, len(l.conns))
	for c := range l.conns {
		conns = append(conns, c)
	}
	l.mu.Unlock()
	_ = l.Close() // the socket alone: Close isn't overridden, so a server's Shutdown stays graceful
	for _, c := range conns {
		_ = c.Close()
	}
}

type trackedConn struct {
	net.Conn
	l    *trackedListener
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.l.mu.Lock()
		delete(c.l.conns, c)
		c.l.mu.Unlock()
	})
	return c.Conn.Close()
}

// namesFor finds the listener's names for addrs: the name devices use first, then the own
// certificate's names that resolve to addrs, the router's names, <hostname>.local, each
// address, and the own certificate's other names. A device needs no Studio CA for the own
// certificate's names, so those that lead here come before the leaf's. It also returns the
// router's name for the host when one resolves to addrs, whether the CA permits it or not.
//
// The router's name is <hostname>.<search domain>, for the domains the network hands out now,
// and every router's name the listener used before (knownNames) that still resolves to addrs:
// a lease without a search domain leaves the name devices paired on in place while the router
// still answers it. A known name is forgotten once it resolves to other addresses.
// <hostname>.local comes after the addresses when it resolves here to none of addrs only, as
// on a host whose Docker bridge Avahi announces: devices would be sent there.
func (s *Server) namesFor(ctx context.Context, set Settings, ca *CA, addrs []netip.Addr, now time.Time) ([]string, string) {
	s.mu.Lock()
	own := s.own
	s.mu.Unlock()
	exact := own.exactNames(now)
	key := fmt.Sprint(addrs, set.Name, exact)
	s.mu.Lock()
	fresh := s.resolvedOn == key && time.Since(s.resolvedAt) < resolveEvery && s.hostname != ""
	host, router, also, reach, localElsewhere := s.hostname, s.routerName, s.routerAlso, s.ownReach, s.localElsewhere
	known := slices.Clone(s.knownNames)
	s.mu.Unlock()
	if !fresh {
		d := s.discover(ctx)
		host, router, also, reach, localElsewhere = d.host, "", nil, nil, false
		// Every name at once, within lookupWithin all told: a router slow to answer holds up
		// the listener's names by that much at most.
		var ask []string
		if host != "" {
			for _, dom := range d.domains {
				ask = append(ask, host+"."+dom)
			}
		}
		if len(addrs) > 0 {
			ask = append(ask, known...)
			if host != "" {
				ask = append(ask, host+".local")
			}
		}
		ask = append(ask, exact...)
		got := s.lookupMany(ctx, ask)
		for _, dom := range d.domains {
			if name := host + "." + dom; host != "" && resolvesTo(got[name], addrs) {
				router = name
				break
			}
		}
		var keep []string
		if router != "" {
			keep = append(keep, router)
		}
		own := s.hostAddrs()
		misses := map[string]int{}
		s.mu.Lock()
		for k, v := range s.knownMisses {
			misses[k] = v
		}
		s.mu.Unlock()
		for _, n := range known {
			if n == router {
				delete(misses, n)
				continue
			}
			if len(addrs) == 0 {
				keep = append(keep, n) // not listening: nothing to tell
				continue
			}
			switch answer := got[n]; {
			case resolvesTo(answer, addrs):
				if router == "" {
					router = n
				} else {
					also = append(also, n)
				}
				keep = append(keep, n)
				delete(misses, n)
			case len(answer) == 0 || resolvesTo(answer, own):
				// Unanswered, or this computer on another network: it may lead here again, but
				// isn't served now.
				keep = append(keep, n)
				delete(misses, n)
			default:
				// It leads to another computer. Forgotten after forgetAfter such answers in a
				// row, as a router may hand out a stale answer once.
				if misses[n]++; misses[n] < forgetAfter {
					keep = append(keep, n)
				} else {
					delete(misses, n)
				}
			}
		}
		if len(keep) > maxKnownNames {
			keep = keep[:maxKnownNames]
		}
		if host != "" && len(addrs) > 0 {
			l := got[host+".local"]
			localElsewhere = len(l) > 0 && !resolvesTo(l, addrs)
		}
		for _, n := range exact {
			if resolvesTo(got[n], addrs) {
				reach = append(reach, n)
			}
		}
		if !slices.Equal(keep, known) {
			s.saveKnownNames(ctx, keep)
		}
		s.mu.Lock()
		s.hostname, s.domains, s.routerName, s.routerAlso, s.ownReach, s.localElsewhere = host, d.domains, router, also, reach, localElsewhere
		s.knownNames, s.knownMisses, s.resolvedOn, s.resolvedAt = keep, misses, key, time.Now()
		s.mu.Unlock()
	}
	var names []string
	add := func(n string) {
		n = strings.ToLower(n)
		if n != "" && (ca.Permits(n) || own.covers(n, now)) && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	add(set.Name)
	for _, n := range reach {
		add(n)
	}
	if router != "" {
		add(router)
	}
	for _, n := range also {
		add(n)
	}
	if host != "" && !localElsewhere {
		add(host + ".local")
	}
	for _, a := range addrs {
		add(a.String())
	}
	if host != "" && localElsewhere {
		add(host + ".local")
	}
	// The own certificate's other names: the Host check takes them, and the certificate's
	// holder is who controls where they lead.
	for _, n := range exact {
		add(n)
	}
	return names, router
}

// saveKnownNames keeps the router's names the listener used. A failed write costs only the
// memory of a name across a restart.
func (s *Server) saveKnownNames(ctx context.Context, names []string) {
	if s.Store == nil {
		return
	}
	raw, err := json.Marshal(names)
	if err == nil {
		err = s.Store.SetSetting(context.WithoutCancel(ctx), namesKey, raw)
	}
	if err != nil {
		s.logger().Warn("remote access: keep the router's names it used", "err", err)
	}
}

func resolvesTo(got, addrs []netip.Addr) bool {
	for _, a := range got {
		if slices.Contains(addrs, a.Unmap()) {
			return true
		}
	}
	return false
}

// Ports returns the ports remote access listens on, or would, as ":port", those of apps with
// them: the gateway reserves them, so no computer reaches the listener through a local network
// entry.
func (s *Server) Ports() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	port := s.settings.Port
	if port == 0 {
		port = s.DefaultPort
	}
	if port == 0 {
		return nil
	}
	out := []string{":" + strconv.Itoa(port)}
	for _, p := range s.appPorts {
		if a := ":" + strconv.Itoa(p.app.Port); !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// servedNamesLocked are the names the listener answers as Studio: not its addresses while apps
// have them.
func (s *Server) servedNamesLocked() []string {
	if !s.byName {
		return slices.Clone(s.names)
	}
	return slices.DeleteFunc(slices.Clone(s.names), isAddr)
}

// Hosts are the Host values the listener answers: each of the certificate's names with the
// port, and alone too on port 443.
func (s *Server) Hosts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.listeners) == 0 {
		return nil
	}
	var out []string
	for _, n := range s.servedNamesLocked() {
		out = append(out, net.JoinHostPort(n, strconv.Itoa(s.port)))
		if s.port == 443 {
			out = append(out, n)
		}
	}
	return out
}

// URL is the address devices open, by the name they should use; empty while off.
func (s *Server) URL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.urlLocked()
}

func (s *Server) urlLocked() string {
	if len(s.listeners) == 0 || len(s.names) == 0 {
		return ""
	}
	if s.port == 443 {
		return "https://" + s.names[0]
	}
	return "https://" + net.JoinHostPort(s.names[0], strconv.Itoa(s.port))
}

func (s *Server) publish() {
	s.published.Store(true)
	s.publishBus()
}

func (s *Server) publishBus() {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicRemote})
	}
}
