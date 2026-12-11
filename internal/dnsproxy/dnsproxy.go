// Package dnsproxy is the per-sandbox DNS resolver. Each sandbox's DNS goes to its own
// loopback port, so Studio knows which sandbox asked and can map addresses back to names.
package dnsproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/publicsuffix"
)

const (
	maxNames       = 4096
	maxMessage     = 65535
	maxUDPInFlight = 256
	maxTCPConns    = 64
	tcpIdleTimeout = 10 * time.Second
	// Clients keep connections and caches well beyond a record's TTL, so answers are
	// remembered for at least this long.
	minNameTTL = time.Hour
	// A withheld name's address is kept briefly by clients, so that a rule made for the name gives
	// it real answers soon, and is remembered much longer, for the clients that keep it anyway.
	withheldTTL     = 30
	withheldNameTTL = 30 * 24 * 60 * 60
	retryDelay      = 10 * time.Millisecond
	opCodeQuery     = dnsmessage.OpCode(0)
)

var (
	now               = time.Now
	upstreamTimeout   = 2 * time.Second
	resolvConfPath    = "/etc/resolv.conf"
	fallbackUpstreams = []string{"1.1.1.1:53", "9.9.9.9:53"}

	errMismatch = errors.New("upstream reply does not match the query")
)

// Names remembers which DNS name each answered address belongs to, for one sandbox.
// It is safe for concurrent use. The zero value is ready to use.
type Names struct {
	mu sync.Mutex
	m  map[netip.Addr]entry
}

type entry struct {
	name    string
	expires time.Time
}

// Lookup returns the name the sandbox looked up that resolved to ip.
func (n *Names) Lookup(ip netip.Addr) (string, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	e, ok := n.m[ip.Unmap()]
	if !ok || !now().Before(e.expires) {
		return "", false
	}
	return e.name, true
}

// put records that name resolved to ip, refreshing any earlier entry for ip.
func (n *Names) put(ip netip.Addr, name string, ttl uint32) {
	t := now()
	// Dual-stack sockets can hand back ::ffff:a.b.c.d, which must match the plain IPv4 key.
	ip = ip.Unmap()
	exp := t.Add(max(time.Duration(ttl)*time.Second, minNameTTL))

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.m == nil {
		n.m = make(map[netip.Addr]entry)
	}
	if _, ok := n.m[ip]; !ok && len(n.m) >= maxNames {
		n.evict(t)
	}
	n.m[ip] = entry{name: name, expires: exp}
}

// evict makes room for one entry: expired entries go first, then the one expiring soonest.
func (n *Names) evict(t time.Time) {
	for k, e := range n.m {
		if !t.Before(e.expires) {
			delete(n.m, k)
		}
	}
	if len(n.m) < maxNames {
		return
	}
	var victim netip.Addr
	var victimExp time.Time
	for k, e := range n.m {
		if !victim.IsValid() || e.expires.Before(victimExp) {
			victim, victimExp = k, e.expires
		}
	}
	delete(n.m, victim)
}

// Hooks decide how a server answers the names its sandbox asks for. A nil hook changes nothing.
type Hooks struct {
	// Deny reports whether the name may not be connected to at all. Its lookups get NXDOMAIN, so
	// tools fail at once instead of waiting on a held connection.
	Deny func(name string) bool
	// Virtualize reports whether the name's addresses are answered with virtual ones: microsandbox
	// drops private answers before they reach a sandbox, so each A record becomes an address from
	// the virtual range that the gateway maps back to the name, and AAAA records are left out.
	Virtualize func(name string) bool
	// Withhold reports whether a lookup of the name must stay here: no resolver outside Studio
	// hears of it, since a name is itself a way to send data out. An A question gets a virtual
	// address, which the gateway maps back to the name, so a connection is decided by name as
	// always. Other questions get no answers, and a name under no real top-level domain, which
	// can't be a public host, gets NXDOMAIN.
	Withhold func(name string) bool
	// Withheld is told of a withheld question that no connection follows from, such as TXT or SRV:
	// nothing else would say why its answer is empty. kind names the record type.
	Withheld func(name, kind string)
	// Private reports whether an address another resolver answered for the name must not reach
	// the sandbox: one that isn't public, which a sandbox reaches only through a name on the
	// local network list (Virtualize). The lookup then gets NXDOMAIN, whatever else was
	// answered, so a public name can't be pointed at the local network; an AAAA question gets no
	// records instead. It is asked about the addresses of an answer until it says yes, and may
	// note that one for the user.
	Private func(name string, addr netip.Addr) bool
}

// Server answers DNS queries on one loopback address over UDP and TCP by forwarding them.
type Server struct {
	// Names is set by Listen; read-only.
	Names *Names

	log       *slog.Logger
	upstreams []string
	follow    atomic.Pointer[func() []string]
	udp       net.PacketConn
	tcp       net.Listener
	udpSem    chan struct{} // one slot per UDP query being resolved
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	hooks     atomic.Pointer[Hooks]
	virtual   virtualAddrs

	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}
}

// Follow has the server ask the resolvers list returns, read for every query, in place of
// the ones it was started with: the host's change with its network (System).
func (s *Server) Follow(list func() []string) { s.follow.Store(&list) }

// resolvers are the resolvers a query is forwarded to, in order.
func (s *Server) resolvers() []string {
	if f := s.follow.Load(); f != nil {
		return (*f)()
	}
	return s.upstreams
}

// SetHooks sets the hooks. Queries being resolved keep the hooks they started with.
func (s *Server) SetHooks(h Hooks) { s.hooks.Store(&h) }

// Listen starts a resolver on addr (e.g. "127.0.0.1:17100"), UDP and TCP on the same port,
// forwarding to upstreams ("ip:port") in order. log may be nil (use slog.New(slog.DiscardHandler)).
func Listen(addr string, upstreams []string, log *slog.Logger) (*Server, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	pc, ln, err := listenPair(addr)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		Names:     &Names{},
		log:       log,
		upstreams: slices.Clone(upstreams),
		udp:       pc,
		tcp:       ln,
		udpSem:    make(chan struct{}, maxUDPInFlight),
		ctx:       ctx,
		cancel:    cancel,
		conns:     make(map[net.Conn]struct{}),
	}
	s.wg.Add(2)
	go s.serveUDP()
	go s.serveTCP()
	return s, nil
}

// listenPair binds UDP and TCP on one port, since clients reach the resolver at one ip:port
// over both transports. With port 0 the kernel picks the TCP port, which can already be busy
// for UDP, so another port is tried. TCP picks first because Windows keeps blocks of TCP ports
// out of use (its excluded port ranges, for Hyper-V and WinNAT) and hands out UDP ports one
// after another: a UDP port it picked was refused for TCP ten times in a row. It keeps blocks
// of UDP ports too, and hands out TCP ports one after another as well, so after a refusal the
// next port is drawn at random from the dynamic range rather than asked for again: ten TCP
// ports in a row were each refused for UDP.
func listenPair(addr string) (net.PacketConn, net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, nil, err
	}
	try := addr
	for attempt := 1; ; attempt++ {
		ln, err := net.Listen("tcp", try)
		if err == nil {
			var pc net.PacketConn
			if pc, err = net.ListenPacket("udp", ln.Addr().String()); err == nil {
				return pc, ln, nil
			}
			ln.Close()
		}
		if port != "0" || attempt == 32 {
			return nil, nil, err
		}
		try = net.JoinHostPort(host, strconv.Itoa(49152+rand.IntN(65536-49152)))
	}
}

// Addr returns the listening address.
func (s *Server) Addr() string {
	return s.tcp.Addr().String()
}

// Close stops both listeners and waits for in-flight queries to finish.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()

	// Cancelling aborts upstream exchanges in flight instead of waiting out their timeouts.
	s.cancel()
	err := errors.Join(s.udp.Close(), s.tcp.Close())
	s.wg.Wait()
	return err
}

func (s *Server) serveUDP() {
	defer s.wg.Done()
	buf := make([]byte, maxMessage)
	for {
		n, addr, err := s.udp.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.log.Debug("udp read", "err", err)
			time.Sleep(retryDelay)
			continue
		}
		q, ok := parseQuery(bytes.Clone(buf[:n]))
		if !ok {
			continue
		}
		select {
		case s.udpSem <- struct{}{}:
		default:
			// Saturated: dropping keeps the read loop moving, and DNS clients retry.
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { <-s.udpSem }()
			if resp := s.resolve("udp", q); resp != nil {
				// The client may already be gone; there is nothing to do about that.
				_, _ = s.udp.WriteTo(resp, addr)
			}
		}()
	}
}

func (s *Server) serveTCP() {
	defer s.wg.Done()
	for {
		c, err := s.tcp.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.log.Debug("tcp accept", "err", err)
			time.Sleep(retryDelay)
			continue
		}
		s.mu.Lock()
		switch {
		case s.closed:
			s.mu.Unlock()
			c.Close()
			return
		case len(s.conns) >= maxTCPConns:
			s.mu.Unlock()
			c.Close()
			continue
		}
		s.conns[c] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go s.serveConn(c)
	}
}

// serveConn answers queries from one TCP client until it goes quiet, disconnects or sends
// something that isn't a query.
func (s *Server) serveConn(c net.Conn) {
	defer func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		c.Close()
		s.wg.Done()
	}()
	for {
		c.SetReadDeadline(time.Now().Add(tcpIdleTimeout))
		raw, err := readFrame(c)
		if err != nil {
			return
		}
		q, ok := parseQuery(raw)
		if !ok {
			return
		}
		resp := s.resolve("tcp", q)
		if resp == nil {
			return
		}
		c.SetWriteDeadline(time.Now().Add(tcpIdleTimeout))
		if err := writeFrame(c, resp); err != nil {
			return
		}
	}
}

// resolve forwards q to the upstreams in order and returns the first reply that answers it,
// after recording the reply's names so the sandbox can't connect before the mapping exists.
// If no upstream answers, it returns a SERVFAIL.
func (s *Server) resolve(network string, q query) []byte {
	if resp, ok := s.local(q); ok {
		return resp
	}
	name := strings.TrimSuffix(strings.ToLower(q.question.Name.String()), ".")
	hooks := s.hooks.Load()
	if hooks != nil && hooks.Deny != nil && hooks.Deny(name) {
		return reply(q, dnsmessage.RCodeNameError)
	}
	virtualize := hooks != nil && hooks.Virtualize != nil && hooks.Virtualize(name)
	if !virtualize && hooks != nil && hooks.Withhold != nil && hooks.Withhold(name) {
		return s.withhold(q, name, hooks)
	}
	for _, up := range s.resolvers() {
		// A virtualized name is a private host: the public fallbacks can't answer it and must
		// not learn the internal names behind a VPN.
		if virtualize && slices.Contains(fallbackUpstreams, up) {
			continue
		}
		resp, err := s.exchange(network, q.raw, up)
		if err == nil && !answers(resp, q) {
			err = errMismatch
		}
		if err != nil {
			s.log.Debug("upstream failed", "upstream", up, "network", network, "err", err)
			continue
		}
		if virtualize {
			if resp = s.virtualize(resp, q); resp == nil {
				return servfail(q)
			}
		} else if hooks != nil && hooks.Private != nil {
			addrs, ok := addresses(resp)
			if !ok {
				return servfail(q)
			}
			if slices.ContainsFunc(addrs, func(a netip.Addr) bool { return hooks.Private(name, a) }) {
				// A name may have public IPv4 addresses beside IPv6 ones that aren't, and some
				// clients give up on a name once either question says it doesn't exist.
				if q.question.Type == dnsmessage.TypeAAAA {
					return ownReply(q, netip.Addr{}, 0)
				}
				return reply(q, dnsmessage.RCodeNameError)
			}
		}
		s.record(resp)
		return resp
	}
	return servfail(q)
}

// withhold answers q without asking anyone (see Hooks.Withhold).
func (s *Server) withhold(q query, name string, hooks *Hooks) []byte {
	if !publicName(name) {
		return reply(q, dnsmessage.RCodeNameError)
	}
	var addr netip.Addr
	switch q.question.Type {
	case dnsmessage.TypeA:
		if q.question.Class == dnsmessage.ClassINET {
			addr = s.virtual.addr(name, netip.Addr{})
			s.Names.put(addr, name, withheldNameTTL)
		}
	case dnsmessage.TypeAAAA, dnsmessage.TypeHTTPS, dnsmessage.TypeSVCB, dnsmessage.TypePTR:
		// Asked along with an address, or for it. They say nothing the user needs to know.
	default:
		if hooks.Withheld != nil {
			hooks.Withheld(name, strings.TrimPrefix(q.question.Type.String(), "Type"))
		}
	}
	return ownReply(q, addr, withheldTTL)
}

// publicName reports whether name is under a real top-level domain. Other names, such as
// metadata.google.internal, a .local name or a single label, reach no public host.
func publicName(name string) bool {
	suffix, icann := publicsuffix.PublicSuffix(name)
	return icann || strings.Contains(suffix, ".")
}

// virtualRange is where virtual addresses come from: 198.18.0.0/15, which is never public. The
// first virtualReserved are Studio's own (VirtualAddr, HostAddr) and are never handed out.
var virtualRange = netip.MustParseAddr("198.18.0.0").As4()

const (
	virtualCount    = 1 << 17
	virtualReserved = 4
)

// virtualAddrs hands out one virtual address per name and address it answers for, so that a
// connection to the address names the host to the gateway. It remembers maxNames of them, as a
// sandbox chooses the names it asks for; a name it forgot gets another address, and Names keeps
// the old one's name. It is safe for concurrent use.
type virtualAddrs struct {
	mu sync.Mutex
	by map[string]netip.Addr
	n  uint32 // addresses handed out
}

func (v *virtualAddrs) addr(name string, real netip.Addr) netip.Addr {
	v.mu.Lock()
	defer v.mu.Unlock()
	key := name + " " + real.String()
	if a, ok := v.by[key]; ok {
		return a
	}
	if v.by == nil || len(v.by) >= maxNames {
		v.by = map[string]netip.Addr{}
	}
	// Wraps around after virtualCount addresses, which only a long-lived sandbox reaches.
	n := binary.BigEndian.Uint32(virtualRange[:]) + virtualReserved + v.n%(virtualCount-virtualReserved)
	v.n++
	a := netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
	v.by[key] = a
	return a
}

// virtualize rebuilds resp, the upstream's answer to q, with virtual addresses for its A records
// (see Hooks.Virtualize). The records keep the name q asks for and their TTLs. An AAAA question
// gets no answers, and other records are left out. It returns resp unchanged if q isn't an
// address question or resp has no address records, and nil if the reply can't be built.
func (s *Server) virtualize(resp []byte, q query) []byte {
	if q.question.Type != dnsmessage.TypeA && q.question.Type != dnsmessage.TypeAAAA {
		return resp
	}
	var p dnsmessage.Parser
	h, err := p.Start(resp)
	if err != nil {
		return nil
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil
	}
	type record struct {
		ttl  uint32
		addr netip.Addr
	}
	var as []record
	addresses := false
	for {
		rh, err := p.AnswerHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			break
		}
		if err != nil {
			return nil
		}
		switch rh.Type {
		case dnsmessage.TypeA:
			r, err := p.AResource()
			if err != nil {
				return nil
			}
			addresses = true
			if q.question.Type == dnsmessage.TypeA {
				as = append(as, record{rh.TTL, netip.AddrFrom4(r.A)})
			}
		case dnsmessage.TypeAAAA:
			addresses = true
			if err := p.SkipAnswer(); err != nil {
				return nil
			}
		default:
			if err := p.SkipAnswer(); err != nil {
				return nil
			}
		}
	}
	if !addresses {
		return resp
	}
	name := strings.TrimSuffix(strings.ToLower(q.question.Name.String()), ".")
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 h.ID,
		Response:           true,
		RecursionDesired:   h.RecursionDesired,
		RecursionAvailable: true,
		RCode:              h.RCode,
	})
	if b.StartQuestions() != nil || b.Question(q.question) != nil || b.StartAnswers() != nil {
		return nil
	}
	for _, r := range as {
		hdr := dnsmessage.ResourceHeader{Name: q.question.Name, Class: dnsmessage.ClassINET, TTL: r.ttl}
		virtual := s.virtual.addr(name, r.addr)
		if b.AResource(hdr, dnsmessage.AResource{A: virtual.As4()}) != nil {
			return nil
		}
	}
	msg, err := b.Finish()
	if err != nil {
		return nil
	}
	return msg
}

// exchange sends q to one upstream and returns its reply. It gives up after upstreamTimeout,
// or at once when the server is closing.
func (s *Server) exchange(network string, q []byte, upstream string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(s.ctx, upstreamTimeout)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, network, upstream)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	// Reads don't observe ctx, so cancellation is delivered as an already-passed deadline.
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()) })
	defer stop()

	if network == "udp" {
		if _, err := c.Write(q); err != nil {
			return nil, err
		}
		buf := make([]byte, maxMessage)
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		return buf[:n], nil
	}
	if err := writeFrame(c, q); err != nil {
		return nil, err
	}
	return readFrame(c)
}

// addresses returns every address resp carries, in its answers and beside them, and false if
// resp can't be read to its end: what can't be checked isn't passed on.
func addresses(resp []byte) ([]netip.Addr, bool) {
	var p dnsmessage.Parser
	if _, err := p.Start(resp); err != nil {
		return nil, false
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil, false
	}
	var out []netip.Addr
	add := func(list []dnsmessage.Resource) {
		for _, r := range list {
			switch b := r.Body.(type) {
			case *dnsmessage.AResource:
				out = append(out, netip.AddrFrom4(b.A))
			case *dnsmessage.AAAAResource:
				out = append(out, netip.AddrFrom16(b.AAAA))
			}
		}
	}
	answers, err := p.AllAnswers()
	if err != nil {
		return nil, false
	}
	add(answers)
	authorities, err := p.AllAuthorities()
	if err != nil {
		return nil, false
	}
	add(authorities)
	additionals, err := p.AllAdditionals()
	if err != nil {
		return nil, false
	}
	add(additionals)
	return out, true
}

// record stores every A and AAAA answer in resp against the name the sandbox asked for.
// Owner names are ignored: behind a CNAME the address records sit under the target.
func (s *Server) record(resp []byte) {
	var p dnsmessage.Parser
	if _, err := p.Start(resp); err != nil {
		return
	}
	question, err := p.Question()
	if err != nil {
		return
	}
	name := strings.TrimSuffix(strings.ToLower(question.Name.String()), ".")
	if err := p.SkipAllQuestions(); err != nil {
		return
	}
	for {
		h, err := p.AnswerHeader()
		if err != nil {
			// ErrSectionDone at the end of the answers, or malformed input; keep what we have.
			return
		}
		switch h.Type {
		case dnsmessage.TypeA:
			r, err := p.AResource()
			if err != nil {
				return
			}
			s.Names.put(netip.AddrFrom4(r.A), name, h.TTL)
		case dnsmessage.TypeAAAA:
			r, err := p.AAAAResource()
			if err != nil {
				return
			}
			s.Names.put(netip.AddrFrom16(r.AAAA), name, h.TTL)
		default:
			if err := p.SkipAnswer(); err != nil {
				return
			}
		}
	}
}

// VirtualDomain holds the names of the services Studio itself offers sandboxes (the
// virtual git remote, for one). They all resolve to VirtualAddr, which the gateway answers
// itself; nothing is ever dialed there.
const VirtualDomain = "studio.internal"

// VirtualAddr is in 198.18.0.0/15 (benchmarking), which is never routed publicly.
var VirtualAddr = netip.AddrFrom4([4]byte{198, 18, 0, 1})

// HostName is the computer Studio runs on, as sandboxes reach it: only on the ports the
// environment opened to them (Settings → Ports and LAN), which the gateway dials on loopback. It has an
// address of its own, so that a connection that names no server (SSH) still names the host.
const HostName = "host." + VirtualDomain

// HostAddr is HostName's address.
var HostAddr = netip.AddrFrom4([4]byte{198, 18, 0, 2})

// LANDomain holds a name for every IPv4 address, such as 192-168-178-20.lan.studio.internal for
// 192.168.178.20. microsandbox refuses private addresses, so a sandbox reaches an address on the
// environment's local network list by this name, which the gateway turns back into the address.
const LANDomain = "lan." + VirtualDomain

// LANName returns the name under LANDomain of an IPv4 address.
func LANName(ip netip.Addr) string {
	return strings.ReplaceAll(ip.Unmap().String(), ".", "-") + "." + LANDomain
}

// LANAddr returns the IPv4 address that a name under LANDomain stands for.
func LANAddr(name string) (netip.Addr, bool) {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	label, ok := strings.CutSuffix(name, "."+LANDomain)
	if !ok || strings.Contains(label, ".") {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(strings.ReplaceAll(label, "-", "."))
	if err != nil || !ip.Is4() || LANName(ip) != name {
		return netip.Addr{}, false
	}
	return ip, true
}

// IsVirtual reports whether name is under VirtualDomain.
func IsVirtual(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	return name == VirtualDomain || strings.HasSuffix(name, "."+VirtualDomain)
}

// local answers names under VirtualDomain without asking upstream: an A record for VirtualAddr,
// HostAddr for HostName, a virtual address of its own for a name under LANDomain, and no records
// of other types.
func (s *Server) local(q query) ([]byte, bool) {
	name := strings.TrimSuffix(strings.ToLower(q.question.Name.String()), ".")
	if !IsVirtual(name) {
		return nil, false
	}
	var addr netip.Addr
	if q.question.Type == dnsmessage.TypeA && q.question.Class == dnsmessage.ClassINET {
		addr = VirtualAddr
		if name == HostName {
			addr = HostAddr
		} else if ip, ok := LANAddr(name); ok {
			addr = s.virtual.addr(name, ip)
		}
		s.Names.put(addr, name, 60)
	}
	return ownReply(q, addr, 60), true
}

// ownReply builds the reply to q of a name this resolver answers itself: an A record for addr, or
// no records if addr isn't valid.
func ownReply(q query, addr netip.Addr, ttl uint32) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 q.header.ID,
		Response:           true,
		Authoritative:      true,
		RecursionDesired:   q.header.RecursionDesired,
		RecursionAvailable: true,
	})
	b.EnableCompression()
	if b.StartQuestions() != nil || b.Question(q.question) != nil {
		return servfail(q)
	}
	if addr.IsValid() {
		if b.StartAnswers() != nil || b.AResource(dnsmessage.ResourceHeader{
			Name: q.question.Name, Class: dnsmessage.ClassINET, TTL: ttl,
		}, dnsmessage.AResource{A: addr.As4()}) != nil {
			return servfail(q)
		}
	}
	msg, err := b.Finish()
	if err != nil {
		return servfail(q)
	}
	return msg
}

// query is a standard query we are willing to forward: QR clear, OpCode 0, one question.
type query struct {
	raw      []byte
	header   dnsmessage.Header
	question dnsmessage.Question
}

// parseQuery checks raw is a query we forward. Anything else never leaves the resolver.
func parseQuery(raw []byte) (query, bool) {
	var p dnsmessage.Parser
	h, err := p.Start(raw)
	if err != nil || h.Response || h.OpCode != opCodeQuery {
		return query{}, false
	}
	qs, err := p.AllQuestions()
	if err != nil || len(qs) != 1 {
		return query{}, false
	}
	return query{raw: raw, header: h, question: qs[0]}, true
}

// answers reports whether resp is a reply to q: same ID, QR set and the same single question.
// The name comparison is case-insensitive, as DNS names are.
func answers(resp []byte, q query) bool {
	var p dnsmessage.Parser
	h, err := p.Start(resp)
	if err != nil || !h.Response || h.ID != q.header.ID {
		return false
	}
	qs, err := p.AllQuestions()
	if err != nil || len(qs) != 1 {
		return false
	}
	got, want := qs[0], q.question
	return got.Type == want.Type && got.Class == want.Class &&
		strings.EqualFold(got.Name.String(), want.Name.String())
}

// servfail builds a SERVFAIL reply to q, or returns nil if the reply can't be built.
func servfail(q query) []byte { return reply(q, dnsmessage.RCodeServerFailure) }

// reply builds a reply to q with rcode and no answers, or returns nil if it can't be built.
func reply(q query, rcode dnsmessage.RCode) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 q.header.ID,
		Response:           true,
		RecursionDesired:   q.header.RecursionDesired,
		RecursionAvailable: true,
		RCode:              rcode,
	})
	if err := b.StartQuestions(); err != nil {
		return nil
	}
	if err := b.Question(q.question); err != nil {
		return nil
	}
	msg, err := b.Finish()
	if err != nil {
		return nil
	}
	return msg
}

// readFrame reads one DNS message in TCP framing (2-byte big-endian length prefix).
func readFrame(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	msg := make([]byte, binary.BigEndian.Uint16(hdr[:]))
	if _, err := io.ReadFull(r, msg); err != nil {
		return nil, err
	}
	return msg, nil
}

// writeFrame writes one DNS message in TCP framing. msg must fit in 65535 bytes.
func writeFrame(w io.Writer, msg []byte) error {
	buf := make([]byte, 2+len(msg))
	binary.BigEndian.PutUint16(buf, uint16(len(msg)))
	copy(buf[2:], msg)
	_, err := w.Write(buf)
	return err
}

// System follows the host's resolvers: List reads /etc/resolv.conf again once it has changed,
// which it does when a VPN connects or the network changes, so a lookup asks the resolvers the
// host asks now and not the ones Studio started with. The file is looked at once in
// systemCheck at most. The zero value is ready, and safe for concurrent use.
type System struct {
	mu      sync.Mutex
	checked time.Time
	mod     time.Time
	size    int64
	list    []string
}

// systemCheck is how long a System trusts what it read.
const systemCheck = 2 * time.Second

// List returns the host's resolvers as SystemUpstreams does, from the file as it is now.
func (s *System) List() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := now()
	if s.list != nil && t.Sub(s.checked) < systemCheck {
		return s.list
	}
	s.checked = t
	var mod time.Time
	var size int64 = -1
	if info, err := os.Stat(resolvConfPath); err == nil {
		mod, size = info.ModTime(), info.Size()
	}
	if s.list == nil || !mod.Equal(s.mod) || size != s.size {
		s.mod, s.size, s.list = mod, size, SystemUpstreams()
	}
	return s.list
}

// SystemUpstreams returns the host's resolvers from /etc/resolv.conf (ignored where it
// doesn't exist, e.g. Windows) followed by the fallbacks 1.1.1.1:53 and 9.9.9.9:53.
func SystemUpstreams() []string {
	var out []string
	add := func(up string) {
		if !slices.Contains(out, up) {
			out = append(out, up)
		}
	}
	if f, err := os.Open(resolvConfPath); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 2 || fields[0] != "nameserver" {
				continue
			}
			// The zone in "fe80::1%eth0" is kept: link-local nameservers need it to be dialled.
			ip, err := netip.ParseAddr(fields[1])
			if err != nil {
				continue
			}
			add(net.JoinHostPort(ip.String(), "53"))
		}
	}
	for _, up := range fallbackUpstreams {
		add(up)
	}
	return out
}
