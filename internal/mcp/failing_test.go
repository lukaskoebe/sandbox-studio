package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestFailedCall(t *testing.T) {
	ctx := context.Background()
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for _, c := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"a broken connection", ctx, errors.New("connection reset by peer"), true},
		{"a server's internal error", ctx, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "the database is down"}, true},
		{"a server's own code", ctx, &jsonrpc.Error{Code: -32001, Message: "upstream timeout"}, true},
		{"a timeout", ctx, context.DeadlineExceeded, true},
		{"invalid arguments", ctx, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "text is required"}, false},
		{"an unknown method", ctx, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound}, false},
		{"Studio's sign-in", ctx, &refusedError{code: 401}, false},
		{"a changed tool", ctx, errToolChanged, false},
		{"Studio's own setup", ctx, configError{errors.New("the secret of field key: not found")}, false},
		{"no broker VMs", ctx, errNoBrokers, false},
		{"a caller that gave up", gone, errors.New("connection reset by peer"), false},
	} {
		if got := failedCall(c.ctx, c.err); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestFailingRemoteServer: a remote server's calls that fail with its own errors count; the
// third within five minutes marks it failing, with nothing to restart, and a call that works
// clears it. A tool's isError result and invalid arguments don't count.
func TestFailingRemoteServer(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	now := time.Now()
	f.svc.clock = func() time.Time { return now }

	// Neither a tool's own failure nor the agent's bad arguments is the server's.
	up.set(func(u *fakeUpstream) {
		u.echo = func(map[string]any) *sdk.CallToolResult { return errorResult("no such issue") }
	})
	for range 4 {
		if res := call(t, cs, "echo", map[string]any{"text": "x"}); !res.IsError {
			t.Fatal("echo's own error didn't come through")
		}
		if _, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "strict", Arguments: map[string]any{}}); err == nil {
			t.Fatal("strict took its arguments")
		}
	}
	if fl := f.svc.Failing(m); fl != nil {
		t.Fatalf("failing after a tool's own errors: %+v", fl)
	}

	up.set(func(u *fakeUpstream) {
		u.fail = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "the database is down"}
	})
	for i := range 3 {
		_, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "x"}})
		if err == nil || !strings.Contains(err.Error(), "the database is down") || strings.Contains(err.Error(), "restarted") {
			t.Fatalf("failed call %d: %v", i, err)
		}
		fl := f.svc.Failing(m)
		if i < 2 && fl != nil {
			t.Fatalf("shown after %d failed calls: %+v", i+1, fl)
		}
		now = now.Add(time.Minute)
	}
	fl := f.svc.Failing(m)
	if fl == nil || fl.State != "failing" || fl.Calls != 3 || fl.Restartable || fl.RestartedAt != nil || !strings.Contains(fl.LastError, "the database is down") {
		t.Fatalf("after three failed calls: %+v", fl)
	}

	// One that works clears it.
	up.set(func(u *fakeUpstream) { u.fail, u.echo = nil, nil })
	call(t, cs, "echo", map[string]any{"text": "x"})
	if fl := f.svc.Failing(m); fl != nil {
		t.Fatalf("still failing after a call worked: %+v", fl)
	}

	// Three failed calls spread over more than five minutes don't make it failing.
	up.set(func(u *fakeUpstream) { u.fail = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "down"} })
	for range 3 {
		_, _ = cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "x"}})
		now = now.Add(3 * time.Minute)
	}
	if fl := f.svc.Failing(m); fl != nil {
		t.Fatalf("failing after calls minutes apart: %+v", fl)
	}

	// The user's Restart clears it too.
	for range 3 {
		_, _ = cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "x"}})
	}
	if fl := f.svc.Failing(m); fl == nil || fl.State != "failing" {
		t.Fatalf("not failing after three calls in a row: %+v", fl)
	}
	if err := f.svc.Restart(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if fl := f.svc.Failing(m); fl != nil {
		t.Fatalf("failing after Restart: %+v", fl)
	}
}

// TestFailingPackageServer: a server Studio runs is restarted once, on the third failed call
// within five minutes, which says so; the call cut short by it says so too, without counting;
// a call that fails after the restart marks it failing, and no second restart comes.
func TestFailingPackageServer(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	call(t, cs, "echo", map[string]any{"text": "x"}) // a session to close
	if f.svc.liveSession(m.ID) == nil {
		t.Fatal("no session")
	}
	now := time.Now()
	f.svc.clock = func() time.Time { return now }
	pkg := m
	pkg.Target = "package:0"
	boom := errors.New("the server's process: EOF")

	inFlight := now
	for i := range 2 {
		if f.svc.callFailed(pkg, now, boom) {
			t.Fatalf("restarted after %d failed calls", i+1)
		}
		now = now.Add(time.Minute)
	}
	if !f.svc.callFailed(pkg, now, boom) {
		t.Fatal("not restarted after three failed calls")
	}
	if f.svc.liveSession(m.ID) != nil {
		t.Fatal("the restart left the server's session open")
	}
	fl := f.svc.Failing(pkg)
	if fl == nil || fl.State != "restarted" || fl.RestartedAt == nil || !fl.Restartable || fl.Calls != 3 {
		t.Fatalf("after the restart: %+v", fl)
	}
	// What the agent hears of the call that made Studio restart it.
	err := f.svc.upstreamError(pkg, restartedError{err: boom, title: pkg.Title})
	if want := "Studio restarted " + pkg.Title + "; the call can be made again."; !strings.HasSuffix(err.Error(), want) || !strings.Contains(err.Error(), "EOF") {
		t.Fatalf("the agent's error: %v", err)
	}
	rpc := f.svc.upstreamError(pkg, restartedError{err: &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "down"}, title: pkg.Title})
	if !strings.HasSuffix(rpc.Error(), "the call can be made again.") || !strings.Contains(rpc.Error(), "down") {
		t.Fatalf("the agent's error for a JSON-RPC one: %v", rpc)
	}
	if restartedError := (restartedError{err: boom, title: "Tracker"}); !strings.HasSuffix(restartedError.Error(), "Studio restarted Tracker; the call can be made again.") {
		t.Fatalf("an approved call's error: %v", restartedError)
	}

	// A call that began before the restart ran into it: it may be made again, and isn't counted.
	if !f.svc.callFailed(pkg, inFlight, boom) {
		t.Fatal("a call cut short by the restart wasn't told")
	}
	if fl := f.svc.Failing(pkg); fl.State != "restarted" || fl.Calls != 3 {
		t.Fatalf("a call cut short by the restart counted: %+v", fl)
	}

	// Still failing after the restart: failing, and Studio doesn't restart it again.
	now = now.Add(time.Second)
	for range 4 {
		if f.svc.callFailed(pkg, now, fmt.Errorf("the server's process: %w", boom)) {
			t.Fatal("restarted a second time")
		}
	}
	if fl := f.svc.Failing(pkg); fl.State != "failing" || fl.Calls != 7 || fl.RestartedAt == nil {
		t.Fatalf("still failing after the restart: %+v", fl)
	}
	f.svc.callWorked(pkg)
	if fl := f.svc.Failing(pkg); fl != nil {
		t.Fatalf("after a call worked: %+v", fl)
	}
}

// TestRestartOff: Restart refuses a server that is off.
func TestRestartOff(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	m.Status = "off"
	if err := f.svc.Restart(f.ctx, m); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Restart of an off server: %v", err)
	}
}
