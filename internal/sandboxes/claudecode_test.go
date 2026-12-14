package sandboxes

import (
	"bufio"
	"net"
	"sync"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// installGuest answers KindTools with tools, and KindHarnessUpdate by recording the version
// asked for, once release lets it.
type installGuest struct {
	mu      sync.Mutex
	tools   agentproto.Tools
	asked   []string
	release chan struct{}
}

func (g *installGuest) answer(st net.Conn) {
	defer st.Close()
	br := bufio.NewReader(st)
	var h agentproto.Header
	if agentproto.ReadJSONLine(br, &h) != nil {
		return
	}
	switch h.Kind {
	case agentproto.KindTools:
		g.mu.Lock()
		tools := g.tools
		g.mu.Unlock()
		_ = agentproto.WriteJSONLine(st, tools)
	case agentproto.KindHarnessUpdate:
		var req agentproto.HarnessUpdate
		if agentproto.ReadJSONLine(br, &req) != nil {
			return
		}
		if g.release != nil {
			<-g.release
		}
		g.mu.Lock()
		if req.Adapter {
			g.asked = append(g.asked, req.Version)
		}
		tools := g.tools
		g.mu.Unlock()
		_ = agentproto.WriteJSONLine(st, tools)
	}
}

// A computer installs Claude Code when it has none, and only Claude's chat adapter when it has
// Claude Code but not the adapter, as after a rebase; npm's registry is open to it only while
// that runs.
func TestClaudeInstallTakesTheAdapterToo(t *testing.T) {
	f := newCheckpointFixture(t)
	g := &installGuest{}
	connectFakeGuest(t, f.manager.Hub, f.sandbox.ID, g.answer)
	install := func(tools agentproto.Tools) []string {
		t.Helper()
		g.mu.Lock()
		g.tools, g.asked = tools, nil
		g.mu.Unlock()
		if err := f.manager.installClaude(f.sandbox); err != nil {
			t.Fatal(err)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.asked
	}
	claude := []agentproto.HarnessVersion{{Harness: "claude", Version: "2.1.400"}}
	if got := install(agentproto.Tools{Harnesses: claude, ClaudeACP: "0.107.3"}); len(got) != 0 {
		t.Fatalf("both there: %v", got)
	}
	if got := install(agentproto.Tools{Harnesses: claude}); len(got) != 1 || got[0] != "2.1.400" {
		t.Fatalf("the adapter only: %v", got)
	}
	if got := install(agentproto.Tools{}); len(got) != 1 || got[0] != agentproto.ClaudeCodeVersion {
		t.Fatalf("neither: %v", got)
	}

	g.release = make(chan struct{})
	f.manager.claude.mu.Lock()
	in := f.manager.startClaudeInstall(f.sandbox)
	f.manager.claude.mu.Unlock()
	if !f.manager.ClaudeInstalling(f.sandbox.ID) {
		t.Fatal("not installing while the install runs")
	}
	close(g.release)
	<-in.done
	if f.manager.ClaudeInstalling(f.sandbox.ID) || in.err != nil {
		t.Fatalf("installing after it ended: %v", in.err)
	}
}
