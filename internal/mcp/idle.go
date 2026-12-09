package mcp

import (
	"context"
	"fmt"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A package server's broker VM starts at the first call that needs it and stops once it sat
// idle for the server's Stop when idle for (MCPServer.StopIdleMinutes, brokerIdle by default):
// no call, no install, no open companion terminal and no companion in keep mode. A call through
// one of its processes holds both up while it runs, however long it takes, and the idle time
// starts when it ends; a process closes after processIdle without calls, or sooner when the VM
// stops sooner.

// maxStopIdle is the longest idle time the user can set short of Never.
const maxStopIdle = 24 * 60

// stopIdleFor is how long a server's broker VM may sit idle; 0 is never.
func stopIdleFor(m store.MCPServer) time.Duration {
	switch {
	case m.StopIdleMinutes < 0:
		return 0
	case m.StopIdleMinutes == 0:
		return brokerIdle
	}
	return time.Duration(m.StopIdleMinutes) * time.Minute
}

// processIdleFor is how long a computer's process of a server lives without calls: processIdle,
// or the VM's own idle time when that is shorter.
func processIdleFor(m store.MCPServer) time.Duration {
	if d := stopIdleFor(m); d > 0 && d < processIdle {
		return d
	}
	return processIdle
}

// Broker VM states, as BrokerState says them.
const (
	BrokerRunning = "running"
	BrokerStopped = "stopped"
)

// What holds a broker VM up however idle it is.
const (
	HeldByKeep     = "keep"     // a companion in keep mode
	HeldByInstall  = "install"  // an install runs
	HeldByTerminal = "terminal" // a companion's terminal is open
)

// BrokerState is how a package server's broker VM stands, for the server's page.
type BrokerState struct {
	State string `json:"state" enum:"running,stopped" doc:"running also covers a VM that is starting"`
	// Processes counts the computers' processes of the server that run in it.
	Processes int `json:"processes" doc:"The computers' processes of the server that run in the VM now"`
	// StopsAt is when Studio stops it unless a call comes first.
	StopsAt *time.Time `json:"stopsAt,omitempty" doc:"When Studio stops the VM unless a call comes first; absent while it is stopped, held up, or set to never stop"`
	HeldBy  string     `json:"heldBy,omitempty" enum:"keep,install,terminal" doc:"What keeps the VM running however idle it is: a companion in keep mode, an install, or an open companion terminal"`
}

// BrokerStateOf says how a package server's broker VM stands; nil for a remote server or a
// Studio that runs no VMs.
func (s *Service) BrokerStateOf(ctx context.Context, m store.MCPServer) *BrokerState {
	if !IsPackage(m) || s.Brokers == nil {
		return nil
	}
	out := &BrokerState{State: BrokerStopped}
	if m.BrokerID != "" {
		if _, st, err := s.Brokers.BrokerStatus(ctx, m.EnvironmentID, m.ID); err == nil && brokerRuns(st) {
			out.State = BrokerRunning
		}
	}
	s.mu.Lock()
	calling := false
	for k, u := range s.sessions {
		if k.mcpID == m.ID && u.proc != nil {
			out.Processes++
			calling = calling || u.calls > 0
		}
	}
	use, used := s.brokers.used[m.ID]
	switch {
	case s.brokers.installs[m.ID] != nil:
		out.HeldBy = HeldByInstall
	case s.brokers.viewers[m.ID] > 0:
		out.HeldBy = HeldByTerminal
	}
	s.mu.Unlock()
	if out.HeldBy == "" && keepsRunning(m) {
		out.HeldBy = HeldByKeep
	}
	// A call under way isn't idle time: the clock starts when it ends.
	if idle := stopIdleFor(m); out.State == BrokerRunning && out.HeldBy == "" && idle > 0 && used && !calling {
		// The idle job runs once a minute: the VM stops at the first run past the time.
		at := use.at.Add(idle).Truncate(time.Second)
		if now := time.Now(); at.Before(now) {
			at = now.Truncate(time.Second)
		}
		out.StopsAt = &at
	}
	return out
}

// SetStopIdle sets how long the server's broker VM may sit idle, in minutes: 0 is the default,
// -1 never. The server's processes that run take the new time at once.
func (s *Service) SetStopIdle(ctx context.Context, m store.MCPServer, minutes int) (store.MCPServer, error) {
	if !IsPackage(m) {
		return m, invalid("only a local server runs in a VM of its own")
	}
	if minutes < -1 || minutes > maxStopIdle {
		return m, invalid("stop when idle is a number of minutes up to %d, 0 for the default or -1 for never", maxStopIdle)
	}
	if err := s.Store.SetMCPStopIdle(ctx, m.EnvironmentID, m.ID, minutes); err != nil {
		return m, err
	}
	next, err := s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
	if err != nil {
		return next, err
	}
	idle := processIdleFor(next)
	s.mu.Lock()
	for k, u := range s.sessions {
		if k.mcpID == m.ID && u.proc != nil {
			u.idle = idle
		}
	}
	s.mu.Unlock()
	s.publish(m.EnvironmentID, m.ID)
	return next, nil
}

// StopBrokerNow stops a server's broker VM at the user's word, with its processes: the next
// call starts it again. A VM a companion in keep mode holds up, or one an install runs in,
// isn't stopped.
func (s *Service) StopBrokerNow(ctx context.Context, m store.MCPServer) error {
	if !IsPackage(m) {
		return invalid("only a local server runs in a VM of its own")
	}
	if s.Brokers == nil {
		return errNoBrokers
	}
	if s.Installing(m.ID) {
		return ErrInstalling
	}
	if keepsRunning(m) {
		return invalid("a companion set to Keep running holds %s's VM up: Studio would start it again within a minute. Set the companion to run With the server first", m.Title)
	}
	s.closeServer(m.ID)
	s.stopBroker(ctx, m)
	s.log().Info("stopped an MCP broker VM at the user's word", "mcp", m.Slug)
	return nil
}

// stopIdleNote says when a server's VM stops, for logs and errors.
func stopIdleNote(m store.MCPServer) string {
	if d := stopIdleFor(m); d > 0 {
		return fmt.Sprintf("after %s idle", d)
	}
	return "never"
}
