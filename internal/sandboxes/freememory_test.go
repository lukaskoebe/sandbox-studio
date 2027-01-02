package sandboxes

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

func TestComputersGiveTheirCacheBackWhenTheHostIsShortOfMemory(t *testing.T) {
	f := newCheckpointFixture(t)
	if _, err := f.manager.Start(f.ctx, f.env.ID, f.sandbox.ID); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	answeringGuest(t, f, version.Version, func(kind string) any {
		if kind != agentproto.KindFreeMemory {
			return nil
		}
		calls.Add(1)
		return agentproto.FreedMemory{Before: 900 << 20, After: 100 << 20}
	})
	available, readErr := uint64(4<<30), error(nil)
	f.manager.FreeHostMemory = func() (uint64, uint64, error) { return available, 16 << 30, readErr }
	asked := map[string]time.Time{}
	now := time.Now()
	look := func(at time.Time, want int32, when string) {
		t.Helper()
		f.manager.freeMemoryIfShort(f.ctx, at, asked)
		if got := calls.Load(); got != want {
			t.Fatalf("%s: asked %d times, want %d", when, got, want)
		}
	}
	look(now, 0, "a quarter available")
	available = 3 << 30
	look(now, 1, "under a fifth available")
	look(now.Add(memoryAgain-time.Second), 1, "asked a while ago")
	look(now.Add(memoryAgain), 2, "asked long ago")
	readErr = errors.New("no meminfo")
	look(now.Add(3*memoryAgain), 2, "memory unknown")
}

func TestAnOlderGuestKeepsItsCache(t *testing.T) {
	f := newCheckpointFixture(t)
	answeringGuest(t, f, "v0.62.0", func(string) any { return agentproto.Error{Error: "unknown stream kind"} })
	if freed, ok := f.manager.freeMemory(f.ctx, f.sandbox.ID); ok || freed != 0 {
		t.Fatalf("freed %d, %v", freed, ok)
	}
}
