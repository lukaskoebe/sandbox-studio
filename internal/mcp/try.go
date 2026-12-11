package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// UserComputer is the caller of the user's own calls from a server's page (Try): their
// session with the server, and for a package server the process in its broker VM that runs
// them, ~/mcp/<server>/you. It is no sandbox ID, so no computer's session is used or stopped.
const UserComputer = "you"

// DecidedByYou marks a call the user made themselves in a server's call log.
const DecidedByYou = "you"

// DecidedByNotify marks a call Studio made to tell the user something elsewhere
// (internal/notify), in a server's call log.
const DecidedByNotify = "notify"

// TryResult is what became of the user's own call of a tool.
type TryResult struct {
	OK bool  `json:"ok" doc:"The server answered and its result isn't an error"`
	Ms int64 `json:"ms" doc:"How long the call took"`
	// Result is the server's CallToolResult, cleaned as an agent's is.
	Result  json.RawMessage `json:"result,omitempty" doc:"The server's answer (an MCP CallToolResult), cleaned of what a person can't see and with Studio's secrets masked, as agents get it"`
	Removed string          `json:"removed,omitempty" doc:"What the cleaning took out, when it took something"`
	Error   string          `json:"error,omitempty" doc:"Why the call didn't reach the server or got no answer"`
}

// ErrToolUnknown is a call of a tool the server doesn't list.
var ErrToolUnknown = errors.New("the server lists no such tool")

// TryTool runs one call of a tool as the user, from the server's page: no review, no
// computer's limits, whatever the tool's policy, as it is the user's own action. It goes the
// way an agent's call goes to the server, so its result is cleaned and masked the same
// (callUpstream), and it is logged with the caller DecidedByYou. A server that is off or
// installing is refused with ErrServerBusy; arguments that aren't an object with ErrInvalid.
func (s *Service) TryTool(ctx context.Context, m store.MCPServer, name string, args json.RawMessage) (TryResult, error) {
	return s.ownCall(ctx, m, name, args, DecidedByYou)
}

// Notify runs one call of a tool for Studio's notifications elsewhere (internal/notify), as
// TryTool runs the user's: no review and no computer's limits, as it is Studio's own call of
// the tool the user picked for it. It is logged with the caller DecidedByNotify.
func (s *Service) Notify(ctx context.Context, m store.MCPServer, name string, args json.RawMessage) (TryResult, error) {
	return s.ownCall(ctx, m, name, args, DecidedByNotify)
}

// ownCall is a call of the user's or Studio's own, logged as decidedBy.
func (s *Service) ownCall(ctx context.Context, m store.MCPServer, name string, args json.RawMessage, decidedBy string) (TryResult, error) {
	switch m.Status {
	case "off":
		return TryResult{}, fmt.Errorf("%w: %s is off; turn it on to try its tools", ErrServerBusy, m.Title)
	case "installing":
		return TryResult{}, fmt.Errorf("%w: %s installs now; try again once it is ready", ErrServerBusy, m.Title)
	}
	if err := checkArgs(args); err != nil {
		return TryResult{}, fmt.Errorf("%w: a tool's arguments are a JSON object", ErrInvalid)
	}
	for try := 0; ; try++ {
		t, err := s.Store.MCPTool(ctx, m.ID, name)
		if errors.Is(err, store.ErrNotFound) || err == nil && t.State == store.MCPToolRemoved {
			return TryResult{}, ErrToolUnknown
		}
		if err != nil {
			return TryResult{}, err
		}
		start := time.Now()
		res, err := s.callUpstream(ctx, m, UserComputer, t.Name, t.Hash, args)
		if errors.Is(err, errToolChanged) && try == 0 {
			// The session's new list changed the tool: it is at review again for agents, and the
			// user's call runs with the definition they see once the page shows it.
			continue
		}
		took := time.Since(start)
		out := TryResult{Ms: took.Milliseconds()}
		status := "ok"
		if err != nil {
			status = "error"
			out.Error = tryError(m, err)
		} else {
			plain, src, _ := takeSource(res)
			out.Removed = src.note()
			if out.Result, err = json.Marshal(plain); err != nil {
				return TryResult{}, err
			}
			out.OK = !plain.IsError
			if plain.IsError {
				status = "error"
			}
		}
		s.logOwn(m, t.Name, args, status, took, decidedBy)
		return out, nil
	}
}

// tryError says why the user's call failed, in words for them rather than for an agent.
func tryError(m store.MCPServer, err error) string {
	var rpc *jsonrpc.Error
	switch {
	case errors.Is(err, ErrUnauthorized) && m.Auth == "oauth":
		return "Studio's sign-in to " + m.Title + " ran out or lacks access: sign in again under Access."
	case errors.Is(err, ErrUnauthorized):
		return m.Title + " refused Studio's credentials: check them in Setup, under Runtime."
	case errors.Is(err, errToolChanged):
		return "The tool's definition changed just now, so the call wasn't made: its card on Home shows how."
	case errors.As(err, &rpc):
		return m.Title + ": " + rpc.Message
	}
	return "Studio couldn't reach " + m.Title + ": " + err.Error()
}

// ErrServerBusy is a server that can't take the user's call now: off, or installing.
var ErrServerBusy = errors.New("the server can't take calls now")

// logOwn logs the user's or Studio's own call, for the server's page to show as theirs.
func (s *Service) logOwn(m store.MCPServer, tool string, args json.RawMessage, status string, took time.Duration, decidedBy string) {
	hash, _, _ := argsHash(args)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Store.AddMCPCall(ctx, store.MCPCall{MCPID: m.ID, Tool: tool, ArgsHash: hash, DecidedBy: decidedBy, Status: status,
		Ms: took.Milliseconds()}); err != nil {
		s.log().Debug("logging an MCP call", "mcp", m.Slug, "err", err)
	}
	s.publish(m.EnvironmentID, m.ID)
}
