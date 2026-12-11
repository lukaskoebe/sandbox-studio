package policy

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Scans (docs/network.md#scans). A computer that tries many addresses of one network on one
// port, or many ports of one address, is looking for something: a service on the network, an
// open port. Each attempt would be a card of its own, a scan of a few hundred would fill the
// waiting limit (store.MaxWaitingNetwork), and the user would answer the same question many
// times. So the attempts that make a scan are one card, and the ones after it are refused at
// once and counted on it.
const (
	// ScanWindow is how close together a computer's attempts count toward one scan. A scanner
	// tries its addresses within a second or two; a build or a test that reaches a few
	// services by address spreads them over minutes.
	ScanWindow = 10 * time.Second
	// ScanMin is how many addresses of one network on one port, or ports of one address, make
	// a scan. Below it are the things that look alike without being a scan: a cluster's few
	// members, a replica set, a service's HTTP, HTTPS and admin ports.
	ScanMin = 8
	// ScanIPv4Bits and ScanIPv6Bits are the network a scan of addresses stays in: a /24 is
	// what a LAN or a subnet of a cloud network usually is, and a /64 is the one network
	// IPv6 gives a LAN.
	ScanIPv4Bits = 24
	ScanIPv6Bits = 64
	// scanQuiet is how long a scan goes on refusing after its last attempt once none of its
	// requests waits for the user: an agent that tries again a little later is refused at once,
	// not asked about again.
	scanQuiet = time.Minute
	// scanKeep is how long a scan is remembered after its last attempt at most, for its card.
	scanKeep = 24 * time.Hour
	// scanTries bounds the attempts a computer keeps for detection, scanSeen the addresses a
	// scan remembers to count them (an IPv6 network has more than any scan tries), and
	// scansPerSandbox the scans a computer has at once.
	scanTries       = 4096
	scanSeen        = 4096
	scansPerSandbox = 16
	// scanPublish is how often a scan's card is told about the attempts it counted.
	scanPublish = time.Second
)

// Kinds of scans.
const (
	ScanAddresses = "addresses" // many addresses of one network, on one port
	ScanPorts     = "ports"     // many ports of one address
)

// ScanView is a scan as its requests' cards show it.
type ScanView struct {
	ID   string `json:"id"`
	Kind string `json:"kind" enum:"addresses,ports" doc:"addresses: many addresses of one network on one port; ports: many ports of one address"`
	// Host is what a rule for the scan names: the network for addresses, the address for ports.
	Host      string           `json:"host" doc:"What a rule for the whole scan names: the network (a /24, or a /64 for IPv6) of a scan of addresses, the address of a scan of ports"`
	Port      int              `json:"port,omitempty" doc:"The port a scan of addresses tried"`
	PortRange *store.PortRange `json:"portRange,omitempty" doc:"The lowest and highest port a scan of ports tried, which a rule for the whole scan covers"`
	From      string           `json:"from" doc:"The lowest address tried, or the lowest port"`
	To        string           `json:"to" doc:"The highest address tried, or the highest port"`
	Count     int              `json:"count" doc:"How many addresses, or ports, it tried"`
	Refused   int              `json:"refused" doc:"Attempts refused at once as part of the scan, since its card came"`
	FirstAt   time.Time        `json:"firstAt"`
	LastAt    time.Time        `json:"lastAt"`
}

// What is the scan in words, as the refusal and the chat say it: "198.18.0.0/24 port 8080" or
// "10.0.4.12 ports 8000 to 8100".
func (v ScanView) What() string {
	if v.Kind == ScanPorts {
		return fmt.Sprintf("%s ports %s to %s", v.Host, v.From, v.To)
	}
	return fmt.Sprintf("%s port %d", v.Host, v.Port)
}

// ScanRefusal is what an attempt refused as part of a scan tells the agent: in the body of a
// refused HTTP request, and once per scan in its computer's running chat.
func ScanRefusal(v ScanView) string {
	return fmt.Sprintf("Studio refused this as part of a scan of %s. Say what you are looking for, or suggest a rule with `studio suggest rule-add`.", v.What())
}

// ErrScan is the error of a connection refused at once as part of a scan (ScanError).
var ErrScan = errors.New("the connection is part of a scan")

// ErrNoScan is returned for a decision for a whole scan on a request that is part of none, or of
// one Studio forgot as it restarted.
var ErrNoScan = errors.New("the request is not part of a scan Studio knows: decide it on its own")

// ErrScanOptions is returned for a decision for a whole scan that names a host or ports too.
var ErrScanOptions = errors.New("a decision for the whole scan takes the scan's host and ports: give neither")

// ScanError is ErrScan with the scan.
type ScanError struct{ Scan ScanView }

func (e *ScanError) Error() string        { return ScanRefusal(e.Scan) }
func (e *ScanError) Is(target error) bool { return target == ErrScan }

// ScanNews is a scan's message for the computer's running chat, sent once per scan, when the
// first attempt is refused as part of it.
type ScanNews struct {
	EnvironmentID string
	SandboxID     string
	Scan          ScanView
	Text          string
}

// scanTry is an attempt that asked, as detection remembers it.
type scanTry struct {
	at       time.Time
	addr     netip.Addr
	port     int
	approval string // the request's approval, "" if none was made (the waiting limit)
}

// scan is a detected scan of one computer.
type scan struct {
	ScanView
	env, sandbox string
	prefix       netip.Prefix // ScanAddresses: the network
	addr         netip.Addr   // ScanPorts: the address
	addrs        map[netip.Addr]bool
	ports        map[int]bool
	lo, hi       netip.Addr
	members      []string // its requests' approvals
	told         bool
	published    time.Time
	publishing   bool
}

// covers reports whether an attempt is of the scan's pattern.
func (s *scan) covers(addr netip.Addr, port int) bool {
	if s.Kind == ScanPorts {
		return addr == s.addr
	}
	return port == s.Port && s.prefix.Contains(addr)
}

// add counts an attempt.
func (s *scan) add(addr netip.Addr, port int, at time.Time) {
	if at.After(s.LastAt) {
		s.LastAt = at
	}
	if s.Kind == ScanPorts {
		if !s.ports[port] {
			s.ports[port] = true
			s.Count++
		}
		s.PortRange.From, s.PortRange.To = min(s.PortRange.From, port), max(s.PortRange.To, port)
		s.From, s.To = strconv.Itoa(s.PortRange.From), strconv.Itoa(s.PortRange.To)
		return
	}
	if !s.addrs[addr] {
		if len(s.addrs) < scanSeen {
			s.addrs[addr] = true
		}
		s.Count++
	}
	if !s.lo.IsValid() || addr.Less(s.lo) {
		s.lo = addr
	}
	if !s.hi.IsValid() || s.hi.Less(addr) {
		s.hi = addr
	}
	s.From, s.To = s.lo.String(), s.hi.String()
}

// scanBook is the attempts and scans of every computer, in memory: a restart forgets them, as
// it ends the connections they held.
type scanBook struct {
	mu    sync.Mutex
	tries map[string][]scanTry // by environment and sandbox, the last ScanWindow
	scans map[string][]*scan   // by environment and sandbox
	byID  map[string]*scan     // by approval ID of each member
}

func scanKey(env, sandbox string) string { return env + "/" + sandbox }

// scanAddr is the address a request is to, when it names one: a name is never part of a scan,
// even one that resolves to an address of the network, since it says what it looks for.
// A browser's requests are decided one by one on its own terms and never count either.
func scanAddr(req Request, host string) (netip.Addr, bool) {
	if req.Browser || req.HTTP != nil {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// scanNetwork is the network a scan of addresses keeps to.
func scanNetwork(addr netip.Addr) netip.Prefix {
	bits := ScanIPv6Bits
	if addr.Is4() {
		bits = ScanIPv4Bits
	}
	p, _ := addr.Prefix(bits)
	return p
}

// gc forgets attempts older than the window and scans past scanKeep. Called with b.mu held.
func (b *scanBook) gc(key string, now time.Time) {
	tries := b.tries[key]
	i := 0
	for i < len(tries) && now.Sub(tries[i].at) > ScanWindow {
		i++
	}
	if i > 0 {
		b.tries[key] = slices.Clone(tries[i:])
	}
	scans := b.scans[key]
	kept := scans[:0]
	for _, s := range scans {
		if now.Sub(s.LastAt) > scanKeep {
			b.forget(s)
			continue
		}
		kept = append(kept, s)
	}
	b.scans[key] = kept
}

// forget drops a scan's members from the index. Called with b.mu held.
func (b *scanBook) forget(s *scan) {
	for _, id := range s.members {
		if b.byID[id] == s {
			delete(b.byID, id)
		}
	}
}

// end drops a scan. Called with b.mu held.
func (b *scanBook) end(s *scan) {
	b.forget(s)
	key := scanKey(s.env, s.sandbox)
	b.scans[key] = slices.DeleteFunc(b.scans[key], func(x *scan) bool { return x == s })
}

func (b *scanBook) init() {
	if b.tries == nil {
		b.tries, b.scans, b.byID = map[string][]scanTry{}, map[string][]*scan{}, map[string]*scan{}
	}
}

// matching returns the computer's scan an attempt is part of, if any. Called with b.mu held.
func (b *scanBook) matching(key string, addr netip.Addr, port int) *scan {
	for _, s := range b.scans[key] {
		if s.covers(addr, port) {
			return s
		}
	}
	return nil
}

// note remembers an attempt that asked, with the approval it made ("" for none), and reports a
// scan it completes. An attempt of a scan that exists joins it as a member.
func (b *scanBook) note(req Request, addr netip.Addr, approval string, now time.Time) (*scan, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	key := scanKey(req.EnvironmentID, req.SandboxID)
	b.gc(key, now)
	if s := b.matching(key, addr, req.Port); s != nil {
		s.add(addr, req.Port, now)
		b.member(s, approval)
		return s, false
	}
	tries := append(b.tries[key], scanTry{at: now, addr: addr, port: req.Port, approval: approval})
	if len(tries) > scanTries {
		tries = tries[len(tries)-scanTries:]
	}
	b.tries[key] = tries
	if len(b.scans[key]) >= scansPerSandbox {
		return nil, false
	}

	// Many addresses of the attempt's network on its port, or many ports of its address.
	network := scanNetwork(addr)
	var addrs, ports []scanTry
	seenAddr, seenPort := map[netip.Addr]bool{}, map[int]bool{}
	for _, t := range tries {
		if t.port == req.Port && network.Contains(t.addr) {
			addrs = append(addrs, t)
			seenAddr[t.addr] = true
		}
		if t.addr == addr {
			ports = append(ports, t)
			seenPort[t.port] = true
		}
	}
	var s *scan
	var of []scanTry
	switch {
	case len(seenAddr) >= ScanMin:
		s = &scan{ScanView: ScanView{Kind: ScanAddresses, Host: network.String(), Port: req.Port}, prefix: network, addrs: map[netip.Addr]bool{}}
		of = addrs
	case len(seenPort) >= ScanMin:
		s = &scan{ScanView: ScanView{Kind: ScanPorts, Host: addr.String(), PortRange: &store.PortRange{From: req.Port, To: req.Port}},
			addr: addr, ports: map[int]bool{}}
		of = ports
	default:
		return nil, false
	}
	s.ID, s.env, s.sandbox = store.NewID(), req.EnvironmentID, req.SandboxID
	s.FirstAt, s.LastAt = of[0].at, of[0].at
	for _, t := range of {
		s.add(t.addr, t.port, t.at)
		b.member(s, t.approval)
	}
	if len(s.members) == 0 {
		return nil, false // nothing to show it on: every attempt met the waiting limit
	}
	// The attempts are the scan's now; they don't count toward another.
	b.tries[key] = slices.DeleteFunc(tries, func(t scanTry) bool { return s.covers(t.addr, t.port) })
	b.scans[key] = append(b.scans[key], s)
	return s, true
}

// member adds an approval to a scan's members. Called with b.mu held.
func (b *scanBook) member(s *scan, approval string) {
	if approval == "" || slices.Contains(s.members, approval) {
		return
	}
	s.members = append(s.members, approval)
	b.byID[approval] = s
}

// of returns the scan an approval is a member of.
func (b *scanBook) of(approval string) (ScanView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.byID[approval]
	if !ok {
		return ScanView{}, false
	}
	v := s.ScanView
	if v.PortRange != nil {
		r := *v.PortRange
		v.PortRange = &r
	}
	return v, true
}

// joinScan refuses req at once when it is part of one of its computer's scans: the scan counts
// it, the card hears of it, and the first refusal tells the computer's running chat. A scan
// whose requests the user answered all, and which has been quiet for scanQuiet, is over: what
// comes after it is a new attempt, and may make a new scan.
func (e *Engine) joinScan(ctx context.Context, req Request, addr netip.Addr) error {
	b := &e.scans
	now := e.now()
	key := scanKey(req.EnvironmentID, req.SandboxID)
	b.mu.Lock()
	b.init()
	b.gc(key, now)
	s := b.matching(key, addr, req.Port)
	var members []string
	quiet := s != nil && now.Sub(s.LastAt) > scanQuiet
	if quiet {
		members = slices.Clone(s.members)
	}
	b.mu.Unlock()
	if s == nil {
		return nil
	}
	if quiet && !e.anyPending(ctx, req.EnvironmentID, members) {
		b.mu.Lock()
		b.end(s)
		b.mu.Unlock()
		return nil
	}

	b.mu.Lock()
	s.add(addr, req.Port, now)
	s.Refused++
	tell := !s.told
	s.told = true
	v := s.ScanView
	b.mu.Unlock()
	e.publishScan(s)
	if send := e.scanNews.Load(); tell && send != nil {
		news := ScanNews{EnvironmentID: req.EnvironmentID, SandboxID: req.SandboxID, Scan: v, Text: ScanRefusal(v)}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := (*send)(ctx, news); err != nil {
				e.log().Info("scan news", "sandbox", req.SandboxID, "scan", v.What(), "err", err)
			}
		}()
	}
	return &ScanError{Scan: v}
}

// anyPending reports whether any of the approvals still waits for the user.
func (e *Engine) anyPending(ctx context.Context, envID string, ids []string) bool {
	for _, id := range ids {
		if a, err := e.Store.Approval(ctx, envID, id); err == nil && a.Status == store.StatusPending {
			return true
		}
	}
	return false
}

// noteScan remembers an attempt that asked, and announces a scan it completes, so that pages
// show its requests as one.
func (e *Engine) noteScan(req Request, addr netip.Addr, approval string) {
	if s, created := e.scans.note(req, addr, approval, e.now()); created {
		e.publishScan(s)
	}
}

// publishScan tells pages that a scan changed, at most once every scanPublish: a scan's
// attempts come faster than a page needs to read them, so the last of a burst is told late.
func (e *Engine) publishScan(s *scan) {
	b := &e.scans
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.publishing || len(s.members) == 0 {
		return
	}
	wait := scanPublish - time.Since(s.published)
	ev := events.Event{Topic: events.TopicApprovals, EnvironmentID: s.env, ID: s.members[0]}
	if wait <= 0 {
		s.published = time.Now()
		e.Bus.Publish(ev)
		return
	}
	s.publishing = true
	time.AfterFunc(wait, func() {
		b.mu.Lock()
		s.publishing, s.published = false, time.Now()
		b.mu.Unlock()
		e.Bus.Publish(ev)
	})
}

// SetScanNews sets what writes a scan's message into its computer's running chat, once per
// scan. It returns an error when the computer has no running chat, and the message goes nowhere.
func (e *Engine) SetScanNews(send func(ctx context.Context, n ScanNews) error) {
	e.scanNews.Store(&send)
}

// Scan returns the scan a network approval is part of, for its card.
func (e *Engine) Scan(approval string) (ScanView, bool) { return e.scans.of(approval) }

// scanRule is rule made for the whole scan that approval a is part of: one rule for the scan's
// network on its port, or for its address on the ports from the lowest to the highest it tried.
func (e *Engine) scanRule(a store.Approval, d Decision, rule store.Rule) (store.Rule, error) {
	if d.Host != "" || d.Ports != nil {
		return rule, ErrScanOptions
	}
	if a.Kind != KindNetwork {
		return rule, ErrNoScan
	}
	v, ok := e.Scan(a.ID)
	if !ok {
		return rule, ErrNoScan
	}
	rule.Host = v.Host
	if v.Kind == ScanPorts {
		rule.Ports, rule.PortRanges = []int{}, []store.PortRange{*v.PortRange}
	} else {
		rule.Ports = []int{v.Port}
	}
	return rule, nil
}

// scanNote is the note of a rule made for a whole scan without one: what the scan tried, by
// which computer and when.
func scanNote(action, sandbox string, r store.Rule, at time.Time) string {
	verb := "Allowed"
	if action == store.ActionDeny {
		verb = "Denied"
	}
	what := r.Host + " port " + r.PortsText()
	if len(r.PortRanges) > 0 {
		what = r.Host + " ports " + r.PortsText()
	}
	if sandbox == "" {
		return fmt.Sprintf("%s on %s (a scan of %s)", verb, at.Local().Format("2 Jan 2006"), what)
	}
	return fmt.Sprintf("%s for %s on %s (a scan of %s)", verb, sandbox, at.Local().Format("2 Jan 2006"), what)
}
