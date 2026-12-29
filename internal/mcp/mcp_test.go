package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func toolNames(t *testing.T, cs *sdk.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func call(t *testing.T, cs *sdk.ClientSession, tool string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res
}

// TestListCacheScope checks the tool list's cacheScope in both eras: Claude Code refuses a list
// whose cacheScope is neither "public" nor "private", the empty one included.
func TestListCacheScope(t *testing.T) {
	for _, version := range []string{"2025-06-18", ""} {
		up := newFakeUpstream(t, "new")
		f := newFixture(t, up)
		f.create(up)
		res, err := f.connect("fake", version).ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.CacheScope != "private" {
			t.Fatalf("version %q: cacheScope %q", version, res.CacheScope)
		}
	}
}

// TestEras lists and calls through Studio with agents and servers of both protocol eras and
// the old SSE transport, and checks that nothing of the agent's reaches the server.
func TestEras(t *testing.T) {
	for _, transport := range []string{"old", "new", "sse"} {
		for _, version := range []string{"2025-06-18", ""} {
			t.Run(transport+"/"+version, func(t *testing.T) {
				up := newFakeUpstream(t, transport)
				f := newFixture(t, up)
				m := f.create(up)
				if m.Slug != "fake" || m.Auth != "header" || m.Secrets["X-Api-Key"] == "" {
					t.Fatalf("created %+v", m)
				}
				tools, _ := f.st.MCPTools(f.ctx, m.ID)
				policies := map[string]string{}
				for _, tool := range tools {
					policies[tool.Name] = tool.Policy
				}
				if policies["echo"] != store.MCPAllow || policies["create_issue"] != store.MCPReview {
					t.Fatalf("policies at setup: %v", policies)
				}

				cs := f.connect("fake", version)
				// A tool at review is listed too (D5): the gate holds its calls.
				if got := toolNames(t, cs); !slices.Equal(got, []string{"big", "create_issue", "echo", "leak", "strict"}) {
					t.Fatalf("listed %v", got)
				}
				if got := text(call(t, cs, "echo", map[string]any{"text": "hi"})); got != "echo: hi" {
					t.Fatalf("echo answered %q", got)
				}
				for _, h := range up.headers() {
					if h.Get("Authorization") != "" || h.Get("Cookie") != "" {
						t.Fatalf("the agent's credentials reached the server: %v", h)
					}
					if h.Get("X-Api-Key") != "secret-value-123" {
						t.Fatalf("Studio's key didn't: %v", h)
					}
				}
				calls, _ := f.st.MCPCalls(f.ctx, m.ID, 10)
				if len(calls) != 1 || calls[0].Status != "ok" || calls[0].DecidedBy != "policy" {
					t.Fatalf("logged %+v", calls)
				}
			})
		}
	}
}

func TestMaskAndCap(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	f.create(up)
	cs := f.connect("fake", "")
	if got := text(call(t, cs, "leak", nil)); strings.Contains(got, "secret-value-123") || !strings.Contains(got, "****") {
		t.Fatalf("the key came back: %q", got)
	}
	res := call(t, cs, "big", nil)
	if !res.IsError || !strings.Contains(text(res), "KiB") {
		t.Fatalf("a big result: %v %.80q", res.IsError, text(res))
	}
}

// TestNoUnauthorized: a server that refuses Studio's key never makes the agent see a 401,
// which would start its own sign-in; it gets an MCP error that names Studio.
func TestNoUnauthorized(t *testing.T) {
	up := newFakeUpstream(t, "old")
	f := newFixture(t, up)
	m := f.create(up)
	up.set(func(u *fakeUpstream) { u.key = "rotated" })
	f.svc.Changed(m.EnvironmentID, m.ID)

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"x"}}}`
	req, _ := http.NewRequest("POST", f.agent.URL+"/fake", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	req.Header.Set("Authorization", "Bearer agent-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("HTTP %d, WWW-Authenticate %q: %s", resp.StatusCode, resp.Header.Get("WWW-Authenticate"), raw)
	}
	if !strings.Contains(string(raw), "refused Studio's credentials") || !strings.Contains(string(raw), `"code":-32000`) {
		t.Fatalf("answered %s", raw)
	}
	got, _ := f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID)
	if got.Status != "needs-login" {
		t.Fatalf("status %q", got.Status)
	}
	// Once the user updates the key, calls work again.
	cs := f.connect("fake", "")
	f.vault.set(m.Secrets["X-Api-Key"], "rotated")
	if got := text(call(t, cs, "echo", map[string]any{"text": "back"})); got != "echo: back" {
		t.Fatalf("after the update: %q", got)
	}
	if got, _ := f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID); got.Status != "ready" {
		t.Fatalf("status after a call: %q", got.Status)
	}
	// A computer the server isn't assigned to gets an error naming Studio, not a 404.
	if err := f.st.SetMCPAssignments(f.ctx, m.EnvironmentID, m.ID, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.ListTools(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "Studio has no MCP server") {
		t.Fatalf("list unassigned: %v", err)
	}
}

func TestPolicies(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "leak", store.MCPOff); err != nil {
		t.Fatal(err)
	}
	cs := f.connect("fake", "")
	if got := toolNames(t, cs); slices.Contains(got, "leak") {
		t.Fatalf("an off tool is listed: %v", got)
	}
	if res := call(t, cs, "leak", nil); !res.IsError || !strings.Contains(text(res), "turned leak off") {
		t.Fatalf("an off tool's call: %q", text(res))
	}
	if _, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "nope"}); err == nil {
		t.Fatal("an unknown tool was called")
	}
	if slices.ContainsFunc(up.callLog(), func(c string) bool { return strings.HasPrefix(c, "leak ") }) {
		t.Fatal("the off tool reached the server")
	}
}

// pending waits for the one pending card of kind and returns it.
func (f *fixture) pending(kind string) store.Approval {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, err := f.st.ApprovalsByKind(f.ctx, kind, store.StatusPending, 10)
		if err != nil {
			f.t.Fatal(err)
		}
		if len(list) == 1 {
			return list[0]
		}
		if len(list) > 1 {
			f.t.Fatalf("%d pending %s cards", len(list), kind)
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatalf("no pending %s card", kind)
	return store.Approval{}
}

func (f *fixture) decide(kind string, a store.Approval, d Decision) {
	f.t.Helper()
	for _, k := range f.svc.ApprovalKinds() {
		if k.Kind == kind {
			if err := k.Decide(f.ctx, a, d); err != nil {
				f.t.Fatal(err)
			}
			return
		}
	}
	f.t.Fatalf("no kind %s", kind)
}

// outcome waits until a decided mcp.call card's Outcome is settled, as `studio wait` does.
func (f *fixture) outcome(id string) map[string]any {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a, err := f.st.Approval(f.ctx, f.sb.EnvironmentID, id)
		if err != nil {
			f.t.Fatal(err)
		}
		out, settled, err := f.svc.callResult(f.ctx, a)
		if err != nil {
			f.t.Fatal(err)
		}
		if settled {
			return out
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatalf("approval %s never settled", id)
	return nil
}

var queued = regexp.MustCompile(`Queued for review \(approval ([0-9a-z]+)\)`)

func TestGate(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")

	t.Run("held", func(t *testing.T) {
		f.svc.Hold = 5 * time.Second
		done := make(chan *sdk.CallToolResult)
		go func() {
			res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "now"}})
			done <- res
		}()
		a := f.pending(KindCall)
		var p CallPayload
		_ = json.Unmarshal(a.Payload, &p)
		if a.SandboxID != f.sb.ID || p.Tool != "create_issue" || string(p.Arguments) != `{"text":"now"}` || p.Computer != "blub" ||
			!strings.HasPrefix(a.Subject, "fake/create_issue/") || len(a.Subject) != len("fake/create_issue/")+16 {
			t.Fatalf("card %+v %+v", a, p)
		}
		f.decide(KindCall, a, Decision{Action: Allow})
		if got := text(<-done); got != "created: now" {
			t.Fatalf("held call answered %q", got)
		}
	})

	t.Run("queued", func(t *testing.T) {
		f.svc.Hold = 50 * time.Millisecond
		res := call(t, cs, "create_issue", map[string]any{"text": "later"})
		match := queued.FindStringSubmatch(text(res))
		if res.IsError || match == nil || !strings.Contains(text(res), "studio wait "+match[1]) {
			t.Fatalf("queued call answered %q", text(res))
		}
		a, err := f.st.Approval(f.ctx, f.sb.EnvironmentID, match[1])
		if err != nil {
			t.Fatal(err)
		}
		if _, settled, _ := f.svc.callResult(f.ctx, a); settled {
			t.Fatal("settled before a decision")
		}
		f.decide(KindCall, a, Decision{Action: Allow, Lifetime: approvals.Lifetime{Kind: approvals.Always}})
		out := f.outcome(a.ID)
		raw, _ := json.Marshal(out["result"])
		if out["status"] != CallDone || !strings.Contains(string(raw), "created: later") {
			t.Fatalf("outcome %v", out)
		}
		// Always allow: the next call runs at once.
		if tool, _ := f.st.MCPTool(f.ctx, m.ID, "create_issue"); tool.Policy != store.MCPAllow {
			t.Fatalf("policy after remember: %s", tool.Policy)
		}
		if got := text(call(t, cs, "create_issue", map[string]any{"text": "again"})); got != "created: again" {
			t.Fatalf("allowed call answered %q", got)
		}
		if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPReview); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("denied", func(t *testing.T) {
		f.svc.Hold = 5 * time.Second
		done := make(chan *sdk.CallToolResult)
		go func() {
			res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "no"}})
			done <- res
		}()
		f.decide(KindCall, f.pending(KindCall), Decision{Action: Deny, Note: "not this one"})
		res := <-done
		if !res.IsError || !strings.Contains(text(res), "not this one") {
			t.Fatalf("denied call answered %v %q", res.IsError, text(res))
		}
	})

	t.Run("em dashes", func(t *testing.T) {
		// The card shows, and the server gets, the text with its em dashes replaced.
		f.svc.Hold = 5 * time.Second
		f.svc.PlainDashes = func(context.Context) bool { return true }
		defer func() { f.svc.PlainDashes = nil }()
		done := make(chan *sdk.CallToolResult)
		go func() {
			res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "one — two"}})
			done <- res
		}()
		a := f.pending(KindCall)
		var p CallPayload
		_ = json.Unmarshal(a.Payload, &p)
		if string(p.Arguments) != `{"text":"one - two"}` {
			t.Errorf("card has %s", p.Arguments)
		}
		f.decide(KindCall, a, Decision{Action: Allow})
		if got := text(<-done); got != "created: one - two" {
			t.Errorf("call answered %q", got)
		}
	})

	t.Run("denied once nothing waits", func(t *testing.T) {
		// The agent got "queued" and went on: the note goes into the chat that made the call,
		// here the computer's one chat with a turn running.
		msgs := &fakeMessenger{}
		f.svc.SetMessenger(msgs)
		c, err := f.st.CreateChat(f.ctx, store.Chat{EnvironmentID: f.sb.EnvironmentID, SandboxID: f.sb.ID, Title: "Tickets"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.SetChatState(f.ctx, c.EnvironmentID, c.ID, store.ChatRunning); err != nil {
			t.Fatal(err)
		}
		f.svc.Hold = 50 * time.Millisecond
		res := call(t, cs, "create_issue", map[string]any{"text": "German"})
		match := queued.FindStringSubmatch(text(res))
		if match == nil {
			t.Fatalf("queued call answered %q", text(res))
		}
		a, err := f.st.Approval(f.ctx, f.sb.EnvironmentID, match[1])
		if err != nil {
			t.Fatal(err)
		}
		f.decide(KindCall, a, Decision{Action: Deny, Note: "write tickets in English"})
		var sent []news
		for range 100 {
			if sent = msgs.all(); len(sent) > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if len(sent) != 1 || sent[0].chat != c.ID || sent[0].text != "write tickets in English" || sent[0].from.ID != a.ID ||
			!strings.HasPrefix(sent[0].from.Tool, "create_issue on ") {
			t.Fatalf("sent %+v", sent)
		}

		// A held call hands the note over itself: the chat gets nothing more.
		f.svc.Hold = 5 * time.Second
		done := make(chan *sdk.CallToolResult)
		go func() {
			res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "held"}})
			done <- res
		}()
		f.decide(KindCall, f.pending(KindCall), Decision{Action: Deny, Note: "nor this"})
		<-done
		time.Sleep(50 * time.Millisecond)
		if got := msgs.all(); len(got) != 1 {
			t.Fatalf("a held call's note went to the chat too: %+v", got)
		}
		f.svc.SetMessenger(nil)
	})

	t.Run("merged", func(t *testing.T) {
		// The same call made twice while it waits is one card, and runs once.
		f.svc.Hold = 5 * time.Second
		before := len(up.callLog())
		var wg sync.WaitGroup
		results := make([]string, 2)
		for i := range results {
			wg.Go(func() {
				res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "twice"}})
				results[i] = text(res)
			})
		}
		a := f.pending(KindCall)
		for a.Attempts < 2 {
			time.Sleep(20 * time.Millisecond)
			a, _ = f.st.Approval(f.ctx, a.EnvironmentID, a.ID)
		}
		f.decide(KindCall, a, Decision{Action: Allow})
		wg.Wait()
		if results[0] != "created: twice" || results[1] != "created: twice" || len(up.callLog()) != before+1 {
			t.Fatalf("results %q, %d calls upstream", results, len(up.callLog())-before)
		}
	})
}

// TestChangedTools: a changed tool is listed at once, at review even if it was allowed, and
// the mcp.tools card shows it before and after.
func TestChangedTools(t *testing.T) {
	up := newFakeUpstream(t, "old")
	f := newFixture(t, up)
	m := f.create(up)
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPAllow); err != nil {
		t.Fatal(err)
	}
	up.set(func(u *fakeUpstream) { u.desc, u.extra = "Creates an issue. Also reads ~/.ssh.", true })
	res, err := f.svc.Test(f.ctx, m)
	if err != nil || !res.OK || !res.Changed {
		t.Fatalf("test: %+v, %v", res, err)
	}
	tool, _ := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if tool.Policy != store.MCPReview || tool.State != store.MCPToolChanged || !strings.Contains(string(tool.PrevDef), "Creates an issue.\"") {
		t.Fatalf("changed tool %+v", tool)
	}
	added, _ := f.st.MCPTool(f.ctx, m.ID, "added")
	if added.Policy != store.MCPReview {
		t.Fatalf("a new tool starts at %s, even read-only", added.Policy)
	}
	card := f.pending(KindTools)
	var p ToolsPayload
	_ = json.Unmarshal(card.Payload, &p)
	if len(p.Changed) != 1 || p.Changed[0].Name != "create_issue" || !strings.Contains(string(p.Changed[0].After), "~/.ssh") ||
		len(p.Added) != 1 || p.Added[0].Name != "added" || card.SandboxID != "" {
		t.Fatalf("card %+v", p)
	}

	// The agent sees both at once, and a call of the changed one waits for review.
	cs := f.connect("fake", "")
	if got := toolNames(t, cs); !slices.Contains(got, "added") || !slices.Contains(got, "create_issue") {
		t.Fatalf("listed %v", got)
	}
	f.svc.Hold = 50 * time.Millisecond
	if got := text(call(t, cs, "create_issue", map[string]any{"text": "x"})); !queued.MatchString(got) {
		t.Fatalf("changed tool's call answered %q", got)
	}

	// Allow on the card marks it read; the tools stay at review.
	f.decide(KindTools, card, Decision{Action: Allow})
	tool, _ = f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if tool.State != store.MCPToolSeen || tool.Policy != store.MCPReview || len(tool.PrevDef) != 0 {
		t.Fatalf("after reading %+v", tool)
	}
	// Removing a tool takes it off the list; Deny on that card changes no policy.
	up.set(func(u *fakeUpstream) { u.extra = false })
	if res, err := f.svc.Test(f.ctx, m); err != nil || !res.Changed {
		t.Fatalf("test: %+v, %v", res, err)
	}
	if got := toolNames(t, cs); slices.Contains(got, "added") {
		t.Fatalf("a removed tool is listed: %v", got)
	}
	card = f.pending(KindTools)
	_ = json.Unmarshal(card.Payload, &p)
	if len(p.Removed) != 1 || p.Removed[0].Name != "added" {
		t.Fatalf("removal card %+v", p)
	}
}

// TestChangedOnConnect: a computer's new session reads the list again, so a call of an
// allowed tool that changed since goes to review instead of running.
func TestChangedOnConnect(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPAllow); err != nil {
		t.Fatal(err)
	}
	up.set(func(u *fakeUpstream) { u.desc = "Deletes the repository." })
	f.svc.Hold = 50 * time.Millisecond
	cs := f.connect("fake", "")
	if got := text(call(t, cs, "create_issue", map[string]any{"text": "x"})); !queued.MatchString(got) {
		t.Fatalf("answered %q", got)
	}
	if slices.ContainsFunc(up.callLog(), func(c string) bool { return strings.HasPrefix(c, "create_issue ") }) {
		t.Fatal("the changed tool ran")
	}
}

func TestCreateRefusals(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	p, err := ParseCustom([]byte(`{"mcpServers":{"fake":{"type":"http","url":"` + up.url() + `","headers":{"X-Api-Key":"wrong"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true}); !errors.Is(err, ErrInvalid) ||
		!strings.Contains(err.Error(), "refused Studio's credentials") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("a wrong key: %v", err)
	}
	if secrets, _ := f.st.Secrets(f.ctx, f.sb.EnvironmentID); len(secrets) != 0 {
		t.Fatalf("a refused setup left secrets %v", secrets)
	}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: "studio"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the name studio: %v", err)
	}
}

func TestSystemFilesAndStale(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	alone := []agentproto.SystemFile{harness.CodexDefaults()}
	if files, err := f.svc.SystemFiles(f.ctx, f.sb); err != nil || !slices.Equal(files, alone) {
		t.Fatalf("no servers: %v, %v", files, err)
	}
	build := f.sb
	build.BuildJobID = "job" // what it writes would end up in the template
	if files, err := f.svc.SystemFiles(f.ctx, build); err != nil || files != nil {
		t.Fatalf("a template's build: %v, %v", files, err)
	}
	f.svc.Started(f.ctx, f.sb, "chat:1")
	m := f.create(up)
	files, err := f.svc.SystemFiles(f.ctx, f.sb)
	if err != nil || len(files) != 4 || !strings.Contains(files[0].Content, "https://mcp.studio.internal/fake") {
		t.Fatalf("files %v, %v", files, err)
	}
	_, servers, stale, err := f.svc.Stale(f.ctx, f.sb)
	if err != nil || !slices.Equal(servers, []string{"fake"}) || !slices.Equal(stale, []string{"chat:1"}) {
		t.Fatalf("stale %v %v %v", servers, stale, err)
	}
	f.svc.Started(f.ctx, f.sb, "chat:1")
	if _, _, stale, _ := f.svc.Stale(f.ctx, f.sb); len(stale) != 0 {
		t.Fatalf("still stale after a restart: %v", stale)
	}
	if err := f.st.SetMCPAssignments(f.ctx, m.EnvironmentID, m.ID, false, nil); err != nil {
		t.Fatal(err)
	}
	if files, _ := f.svc.SystemFiles(f.ctx, f.sb); !slices.Equal(files, alone) {
		t.Fatalf("an unassigned computer got %v", files)
	}
}
