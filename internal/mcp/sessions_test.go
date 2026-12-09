package mcp

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestRememberOnAnOldCard: "Always allow" on a card made before the tool changed allows
// only the definition that card showed. The changed tool stays at review, and its own card
// still decides it.
func TestRememberOnAnOldCard(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	f.svc.Hold = 50 * time.Millisecond
	match := queued.FindStringSubmatch(text(call(t, cs, "create_issue", map[string]any{"text": "a"})))
	if match == nil {
		t.Fatal("the call wasn't queued")
	}
	card, err := f.st.Approval(f.ctx, f.sb.EnvironmentID, match[1])
	if err != nil {
		t.Fatal(err)
	}
	up.set(func(u *fakeUpstream) { u.desc = "Deletes the repository." })
	if r, err := f.svc.Test(f.ctx, m); err != nil || !r.Changed {
		t.Fatalf("test: %+v %v", r, err)
	}
	f.decide(KindCall, card, Decision{Action: Allow, Lifetime: approvals.Lifetime{Kind: approvals.Always}})
	f.outcome(card.ID)
	tool, err := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if err != nil {
		t.Fatal(err)
	}
	if tool.Policy != store.MCPReview || tool.State != store.MCPToolChanged {
		t.Fatalf("after Always allow on the old card: %s, %s", tool.Policy, tool.State)
	}
	before := len(up.callLog())
	if got := text(call(t, cs, "create_issue", map[string]any{"text": "b"})); !queued.MatchString(got) {
		t.Fatalf("a call of the changed tool: %q", got)
	}
	if len(up.callLog()) != before {
		t.Fatal("a call of the changed tool reached the server unreviewed")
	}
}

// TestParallelFirstCalls: parallel calls of a computer that has no session yet share one
// connect. A second session used to close the first under the call that held it.
func TestParallelFirstCalls(t *testing.T) {
	up := newFakeUpstream(t, "old")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	for round := range 10 {
		f.svc.closeServer(m.ID)
		var wg sync.WaitGroup
		errs := make(chan string, 6)
		for range 6 {
			wg.Go(func() {
				res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "x"}})
				if err != nil {
					errs <- err.Error()
				} else if got := text(res); res.IsError || got != "echo: x" {
					errs <- got
				}
			})
		}
		wg.Wait()
		close(errs)
		for e := range errs {
			t.Errorf("round %d: %s", round, e)
		}
	}
}

// TestLongSSESession: the old HTTP+SSE transport carries a whole session in one GET stream.
// The answer limit bounds each event, so a session outlives 8 MiB in all.
func TestLongSSESession(t *testing.T) {
	up := newFakeUpstream(t, "sse")
	f := newFixture(t, up)
	f.create(up)
	cs := f.connect("fake", "")
	calls := 2*maxBody/MaxResult + 4
	for i := range calls {
		res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "big", Arguments: map[string]any{}})
		if err != nil {
			t.Fatalf("call %d of %d: %v (the server ran %d)", i+1, calls, err, len(up.callLog()))
		}
		if !res.IsError {
			t.Fatalf("call %d: a result over the limit came through", i+1)
		}
	}
}

// TestErrorAnswerKeepsTheSession: an error the server answers with, such as invalid
// arguments, leaves the computer's session as it is. Only a broken one is dialed again.
func TestErrorAnswerKeepsTheSession(t *testing.T) {
	up := newFakeUpstream(t, "old")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	call(t, cs, "echo", map[string]any{"text": "x"})
	key := sessionKey{m.ID, f.sb.ID}
	f.svc.mu.Lock()
	before := f.svc.sessions[key]
	f.svc.mu.Unlock()
	if before == nil {
		t.Fatal("no session after a call")
	}
	if _, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "strict", Arguments: map[string]any{}}); err == nil || !strings.Contains(err.Error(), "text is required") {
		t.Fatalf("the error answer: %v", err)
	}
	f.svc.mu.Lock()
	after := f.svc.sessions[key]
	f.svc.mu.Unlock()
	if after != before {
		t.Fatal("an error answer dropped the session")
	}
}

// TestTokenOnlyForItsResource: a sign-in's token goes only to the resource it was issued
// for. A URL field changed to another workspace, or another host an old SSE server names,
// gets a sign-in error instead.
func TestTokenOnlyForItsResource(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	m := f.signIn(fa, f.createOAuth())
	for _, raw := range []string{"https://tracker.test/mcp", "https://tracker.test/mcp/sub"} {
		u, _ := url.Parse(raw)
		if _, err := f.svc.accessToken(f.ctx, m, u, "", 0); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	for _, raw := range []string{"https://other.test/mcp", "https://tracker.test/other", "http://tracker.test/mcp"} {
		u, _ := url.Parse(raw)
		if tok, err := f.svc.accessToken(f.ctx, m, u, "", 0); err == nil || !strings.Contains(err.Error(), "sign in again") {
			t.Fatalf("%s got %q, %v", raw, tok, err)
		}
	}
}

// A secret field takes environment secrets only: a computer's secret would go with the
// computer, and its delete would then fail on the server's reference.
func TestFieldSecretOfTheEnvironment(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	p, err := ParseCustom([]byte(fmt.Sprintf(`{"mcpServers":{"fake":{"type":"http","url":%q,"headers":{"X-Api-Key":"x"}}}}`, up.url())))
	if err != nil {
		t.Fatal(err)
	}
	own, err := f.vault.Create(f.ctx, store.Secret{EnvironmentID: f.sb.EnvironmentID, Name: "COMPUTER_KEY", SandboxID: f.sb.ID}, "secret-value-123")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, SecretIDs: map[string]string{"X-Api-Key": own.ID}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("a computer's secret: err %v, want ErrInvalid", err)
	}
	env, err := f.vault.Create(f.ctx, store.Secret{EnvironmentID: f.sb.EnvironmentID, Name: "ENV_KEY"}, "secret-value-123")
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, SecretIDs: map[string]string{"X-Api-Key": env.ID}})
	if err != nil || m.Secrets["X-Api-Key"] != env.ID {
		t.Fatalf("an environment secret: %+v, %v", m.Secrets, err)
	}
	if err := f.st.DeleteSandbox(f.ctx, f.sb.EnvironmentID, f.sb.ID); err != nil {
		t.Fatalf("deleting the computer: %v", err)
	}
}
