package policy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// scanEngine is an engine that asks for everything and holds nothing for long, on a clock the
// test moves.
func scanEngine(t *testing.T) (*Engine, store.Environment, store.Sandbox, *testClock) {
	t.Helper()
	e, env, sb := newEngine(t)
	if err := e.Store.SetSecurityLevel(context.Background(), env.ID, store.LevelLocked); err != nil {
		t.Fatal(err)
	}
	e.Hold = time.Millisecond
	clock := &testClock{t: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)}
	e.Now = clock.now
	return e, env, sb, clock
}

// try is one attempt of the sandbox: what Decide answered.
func try(e *Engine, env store.Environment, sb store.Sandbox, host string, port int) error {
	_, err := e.Decide(context.Background(), Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Host: host, Port: port})
	return err
}

// attempt is a try whose answer the test doesn't need: it looks at the scans afterwards.
func attempt(e *Engine, env store.Environment, sb store.Sandbox, host string, port int) {
	_ = try(e, env, sb, host, port)
}

func pendingIDs(t *testing.T, e *Engine, envID string) []string {
	t.Helper()
	list, err := e.Store.Approvals(context.Background(), envID, store.StatusPending, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	return ids
}

func TestScanOfAddresses(t *testing.T) {
	e, env, sb, clock := scanEngine(t)
	for i := 1; i < ScanMin; i++ {
		if err := try(e, env, sb, fmt.Sprintf("198.18.0.%d", i), 8080); !errors.Is(err, ErrUndecided) {
			t.Fatalf("attempt %d: %v", i, err)
		}
		clock.advance(500 * time.Millisecond)
	}
	ids := pendingIDs(t, e, env.ID)
	if len(ids) != ScanMin-1 {
		t.Fatalf("pending: %d", len(ids))
	}
	if _, ok := e.Scan(ids[0]); ok {
		t.Fatal("a scan below the threshold")
	}
	// The eighth address of the network on the port makes the scan, and is one of its requests.
	if err := try(e, env, sb, "198.18.0.8", 8080); !errors.Is(err, ErrUndecided) {
		t.Fatalf("eighth attempt: %v", err)
	}
	ids = pendingIDs(t, e, env.ID)
	if len(ids) != ScanMin {
		t.Fatalf("pending: %d", len(ids))
	}
	var scanID string
	for _, id := range ids {
		v, ok := e.Scan(id)
		if !ok {
			t.Fatalf("request %s is not part of the scan", id)
		}
		if scanID != "" && v.ID != scanID {
			t.Fatalf("two scans: %s and %s", scanID, v.ID)
		}
		scanID = v.ID
	}
	v, _ := e.Scan(ids[0])
	want := ScanView{ID: scanID, Kind: ScanAddresses, Host: "198.18.0.0/24", Port: 8080, From: "198.18.0.1", To: "198.18.0.8", Count: 8,
		FirstAt: v.FirstAt, LastAt: v.LastAt}
	if v != want || v.LastAt.Sub(v.FirstAt) != 3500*time.Millisecond {
		t.Fatalf("scan: %+v", v)
	}

	// The next ones are refused at once, without a card, and counted.
	var refused int
	news := make(chan ScanNews, 4)
	e.SetScanNews(func(_ context.Context, n ScanNews) error { news <- n; return nil })
	for i := 9; i <= 30; i++ {
		clock.advance(100 * time.Millisecond)
		err := try(e, env, sb, fmt.Sprintf("198.18.0.%d", i), 8080)
		var se *ScanError
		if !errors.As(err, &se) || !errors.Is(err, ErrScan) {
			t.Fatalf("attempt %d: %v", i, err)
		}
		refused++
	}
	if got := len(pendingIDs(t, e, env.ID)); got != ScanMin {
		t.Fatalf("refused attempts made cards: %d pending", got)
	}
	v, _ = e.Scan(ids[0])
	if v.Count != 30 || v.Refused != refused || v.To != "198.18.0.30" {
		t.Fatalf("scan after: %+v", v)
	}
	// One message for the chat, with the refusal's words.
	n := <-news
	wantText := "Studio refused this as part of a scan of 198.18.0.0/24 port 8080. Say what you are looking for, or suggest a rule with `studio suggest rule-add`."
	if n.Text != wantText || n.SandboxID != sb.ID || n.Scan.ID != scanID {
		t.Fatalf("news: %+v", n)
	}
	select {
	case n := <-news:
		t.Fatalf("a second message: %+v", n)
	case <-time.After(50 * time.Millisecond):
	}

	// Another port of the network, another network, and the same address by name are not the scan.
	for _, c := range []struct {
		host string
		port int
	}{{"198.18.0.40", 8081}, {"198.18.1.1", 8080}, {"svc.example.com", 8080}} {
		if err := try(e, env, sb, c.host, c.port); !errors.Is(err, ErrUndecided) {
			t.Errorf("%s:%d: %v", c.host, c.port, err)
		}
	}
}

func TestScanWindowAndNames(t *testing.T) {
	e, env, sb, clock := scanEngine(t)
	// Seven now and one after the window: no scan.
	for i := 1; i < ScanMin; i++ {
		attempt(e, env, sb, fmt.Sprintf("198.18.0.%d", i), 443)
	}
	clock.advance(ScanWindow + time.Second)
	attempt(e, env, sb, "198.18.0.8", 443)
	// Names never count, whatever they resolve to.
	for i := 1; i <= 2*ScanMin; i++ {
		attempt(e, env, sb, fmt.Sprintf("node-%d.example.com", i), 443)
	}
	// Eight addresses split over two networks don't either.
	for i := 1; i <= ScanMin/2; i++ {
		attempt(e, env, sb, fmt.Sprintf("10.0.4.%d", i), 22)
		attempt(e, env, sb, fmt.Sprintf("10.0.5.%d", i), 22)
	}
	for _, id := range pendingIDs(t, e, env.ID) {
		if v, ok := e.Scan(id); ok {
			t.Fatalf("a scan: %+v", v)
		}
	}
	// Nor do another computer's attempts.
	other, err := e.Store.CreateSandbox(context.Background(), store.Sandbox{EnvironmentID: env.ID, Name: "other", CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < ScanMin; i++ {
		attempt(e, env, sb, fmt.Sprintf("198.18.2.%d", i), 80)
	}
	attempt(e, env, other, "198.18.2.100", 80)
	for _, id := range pendingIDs(t, e, env.ID) {
		if v, ok := e.Scan(id); ok {
			t.Fatalf("a scan across computers: %+v", v)
		}
	}
}

func TestScanOfPortsAndIPv6(t *testing.T) {
	e, env, sb, _ := scanEngine(t)
	for port := 8000; port < 8000+ScanMin; port++ {
		attempt(e, env, sb, "10.0.4.12", port)
	}
	ids := pendingIDs(t, e, env.ID)
	v, ok := e.Scan(ids[0])
	if !ok || v.Kind != ScanPorts || v.Host != "10.0.4.12" || *v.PortRange != (store.PortRange{From: 8000, To: 8007}) || v.From != "8000" || v.To != "8007" || v.Count != 8 {
		t.Fatalf("scan: %+v %v", v, ok)
	}
	err := try(e, env, sb, "10.0.4.12", 8100)
	if !errors.Is(err, ErrScan) || !strings.Contains(err.Error(), "a scan of 10.0.4.12 ports 8000 to 8100.") {
		t.Fatalf("refusal: %v", err)
	}

	for i := 1; i <= ScanMin; i++ {
		attempt(e, env, sb, fmt.Sprintf("2001:db8:0:7::%x", i), 443)
	}
	err = try(e, env, sb, "2001:db8:0:7:ffff::1", 443)
	var se *ScanError
	if !errors.As(err, &se) || se.Scan.Host != "2001:db8:0:7::/64" || se.Scan.Count != ScanMin+1 {
		t.Fatalf("IPv6: %v", err)
	}
}

// A scan's Allow range makes one rule: for its network on its port, or for its address on its
// ports, which settles all its requests.
func TestScanRangeRule(t *testing.T) {
	ctx := context.Background()
	e, env, sb, _ := scanEngine(t)
	for i := 1; i <= 12; i++ {
		attempt(e, env, sb, fmt.Sprintf("198.18.0.%d", i), 8080)
	}
	ids := pendingIDs(t, e, env.ID)
	if len(ids) != ScanMin {
		t.Fatalf("pending: %d", len(ids))
	}
	if _, err := e.Resolve(ctx, env.ID, ids[0], Decision{Action: "allow", Range: true, Host: "198.18.0.1"}); !errors.Is(err, ErrScanOptions) {
		t.Fatalf("range with a host: %v", err)
	}
	a, err := e.Resolve(ctx, env.ID, ids[2], Decision{Action: "allow", Range: true, Scope: "sandbox"})
	if err != nil || a.Status != store.StatusApproved {
		t.Fatalf("resolve: %+v %v", a, err)
	}
	rules, _ := e.Store.Rules(ctx, env.ID)
	if len(rules) != 1 || rules[0].Host != "198.18.0.0/24" || !slices.Equal(rules[0].Ports, []int{8080}) || rules[0].SandboxID != sb.ID ||
		!strings.Contains(rules[0].Note, "a scan of 198.18.0.0/24 port 8080") {
		t.Fatalf("rules: %+v", rules)
	}
	if left := pendingIDs(t, e, env.ID); len(left) != 0 {
		t.Fatalf("the scan's requests weren't settled: %v", left)
	}
	// The rule covers the network's other addresses, on the port only.
	if err := try(e, env, sb, "198.18.0.200", 8080); err != nil {
		t.Fatalf("an address of the range: %v", err)
	}
	if err := try(e, env, sb, "198.18.0.200", 8081); !errors.Is(err, ErrUndecided) {
		t.Fatalf("another port: %v", err)
	}

	// A scan of ports makes one rule with their range.
	for port := 9000; port < 9000+ScanMin; port++ {
		attempt(e, env, sb, "10.0.4.12", port)
	}
	attempt(e, env, sb, "10.0.4.12", 9100)
	ids = pendingIDs(t, e, env.ID)
	var member string
	for _, id := range ids {
		if v, ok := e.Scan(id); ok && v.Kind == ScanPorts {
			member = id
		}
	}
	if _, err := e.Resolve(ctx, env.ID, member, Decision{Action: "deny", Range: true}); err != nil {
		t.Fatal(err)
	}
	rules, _ = e.Store.Rules(ctx, env.ID)
	var ports store.Rule
	for _, r := range rules {
		if r.Host == "10.0.4.12" {
			ports = r
		}
	}
	if ports.Action != store.ActionDeny || len(ports.Ports) != 0 || !slices.Equal(ports.PortRanges, []store.PortRange{{From: 9000, To: 9100}}) {
		t.Fatalf("rule for the ports: %+v", ports)
	}
	if r, err := e.Decide(ctx, Request{EnvironmentID: env.ID, SandboxID: sb.ID, Host: "10.0.4.12", Port: 9050}); err != nil || r.ID != ports.ID {
		t.Fatalf("a port of the range: %+v %v", r, err)
	}

	// A request that is part of no scan has no range.
	attempt(e, env, sb, "api.example.com", 443)
	ids = pendingIDs(t, e, env.ID)
	if _, err := e.Resolve(ctx, env.ID, ids[0], Decision{Action: "allow", Range: true}); !errors.Is(err, ErrNoScan) {
		t.Fatalf("range without a scan: %v", err)
	}
	if _, err := e.Resolve(ctx, env.ID, ids[0], Decision{Action: "allow", Range: true, Lifetime: approvals.Lifetime{Kind: approvals.Once}}); err == nil {
		t.Fatal("a range allowed once")
	}
}

// A scan whose requests were all answered ends once it is quiet: what comes later asks again.
func TestScanEndsWhenIgnoredAndQuiet(t *testing.T) {
	ctx := context.Background()
	e, env, sb, clock := scanEngine(t)
	for i := 1; i <= ScanMin; i++ {
		attempt(e, env, sb, fmt.Sprintf("198.18.0.%d", i), 8080)
	}
	for _, id := range pendingIDs(t, e, env.ID) {
		if _, err := e.Resolve(ctx, env.ID, id, Decision{Action: "dismiss"}); err != nil {
			t.Fatal(err)
		}
	}
	// Right after Ignore all, the scan still refuses.
	clock.advance(10 * time.Second)
	if err := try(e, env, sb, "198.18.0.50", 8080); !errors.Is(err, ErrScan) {
		t.Fatalf("soon after: %v", err)
	}
	clock.advance(scanQuiet + time.Second)
	if err := try(e, env, sb, "198.18.0.51", 8080); !errors.Is(err, ErrUndecided) {
		t.Fatalf("once quiet: %v", err)
	}
}

// Attempts that come at once still make one scan, and not a card each.
func TestScanAttemptsRaceIntoOneScan(t *testing.T) {
	e, env, sb, _ := scanEngine(t)
	var wg sync.WaitGroup
	for i := 1; i <= 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			attempt(e, env, sb, fmt.Sprintf("198.18.0.%d", i), 8080)
		}()
	}
	wg.Wait()
	ids := pendingIDs(t, e, env.ID)
	if len(ids) >= 40 {
		t.Fatalf("every attempt made a card: %d", len(ids))
	}
	scans := map[string]bool{}
	for _, id := range ids {
		v, ok := e.Scan(id)
		if !ok {
			t.Fatalf("a request outside the scan: %s", id)
		}
		scans[v.ID] = true
	}
	if len(scans) != 1 {
		t.Fatalf("scans: %v", scans)
	}
}
