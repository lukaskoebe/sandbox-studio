package mcp

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A failing server (docs/mcp.md#a-failing-server): Studio counts each server's failed calls,
// those that couldn't reach it or that it answered with an error of its own, not a tool's own
// isError result nor Studio's refusals. After failAfter of them within failWindow, a server
// Studio runs itself, a package server's processes in its broker VM, is restarted once; a call
// that fails after that, or a remote server's, which has nothing to restart, marks it failing,
// which Home shows. A call that works, or the user's Restart, clears it. It lives in memory: a
// restart of Studio starts every server's processes again anyway.
const (
	failWindow = 5 * time.Minute
	failAfter  = 3
)

// Failure says how a server fails, for its API object.
type Failure struct {
	State string `json:"state" enum:"restarted,failing" doc:"restarted: calls failed, and Studio restarted the server's processes once, which no call since has shown to help or not; failing: calls still fail after that restart, or, for a remote server, which Studio can't restart, they failed in a row. Home shows a failing server"`
	// Calls counts the failed calls since Since.
	Calls       int        `json:"calls" doc:"The failed calls since since"`
	Since       time.Time  `json:"since" doc:"When the first of these failed calls failed"`
	LastError   string     `json:"lastError" doc:"Why the last failed call failed, as the agent was told"`
	LastAt      time.Time  `json:"lastAt" doc:"When the last failed call failed"`
	RestartedAt *time.Time `json:"restartedAt,omitempty" doc:"When Studio restarted the server's processes on its own, after the failures"`
	Restartable bool       `json:"restartable" doc:"Studio runs the server itself, so restartMCPServer starts its processes again; false for a remote server, which it only connects to again"`
}

// failState is a server's failed calls since the last one that worked.
type failState struct {
	recent      []time.Time // the failed calls within failWindow
	calls       int
	since, last time.Time
	lastError   string
	restartedAt time.Time
	failing     bool
}

// shown tells whether the server's object says it fails: once Studio restarted it, or it is
// failing.
func (f *failState) shown() bool { return f != nil && (f.failing || !f.restartedAt.IsZero()) }

type failures struct {
	mu   sync.Mutex
	byID map[string]*failState
}

// restartedError is a call's error after which Studio restarted the server: the agent hears
// it may make the call again.
type restartedError struct {
	err   error
	title string
}

func (e restartedError) Error() string { return e.err.Error() + " " + restartedNote(e.title) }
func (e restartedError) Unwrap() error { return e.err }

func restartedNote(title string) string {
	return "Studio restarted " + title + "; the call can be made again."
}

// configError is a call Studio couldn't make for its own setup of the server, such as a secret
// it can't read or a package that isn't installed: no failure of the server's.
type configError struct{ error }

func (e configError) Unwrap() error { return e.error }

// failedCall tells whether err, a call's error, is the server's failure: it couldn't be
// reached, its connection broke or timed out, or it answered with an error that isn't about
// the call's arguments. A sign-in Studio lacks, a tool that changed, Studio's own setup and a
// call its caller gave up on are none.
func failedCall(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var se configError
	switch {
	case errors.As(err, &se), errors.Is(err, ErrUnauthorized), errors.Is(err, errToolChanged), errors.Is(err, errNoBrokers):
		return false
	}
	var rpc *jsonrpc.Error
	if errors.As(err, &rpc) {
		switch rpc.Code {
		case jsonrpc.CodeInvalidParams, jsonrpc.CodeMethodNotFound, jsonrpc.CodeInvalidRequest:
			return false
		}
	}
	return true
}

// callFailed counts a failed call of a server that started at start, and acts on it: the
// failAfter-th within failWindow restarts a server Studio runs, once, or marks a remote one
// failing; one after the restart marks it failing. restarted tells whether the server was
// restarted since the call started, so it can be made again.
func (s *Service) callFailed(m store.MCPServer, start time.Time, err error) (restarted bool) {
	now := s.now()
	restartable := IsPackage(m)
	s.fails.mu.Lock()
	if s.fails.byID == nil {
		s.fails.byID = map[string]*failState{}
	}
	f := s.fails.byID[m.ID]
	// Failures long ago, which led to nothing shown, start a new count.
	if f != nil && !f.failing && f.last.Before(now.Add(-failWindow)) {
		f = nil
	}
	if f == nil {
		f = &failState{since: now}
		s.fails.byID[m.ID] = f
	}
	before := *f
	if !f.restartedAt.IsZero() && start.Before(f.restartedAt) {
		// The call ran into the restart, or began before it: the server is no worse for it.
		s.fails.mu.Unlock()
		return true
	}
	kept := f.recent[:0]
	for _, at := range f.recent {
		if at.After(now.Add(-failWindow)) {
			kept = append(kept, at)
		}
	}
	f.recent = append(kept, now)
	f.calls++
	f.last, f.lastError = now, err.Error()
	restart := false
	switch {
	case f.failing:
	case !f.restartedAt.IsZero():
		f.failing = true // still failing after Studio's restart
	case len(f.recent) >= failAfter && restartable:
		f.restartedAt, f.recent, restart = now, nil, true
	case len(f.recent) >= failAfter:
		f.failing = true
	}
	shown, calls, nowFailing := f.shown() || before.shown(), f.calls, f.failing && !before.failing
	s.fails.mu.Unlock()
	if restart {
		s.log().Info("restarting an MCP server whose calls fail", "mcp", m.Slug, "calls", calls, "err", err)
		s.closeServer(m.ID)
	} else if nowFailing {
		s.log().Warn("an MCP server's calls fail", "mcp", m.Slug, "calls", calls, "err", err)
	}
	if shown {
		s.publish(m.EnvironmentID, m.ID)
	}
	return restart
}

// callWorked clears a server's failed calls: it answered.
func (s *Service) callWorked(m store.MCPServer) {
	s.fails.mu.Lock()
	f := s.fails.byID[m.ID]
	delete(s.fails.byID, m.ID)
	s.fails.mu.Unlock()
	if f.shown() {
		s.publish(m.EnvironmentID, m.ID)
	}
}

// Failing says how a server fails, nil while Studio hasn't acted on its failed calls.
func (s *Service) Failing(m store.MCPServer) *Failure {
	s.fails.mu.Lock()
	defer s.fails.mu.Unlock()
	f := s.fails.byID[m.ID]
	if !f.shown() {
		return nil
	}
	out := &Failure{State: "restarted", Calls: f.calls, Since: f.since.UTC(), LastError: f.lastError, LastAt: f.last.UTC(), Restartable: IsPackage(m)}
	if f.failing {
		out.State = "failing"
	}
	if !f.restartedAt.IsZero() {
		at := f.restartedAt.UTC()
		out.RestartedAt = &at
	}
	return out
}

// Restart is the user's Restart of a server: a package server's processes end, and the next
// call starts them again; a remote server's sessions close, and the next call connects again.
// Either way, the count of its failed calls starts over.
func (s *Service) Restart(ctx context.Context, m store.MCPServer) error {
	switch {
	case s.Installing(m.ID):
		return ErrInstalling
	case m.Status == "off":
		return invalid("%s is off: turn it on first", m.Title)
	}
	s.closeServer(m.ID)
	s.fails.mu.Lock()
	delete(s.fails.byID, m.ID)
	s.fails.mu.Unlock()
	s.publish(m.EnvironmentID, m.ID)
	return nil
}
