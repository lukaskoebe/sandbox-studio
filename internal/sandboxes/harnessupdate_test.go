package sandboxes

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

func TestHarnessBusy(t *testing.T) {
	f := newCheckpointFixture(t)
	type guest struct {
		sessions []agentproto.Session
		disks    []agentproto.Disk
	}
	room := []agentproto.Disk{{Name: "home", Free: 3 << 30, Total: 4 << 30}, {Name: "root", Free: 3 << 30, Total: 4 << 30}}
	var now atomic.Pointer[guest]
	now.Store(&guest{})
	answeringGuest(t, f, version.Version, func(kind string) any {
		switch kind {
		case agentproto.KindSessions:
			return now.Load().sessions
		case agentproto.KindDisk:
			return now.Load().disks
		}
		return nil
	})
	terminal := func(command string, quiet time.Duration) []agentproto.Session {
		return []agentproto.Session{{Name: "s", Windows: 1, Command: command, Foreground: []string{command}, Activity: time.Now().Add(-quiet).Unix()}}
	}
	for _, tc := range []struct {
		name  string
		guest guest
		want  string
	}{
		{"nothing runs", guest{[]agentproto.Session{}, room}, ""},
		{"the same agent, long quiet", guest{terminal("codex", time.Hour), room}, "it runs in a terminal"},
		{"another agent at work", guest{terminal("claude", time.Minute), room}, "an agent works in a terminal"},
		{"another agent, long quiet", guest{terminal("claude", time.Hour), room}, ""},
		{"a program", guest{terminal("vim", 0), room}, ""},
		{"a full root disk", guest{[]agentproto.Session{}, []agentproto.Disk{{Name: "root", Free: 100 << 20, Total: 4 << 30}}}, "root disk"},
	} {
		now.Store(&tc.guest)
		why, err := f.manager.HarnessBusy(f.ctx, f.sandbox, "codex")
		if err != nil || tc.want == "" && why != "" || !strings.Contains(why, tc.want) {
			t.Errorf("%s: %q, %v, want %q", tc.name, why, err, tc.want)
		}
	}
	now.Store(&guest{[]agentproto.Session{}, room})
	unlock, err := f.manager.tryMutation(f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if why, err := f.manager.HarnessBusy(f.ctx, f.sandbox, "codex"); err != nil || why != "the computer is being changed" {
		t.Errorf("while it is changed: %q, %v", why, err)
	}
}

// The user's update waits while Studio updates the computer by itself.
func TestOneHarnessUpdateAtATime(t *testing.T) {
	f := newCheckpointFixture(t)
	id := f.sandbox.ID
	answeringGuest(t, f, version.Version, func(string) any { return agentproto.Tools{} })
	done, ok := f.manager.BeginHarnessUpdate(id, "codex")
	if !ok || f.manager.HarnessUpdating(id) != "codex" {
		t.Fatal("not marked as being updated")
	}
	if _, ok := f.manager.BeginHarnessUpdate(id, "claude"); ok {
		t.Fatal("two updates of one computer")
	}
	if _, err := f.manager.UpdateHarness(f.ctx, f.env.ID, id, "codex", "0.170.0"); !errors.Is(err, ErrHarnessUpdating) {
		t.Fatalf("the user's update meanwhile: %v", err)
	}
	done()
	if f.manager.HarnessUpdating(id) != "" {
		t.Fatal("still marked")
	}
	if _, err := f.manager.UpdateHarness(f.ctx, f.env.ID, id, "codex", "0.170.0"); err != nil {
		t.Fatalf("the user's update after: %v", err)
	}
}
