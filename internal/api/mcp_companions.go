package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The companion programs of a package server (docs/mcp.md#companion-programs): restart, log
// and terminal. Their configuration is the server's companions, on getMCPServer and
// updateMCPServer; how each stands is its companionStates.

type mcpCompanionPath struct {
	Env  string `path:"env" doc:"Environment ID"`
	ID   string `path:"id" doc:"MCP server ID"`
	Name string `path:"name" doc:"The companion program's name"`
}

// MCPCompanionLog is a companion program's output.
type MCPCompanionLog struct {
	Output string `json:"output" doc:"The tail of the program's output since the broker VM started, as plain text, the values of its secrets masked. Empty while the broker VM is stopped"`
}

func (s *Server) registerMCPCompanions(api huma.API, tags []string) {
	huma.Register(api, huma.Operation{
		OperationID: "restartMCPCompanion", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/companions/{name}/restart", Tags: tags,
		Description: "Starts a package server's companion program again at once. While the server's broker VM is stopped, it starts the VM with all the server's companions; " +
			"a companion that runs with the server then stops with the VM once it is idle. 409 while an install runs, 422 when the server is off or the companion " +
			"isn't installed from its current source.",
	}, func(ctx context.Context, in *mcpCompanionPath) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if err := svc.RestartCompanion(ctx, m, in.Name); err != nil {
			return nil, mcpError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getMCPCompanionLog", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}/companions/{name}/log", Tags: tags,
		Description: "The tail of a companion program's output, as plain text. It can show what the program shows on its terminal, such as a sign-in code, " +
			"so it takes the terminal's tier.",
	}, func(ctx context.Context, in *mcpCompanionPath) (*struct{ Body MCPCompanionLog }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		out, err := svc.CompanionLog(ctx, m, in.Name)
		if err != nil {
			return nil, mcpError(err)
		}
		return &struct{ Body MCPCompanionLog }{MCPCompanionLog{Output: out}}, nil
	})
}

// attachCompanionTerminal bridges a websocket to a companion program's terminal: its screen,
// and keys to it, as attachTerminal does a computer's; never a shell. When the program exits
// the terminal says so and Studio starts it again; the socket closes with "exited" once the
// companion no longer runs. 409 while the broker VM is stopped.
func (s *Server) attachCompanionTerminal(w http.ResponseWriter, r *http.Request) {
	if !socketOrigin(w, r) {
		return
	}
	svc, m, err := s.mcpServer(r.Context(), r.PathValue("env"), r.PathValue("id"))
	if err != nil {
		http.Error(w, "MCP server not found", http.StatusNotFound)
		return
	}
	cols, _ := strconv.ParseUint(r.URL.Query().Get("cols"), 10, 16)
	rows, _ := strconv.ParseUint(r.URL.Query().Get("rows"), 10, 16)
	pty, release, err := svc.CompanionTerminal(r.Context(), m, r.PathValue("name"), uint16(cols), uint16(rows))
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "companion program not found", http.StatusNotFound)
		return
	case errors.Is(err, mcp.ErrBrokerStopped), errors.Is(err, agentchan.ErrNotConnected):
		http.Error(w, mcp.ErrBrokerStopped.Error(), http.StatusConflict)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer release()
	bridgeTerminal(w, r, pty)
}
