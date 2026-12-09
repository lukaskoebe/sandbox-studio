package mcp

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStopIdle: each server's broker VM stops after its own idle time, or never; the processes
// follow a shorter time; Stop now stops it at once, and the next call starts it again.
func TestStopIdle(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	brokers, _ := f.brokered()
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); m.Status != "ready" {
		t.Fatalf("installed %+v", m)
	}
	if st := f.svc.BrokerStateOf(f.ctx, m); st == nil || st.State != BrokerStopped || st.StopsAt != nil {
		t.Fatalf("after the install %+v", st)
	}
	// idle sets when the server's broker VM and processes were last used.
	idle := func(ago time.Duration) {
		f.svc.mu.Lock()
		for _, u := range f.svc.sessions {
			u.used.Store(time.Now().Add(-ago).Unix())
		}
		for id, u := range f.svc.brokers.used {
			u.at = time.Now().Add(-ago)
			f.svc.brokers.used[id] = u
		}
		f.svc.mu.Unlock()
		if err := f.svc.closeIdle(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	cs := f.connect("tracker", "")
	use := func() {
		t.Helper()
		call(t, cs, "whoami", nil)
		if !brokers.runs(m.ID) {
			t.Fatal("the call didn't start the VM")
		}
	}

	// The default: 10 minutes.
	use()
	st := f.svc.BrokerStateOf(f.ctx, m)
	if st.State != BrokerRunning || st.Processes != 1 || st.HeldBy != "" || st.StopsAt == nil ||
		time.Until(*st.StopsAt) < 9*time.Minute || time.Until(*st.StopsAt) > brokerIdle {
		t.Fatalf("running %+v", st)
	}

	for _, bad := range []int{-2, maxStopIdle + 1} {
		if _, err := f.svc.SetStopIdle(f.ctx, m, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%d minutes: %v", bad, err)
		}
	}

	// 30 minutes: the process closes after its own 10, the VM runs on until 30.
	if m, err = f.svc.SetStopIdle(f.ctx, m, 30); err != nil || m.StopIdleMinutes != 30 {
		t.Fatalf("set 30: %+v %v", m, err)
	}
	idle(11 * time.Minute)
	if f.svc.liveSession(m.ID) != nil || !brokers.runs(m.ID) {
		t.Fatal("after 11 idle minutes of 30, the process runs or the VM stopped")
	}
	idle(31 * time.Minute)
	if brokers.runs(m.ID) {
		t.Fatal("after 31 idle minutes of 30, the VM runs")
	}

	// 2 minutes: the process that runs takes the shorter time at once, and the VM stops with it.
	use()
	if m, err = f.svc.SetStopIdle(f.ctx, m, 2); err != nil {
		t.Fatal(err)
	}
	if u := f.svc.liveSession(m.ID); u == nil || u.idle != 2*time.Minute {
		t.Fatalf("the process's idle time %v", u)
	}
	idle(90 * time.Second)
	if !brokers.runs(m.ID) {
		t.Fatal("after 90 idle seconds of 2 minutes, the VM stopped")
	}
	idle(3 * time.Minute)
	if f.svc.liveSession(m.ID) != nil || brokers.runs(m.ID) {
		t.Fatal("after 3 idle minutes of 2, the process or VM runs")
	}

	// Never: the process closes, the VM runs on.
	use()
	if m, err = f.svc.SetStopIdle(f.ctx, m, -1); err != nil {
		t.Fatal(err)
	}
	if st := f.svc.BrokerStateOf(f.ctx, m); st.State != BrokerRunning || st.StopsAt != nil {
		t.Fatalf("set to never %+v", st)
	}
	idle(48 * time.Hour)
	if f.svc.liveSession(m.ID) != nil || !brokers.runs(m.ID) {
		t.Fatal("set to never, the process runs on or the VM stopped")
	}

	// Stop now, with its processes; the next call starts it again.
	use()
	if err := f.svc.StopBrokerNow(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if f.svc.liveSession(m.ID) != nil || brokers.runs(m.ID) {
		t.Fatal("Stop now left the process or the VM")
	}
	if st := f.svc.BrokerStateOf(f.ctx, m); st.State != BrokerStopped || st.Processes != 0 {
		t.Fatalf("stopped %+v", st)
	}
	use()

	// A remote server has no VM.
	remote := f.create(newFakeUpstream(t, "new"))
	if st := f.svc.BrokerStateOf(f.ctx, remote); st != nil {
		t.Fatalf("a remote server's VM %+v", st)
	}
	if _, err := f.svc.SetStopIdle(f.ctx, remote, 5); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a remote server's idle time: %v", err)
	}
	if err := f.svc.StopBrokerNow(f.ctx, remote); !errors.Is(err, ErrInvalid) {
		t.Fatalf("stopping a remote server's VM: %v", err)
	}
}

// TestStopIdleLongCall: a call that runs longer than a short Stop when idle holds up its
// process and its broker VM, and the idle time starts when it ends.
func TestStopIdleLongCall(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	brokers, guest := f.brokered()
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); m.Status != "ready" {
		t.Fatalf("installed %+v", m)
	}
	if m, err = f.svc.SetStopIdle(f.ctx, m, 1); err != nil {
		t.Fatal(err)
	}
	// idle sets when the server's process and VM were last used, then runs the idle job.
	idle := func(ago time.Duration) {
		t.Helper()
		f.svc.mu.Lock()
		for _, u := range f.svc.sessions {
			u.used.Store(time.Now().Add(-ago).Unix())
		}
		for id, u := range f.svc.brokers.used {
			u.at = time.Now().Add(-ago)
			f.svc.brokers.used[id] = u
		}
		f.svc.mu.Unlock()
		if err := f.svc.closeIdle(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	hold, held := make(chan struct{}), make(chan struct{}, 1)
	release := sync.OnceFunc(func() { close(hold) })
	defer release()
	guest.set(func(g *fakeGuest) { g.hold, g.held = hold, held })
	cs := f.connect("tracker", "")
	type result struct {
		res *sdk.CallToolResult
		err error
	}
	got := make(chan result, 1)
	go func() {
		res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "whoami", Arguments: map[string]any{}})
		got <- result{res, err}
	}()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the call didn't reach the process")
	}

	// Three minutes into a call, with a minute's Stop when idle: nothing stops.
	idle(3 * time.Minute)
	if f.svc.liveSession(m.ID) == nil || !brokers.runs(m.ID) {
		t.Fatal("a call under way lost its process or VM")
	}
	if st := f.svc.BrokerStateOf(f.ctx, m); st.State != BrokerRunning || st.StopsAt != nil {
		t.Fatalf("during the call %+v", st)
	}
	release()
	r := <-got
	if r.err != nil || r.res.IsError || !strings.Contains(r.res.Content[0].(*sdk.TextContent).Text, "computer=") {
		t.Fatalf("the long call: %+v %v", r.res, r.err)
	}

	// The idle time starts when the call ends.
	if err := f.svc.closeIdle(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.svc.liveSession(m.ID) == nil || !brokers.runs(m.ID) {
		t.Fatal("the process or VM stopped as the call ended")
	}
	if st := f.svc.BrokerStateOf(f.ctx, m); st.StopsAt == nil || time.Until(*st.StopsAt) < 30*time.Second {
		t.Fatalf("after the call %+v", st)
	}
	idle(2 * time.Minute)
	if f.svc.liveSession(m.ID) != nil || brokers.runs(m.ID) {
		t.Fatal("2 idle minutes after the call, the process or VM runs")
	}
}
