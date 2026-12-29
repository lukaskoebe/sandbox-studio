//go:build linux

package guest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

func TestScreenStates(t *testing.T) {
	var h screenHost
	if s := h.now(); s.State != agentproto.ScreenOff {
		t.Fatalf("at first: %+v", s)
	}
	h.stop() // stopping one that never ran does nothing

	runs := make(chan struct{}, 2)
	run := func(ctx context.Context, state func(string)) error {
		state(agentproto.ScreenOn)
		runs <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	h.start(run)
	<-runs
	h.start(run) // a second start leaves the first alone
	if s := h.now(); s.State != agentproto.ScreenOn || len(runs) != 0 {
		t.Fatalf("running: %+v, %d more runs", s, len(runs))
	}
	h.stop()
	if s := h.now(); s != (agentproto.Screen{State: agentproto.ScreenOff}) {
		t.Fatalf("stopped: %+v", s)
	}

	h.start(func(context.Context, func(string)) error { return errors.New("no display") })
	for i := 0; h.now().State != agentproto.ScreenFailed; i++ {
		if i > 500 {
			t.Fatalf("a failed start: %+v", h.now())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s := h.now(); s.Error != "no display" {
		t.Fatalf("its error: %+v", s)
	}
	h.start(run) // and it starts again after that
	<-runs
	h.stop()
}
