package mcp

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeClock is a clock the tests move by hand: the buckets don't refill on their own.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// newClock gives the fixture's service a clock of the test's, and the real limits.
func newClock(f *fixture) *fakeClock {
	// Now, as the database's timestamps are; minutes start at :00 so a test's hits share one.
	c := &fakeClock{t: time.Now().Truncate(time.Minute)}
	f.svc.clock, f.svc.limitsOf = c.now, nil
	return c
}

// setLimits gives the server its own limits, and Scripting.
func (f *fixture) setLimits(m store.MCPServer, scripting bool, l store.MCPLimits) store.MCPServer {
	f.t.Helper()
	m, err := f.svc.SetScripting(f.ctx, m, scripting, l)
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

// TestLimitsReadsWrites runs into the per-minute limits through the harness's MCP client:
// reads and writes have buckets of their own, a burst goes at once, and a limited call fails
// at once with the limit, the server and the wait, without raising a card.
func TestLimitsReadsWrites(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	clock := newClock(f)
	m := f.create(up)
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPAllow); err != nil {
		t.Fatal(err)
	}
	cs := f.connect("fake", "")
	def := DefaultLimits(false)
	for i := range def.ReadBurst {
		if res := call(t, cs, "echo", map[string]any{"text": "hi"}); res.IsError {
			t.Fatalf("read %d of the burst: %q", i+1, text(res))
		}
	}
	res := call(t, cs, "echo", map[string]any{"text": "hi"})
	if !res.IsError || text(res) != "Studio's limit: 30 reads a minute to fake from this computer. Try again in 2 s." {
		t.Fatalf("a read past the burst: %v %q", res.IsError, text(res))
	}
	// Writes have their own bucket.
	for i := range def.WriteBurst {
		if res := call(t, cs, "create_issue", map[string]any{"text": "x"}); res.IsError {
			t.Fatalf("write %d of the burst: %q", i+1, text(res))
		}
	}
	if res := call(t, cs, "create_issue", map[string]any{"text": "x"}); !res.IsError || !strings.Contains(text(res), "5 writes a minute to fake") ||
		!strings.Contains(text(res), "Try again in 12 s") {
		t.Fatalf("a write past the burst: %q", text(res))
	}
	// A limited call never raises a review card.
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPReview); err != nil {
		t.Fatal(err)
	}
	if res := call(t, cs, "create_issue", map[string]any{"text": "y"}); !res.IsError || !strings.Contains(text(res), "Studio's limit") {
		t.Fatalf("a write to review past the limit: %q", text(res))
	}
	if list, _ := f.st.ApprovalsByKind(f.ctx, KindCall, store.StatusPending, 10); len(list) > 0 {
		t.Fatalf("a limited call raised %d cards", len(list))
	}
	// The rate refills the bucket: two seconds is a read.
	clock.add(2 * time.Second)
	if res := call(t, cs, "echo", map[string]any{"text": "again"}); res.IsError {
		t.Fatalf("a read after the wait: %q", text(res))
	}
	// Activity has one record for the minute's hits, of either kind.
	list, err := f.st.ApprovalsByKind(f.ctx, KindLimited, store.StatusDenied, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("limit records: %d, %v", len(list), err)
	}
	p, _ := ReadLimit(list[0])
	if p.Limit != "reads" || p.Max != 30 || p.Computer != "blub" || p.Slug != "fake" {
		t.Fatalf("record %+v", p)
	}
	clock.add(time.Minute)
	for range def.ReadBurst + 1 {
		call(t, cs, "echo", map[string]any{"text": "hi"})
	}
	if list, _ := f.st.ApprovalsByKind(f.ctx, KindLimited, store.StatusDenied, 10); len(list) != 2 {
		t.Fatalf("a hit in the next minute: %d records, want 2", len(list))
	}
	// Calls the limits refused are in the call log.
	calls, _ := f.st.MCPCalls(f.ctx, m.ID, 100)
	// One row per tool and minute, with its count, as Activity coalesces too.
	limited, refused := 0, 0
	for _, c := range calls {
		if c.Status == "limited" {
			limited++
			refused += c.Count
		}
	}
	if limited != 3 || refused != 4 {
		t.Fatalf("%d limited rows for %d calls, want 3 for 4", limited, refused)
	}
}

// TestLimitsTreatAsRead: the calls of a tool the user treats as a read count against the
// reads, not the writes.
func TestLimitsTreatAsRead(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	newClock(f)
	m := f.create(up)
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPAllow); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetMCPToolTreatAsRead(f.ctx, m.ID, "create_issue", true); err != nil {
		t.Fatal(err)
	}
	cs := f.connect("fake", "")
	def := DefaultLimits(false)
	for i := range def.ReadBurst {
		if res := call(t, cs, "create_issue", map[string]any{"text": "x"}); res.IsError {
			t.Fatalf("call %d, past the writes' burst of %d: %q", i+1, def.WriteBurst, text(res))
		}
	}
	if res := call(t, cs, "echo", map[string]any{"text": "hi"}); !res.IsError || !strings.Contains(text(res), "reads a minute") {
		t.Fatalf("a read after the reads' burst went to create_issue: %q", text(res))
	}
}

// TestLimitsOwnAndScripting: a server's own numbers win, and Scripting raises the defaults.
func TestLimitsOwnAndScripting(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	newClock(f)
	m := f.create(up)
	m = f.setLimits(m, false, store.MCPLimits{Reads: 2})
	if l := LimitsOf(m); l.Reads != 2 || l.ReadBurst != 2 || l.Writes != 5 || l.Day != 1000 {
		t.Fatalf("own limits %+v", l)
	}
	cs := f.connect("fake", "")
	call(t, cs, "echo", map[string]any{"text": "1"})
	call(t, cs, "echo", map[string]any{"text": "2"})
	if res := call(t, cs, "echo", map[string]any{"text": "3"}); !res.IsError || !strings.Contains(text(res), "2 reads a minute") {
		t.Fatalf("own limit: %q", text(res))
	}
	m = f.setLimits(m, true, store.MCPLimits{})
	if l := LimitsOf(m); l != DefaultLimits(true) || l.Reads != 120 || l.ReadBurst != 30 || l.Writes != 20 || l.WriteBurst != 10 || l.Day != 5000 {
		t.Fatalf("scripting's limits %+v", l)
	}
}

// TestDailyCap: past the day's calls, one card per computer, server and day; while it waits
// the calls wait too; Allow gives as many again, Not today refuses until the next day, and
// the count outlives a restart.
func TestDailyCap(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	clock := newClock(f)
	m := f.create(up)
	m = f.setLimits(m, false, store.MCPLimits{Reads: 1000, Day: 3})
	cs := f.connect("fake", "")
	// A second between calls keeps the per-minute bucket full.
	call := func(t *testing.T, cs *sdk.ClientSession, tool string, args map[string]any) *sdk.CallToolResult {
		clock.add(time.Second)
		return call(t, cs, tool, args)
	}
	today := clock.now().Local().Format(time.DateOnly)
	for i := range 3 {
		if res := call(t, cs, "echo", map[string]any{"text": "hi"}); res.IsError {
			t.Fatalf("call %d: %q", i+1, text(res))
		}
	}
	res := call(t, cs, "echo", map[string]any{"text": "hi"})
	if !res.IsError || !strings.Contains(text(res), "Waiting for the user: this computer made 3 calls to fake today") {
		t.Fatalf("past the cap: %q", text(res))
	}
	card := f.pending(KindLimit)
	p, _ := ReadLimit(card)
	if p.Max != 3 || p.Calls != 3 || p.Computer != "blub" || p.Day != today {
		t.Fatalf("card %+v", p)
	}
	// Calls while it waits wait on the same card.
	for range 3 {
		if res := call(t, cs, "echo", map[string]any{"text": "hi"}); !strings.Contains(text(res), card.ID) {
			t.Fatalf("while it waits: %q", text(res))
		}
	}
	f.pending(KindLimit) // still one
	// A restart keeps the count, and the card.
	again := &Service{Store: f.st, Vault: f.vault, HTTPClient: up.srv.Client(), clock: clock.now}
	t.Cleanup(again.Close)
	m, _ = f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID)
	if _, _, g, err := again.gateCall(f.ctx, f.sb, m, "echo", json.RawMessage(`{"text":"x"}`), false); err != nil || g == nil || g.approval != card.ID {
		t.Fatalf("after a restart: %+v, %v", g, err)
	}
	f.decide(KindLimit, card, Decision{Action: Allow})
	if out, _, _ := f.svc.limitResult(f.ctx, mustApproval(f, card.ID)); out["status"] != LimitAllowed {
		t.Fatalf("outcome %v", out)
	}
	for i := range 3 {
		if res := call(t, cs, "echo", map[string]any{"text": "hi"}); res.IsError {
			t.Fatalf("allowed call %d: %q", i+1, text(res))
		}
	}
	call(t, cs, "echo", map[string]any{"text": "hi"})
	second := f.pending(KindLimit)
	if second.ID == card.ID {
		t.Fatal("the second cap raised no new card")
	}
	f.decide(KindLimit, second, Decision{Action: Deny})
	if res := call(t, cs, "echo", map[string]any{"text": "hi"}); !res.IsError || !strings.Contains(text(res), "said not today") {
		t.Fatalf("not today: %q", text(res))
	}
	if list, _ := f.st.ApprovalsByKind(f.ctx, KindLimit, store.StatusPending, 10); len(list) != 0 {
		t.Fatal("a refused day raised another card")
	}
	// The next day starts again.
	clock.add(24 * time.Hour)
	if res := call(t, cs, "echo", map[string]any{"text": "tomorrow"}); res.IsError {
		t.Fatalf("the next day: %q", text(res))
	}
}

func mustApproval(f *fixture, id string) store.Approval {
	f.t.Helper()
	a, err := f.st.Approval(f.ctx, f.sb.EnvironmentID, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

// TestScriptingGate: with Scripting off, a command's call raises one card per computer and
// server and waits; Allow turns the switch on and the call goes; Not now refuses, without
// asking again for a while. Listing needs no Scripting, and the harness's own calls none.
func TestScriptingGate(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	clock := newClock(f)
	f.svc.ConnectHold, f.svc.Hold = 50*time.Millisecond, 50*time.Millisecond
	m := f.create(up)
	cs := f.connect("fake", "")
	if res := call(t, cs, "echo", map[string]any{"text": "harness"}); res.IsError {
		t.Fatalf("the harness's call needs no Scripting: %q", text(res))
	}
	list, err := f.svc.scriptTools(f.ctx, f.sb, json.RawMessage(`{"server":"fake"}`))
	if err != nil || !strings.Contains(mustJSON(t, list), `"name":"echo"`) || !strings.Contains(mustJSON(t, list), `"inputSchema"`) {
		t.Fatalf("tools: %s, %v", mustJSON(t, list), err)
	}
	if out, err := f.svc.scriptServers(f.ctx, f.sb, nil); err != nil || !strings.Contains(mustJSON(t, out), `"scripting":false`) {
		t.Fatalf("servers: %s, %v", mustJSON(t, out), err)
	}
	callCmd := func(sb store.Sandbox, tool string) (ScriptAnswer, error) {
		t.Helper()
		out, err := f.svc.scriptCall(f.ctx, sb, json.RawMessage(`{"server":"fake","tool":"`+tool+`","arguments":{"text":"cmd"}}`))
		if err != nil {
			return ScriptAnswer{}, err
		}
		return out.(ScriptAnswer), nil
	}
	ans, err := callCmd(f.sb, "echo")
	if err != nil || ans.Status != "awaiting approval" || !strings.Contains(ans.Message, "Scripting is off for fake") {
		t.Fatalf("first command: %+v, %v", ans, err)
	}
	card := f.pending(KindScripting)
	if again, _ := callCmd(f.sb, "echo"); again.Approval != card.ID {
		t.Fatalf("a second command raised another card: %+v", again)
	}
	if _, err := callCmd(f.sb, "nope"); err == nil || !strings.Contains(err.Error(), `has no tool "nope";`) {
		t.Fatalf("an unknown tool: %v", err)
	}
	// A name close to a tool's is still refused, with the tool it likely meant.
	if _, err := callCmd(f.sb, "Echo-"); err == nil || !strings.Contains(err.Error(), `has no tool "Echo-". Did you mean echo?`) {
		t.Fatalf("a tool's name written another way: %v", err)
	}
	f.decide(KindScripting, card, Decision{Action: Allow})
	if m, _ = f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID); !m.Scripting {
		t.Fatal("Allow left Scripting off")
	}
	ans, err = callCmd(f.sb, "echo")
	if err != nil || ans.Status != "done" || text(ans.Result) != "echo: cmd" {
		t.Fatalf("after Allow: %+v, %v", ans, err)
	}
	// A tool at review queues, with the card's ID.
	ans, err = callCmd(f.sb, "create_issue")
	if err != nil || ans.Status != "awaiting approval" || ans.Approval == "" || !strings.Contains(ans.Message, "Queued for review") {
		t.Fatalf("at review: %+v, %v", ans, err)
	}

	// Not now, from another computer of the server's.
	other, err := f.st.CreateSandbox(f.ctx, store.Sandbox{EnvironmentID: f.sb.EnvironmentID, Name: "atlas", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	m = f.setLimits(m, false, store.MCPLimits{})
	if ans, _ := callCmd(other, "echo"); ans.Status != "awaiting approval" {
		t.Fatalf("Scripting off again: %+v", ans)
	}
	card = f.pending(KindScripting)
	f.decide(KindScripting, card, Decision{Action: Deny, Note: "use the MCP tools"})
	if _, err := callCmd(other, "echo"); err == nil || !integrations.IsToolError(err) || !strings.Contains(err.Error(), "not now") ||
		!strings.Contains(err.Error(), "use the MCP tools") {
		t.Fatalf("after Not now: %v", err)
	}
	if list, _ := f.st.ApprovalsByKind(f.ctx, KindScripting, store.StatusPending, 10); len(list) != 0 {
		t.Fatal("Not now asked again at once")
	}
	clock.add(notNowFor + time.Minute)
	if ans, _ := callCmd(other, "echo"); ans.Status != "awaiting approval" {
		t.Fatalf("after Not now ran out: %+v", ans)
	}
	// Turning Scripting on in Settings answers the computers' cards.
	card = f.pending(KindScripting)
	f.setLimits(m, true, store.MCPLimits{})
	if a := mustApproval(f, card.ID); a.Status != store.StatusApproved {
		t.Fatalf("the card after the switch: %s", a.Status)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestReservedSlugs refuses `studio mcp`'s subcommands as a new server's name; one the JSON
// only suggests becomes the next free name.
func TestReservedSlugs(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	p, err := ParseCustom([]byte(`{"mcpServers":{"watch":{"type":"http","url":"` + up.url() + `","headers":{"X-Api-Key":"secret-value-123"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: "watch", AssignAll: true}); err == nil ||
		!strings.Contains(err.Error(), "subcommand of `studio mcp`") {
		t.Fatalf("a server named watch: %v", err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil || m.Slug != "watch-2" || m.Title != "watch" {
		t.Fatalf("a server the JSON names watch: %s %q, %v", m.Slug, m.Title, err)
	}
}

// TestDailyCapCards: a day's card and its day change together; a card closes when its day
// ends and when the user raises the cap past its calls; after Dismiss, an hour without cards.
func TestDailyCapCards(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	clock := newClock(f)
	m := f.create(up)
	m = f.setLimits(m, false, store.MCPLimits{Reads: 1000, Day: 2})
	cs := f.connect("fake", "")
	do := func() *sdk.CallToolResult {
		clock.add(time.Second)
		return call(t, cs, "echo", map[string]any{"text": "hi"})
	}
	day := func() string { return clock.now().Local().Format(time.DateOnly) }
	do()
	do()
	if res := do(); !res.IsError {
		t.Fatal("no cap")
	}
	card := f.pending(KindLimit)
	// Allow: the card and its day at once.
	f.decide(KindLimit, card, Decision{Action: Allow})
	if d, err := f.st.MCPCallDay(f.ctx, f.sb.ID, m.ID, day()); err != nil || d.Extra != 2 || d.ApprovalID != "" {
		t.Fatalf("the day after Allow: %+v, %v", d, err)
	}
	do()
	do()
	if res := do(); !res.IsError {
		t.Fatal("no cap after the extra calls")
	}
	stale := f.pending(KindLimit)
	// The next day: yesterday's card closes, as it asks about nothing any more.
	clock.add(24 * time.Hour)
	if res := do(); res.IsError {
		t.Fatalf("the next day: %q", text(res))
	}
	if a := mustApproval(f, stale.ID); a.Status != store.StatusDismissed {
		t.Fatalf("yesterday's card: %s", a.Status)
	} else if p, _ := ReadLimit(a); p.State != LimitExpired {
		t.Fatalf("yesterday's card: %+v", p)
	} else if out, _, _ := f.svc.limitResult(f.ctx, a); out["status"] != LimitExpired {
		t.Fatalf("its outcome %v", out)
	}
	// Raising the cap on the server's page closes today's card.
	do()
	if res := do(); !res.IsError {
		t.Fatal("no cap today")
	}
	raised := f.pending(KindLimit)
	m = f.setLimits(m, false, store.MCPLimits{Reads: 1000, Day: 4})
	if p, _ := ReadLimit(mustApproval(f, raised.ID)); p.State != LimitRaised {
		t.Fatalf("after raising the cap: %+v", p)
	}
	do()
	do()
	// Raised elsewhere: the call that goes through closes it.
	if res := do(); !res.IsError {
		t.Fatal("no cap at 4")
	}
	raised = f.pending(KindLimit)
	if err := f.st.SetMCPScripting(f.ctx, m.EnvironmentID, m.ID, false, store.MCPLimits{Reads: 1000, Day: 10}); err != nil {
		t.Fatal(err)
	}
	if res := do(); res.IsError {
		t.Fatalf("with the cap raised: %q", text(res))
	}
	if p, _ := ReadLimit(mustApproval(f, raised.ID)); p.State != LimitRaised {
		t.Fatalf("after a call went through: %+v", p)
	}
}

// TestDailyCapDismissed: after the user closes a day's card without an answer, an hour
// without another; the calls are refused meanwhile.
func TestDailyCapDismissed(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	clock := newClock(f)
	f.setLimits(f.create(up), false, store.MCPLimits{Reads: 1000, Day: 1})
	cs := f.connect("fake", "")
	do := func() *sdk.CallToolResult {
		clock.add(time.Second)
		return call(t, cs, "echo", map[string]any{"text": "hi"})
	}
	do()
	do()
	dismissed := f.pending(KindLimit)
	f.decide(KindLimit, dismissed, Decision{Action: Dismiss})
	if res := do(); !res.IsError || !strings.Contains(text(res), "closed the card asking for more without an answer") {
		t.Fatalf("after Dismiss: %q", text(res))
	}
	if list, _ := f.st.ApprovalsByKind(f.ctx, KindLimit, store.StatusPending, 10); len(list) != 0 {
		t.Fatalf("%d cards after Dismiss", len(list))
	}
}

// TestScriptingDismissed: closing the scripting card without an answer stands for an hour too.
func TestScriptingDismissed(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	clock := newClock(f)
	f.svc.ConnectHold, f.svc.Hold = 50*time.Millisecond, 50*time.Millisecond
	f.create(up)
	callCmd := func() (any, error) {
		return f.svc.scriptCall(f.ctx, f.sb, json.RawMessage(`{"server":"fake","tool":"echo","arguments":{"text":"cmd"}}`))
	}
	if out, err := callCmd(); err != nil || out.(ScriptAnswer).Status != "awaiting approval" {
		t.Fatalf("first: %+v, %v", out, err)
	}
	f.decide(KindScripting, f.pending(KindScripting), Decision{Action: Dismiss})
	if _, err := callCmd(); err == nil || !strings.Contains(err.Error(), "closed the request to script fake") {
		t.Fatalf("after Dismiss: %v", err)
	}
	if list, _ := f.st.ApprovalsByKind(f.ctx, KindScripting, store.StatusPending, 10); len(list) != 0 {
		t.Fatal("Dismiss asked again at once")
	}
	clock.add(notNowFor + time.Minute)
	if out, err := callCmd(); err != nil || out.(ScriptAnswer).Status != "awaiting approval" {
		t.Fatalf("an hour later: %+v, %v", out, err)
	}
}
