package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/coder/websocket"
	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
)

// Studio's login window for a sign-in a local server's program asked for
// (docs/mcp.md#the-login-window): the user opens it, Studio streams its browser over
// .../window/live, and it ends when the program takes the answer, the user closes it or the
// sign-in runs out.

type mcpWindowIn struct {
	Env     string `path:"env" doc:"Environment ID"`
	ID      string `path:"id" doc:"MCP server ID"`
	Attempt string `path:"attempt" doc:"The sign-in's ID, from the mcp.login card or the server's waiting sign-in"`
}

// mcpWindowError maps the login window's errors on top of mcpLoginError's.
func mcpWindowError(err error) error {
	switch {
	case errors.Is(err, mcp.ErrNoWindow):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, mcp.ErrTooManyWindows):
		return huma.Error429TooManyRequests(err.Error())
	}
	return mcpLoginError(err)
}

func (s *Server) registerMCPWindow(api huma.API, tags []string) {
	huma.Register(api, huma.Operation{
		OperationID: "openMCPLoginWindow", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/login/{attempt}/window", Tags: tags,
		Description: "Opens Studio's login window for a sign-in a package server's program asked for: a browser VM of its own, started for this sign-in, opens the provider's page. " +
			"It reaches only the sites the sign-in goes through, and its localhost reaches the program on the sign-in's port alone. It answers while the browser starts; watch it over .../window/live. " +
			"A sign-in whose window is open gets it back, and one whose window ended gets none. Studio runs a few windows at once.",
	}, func(ctx context.Context, in *mcpWindowIn) (*struct{ Body mcp.LoginWindow }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		w, err := svc.OpenWindow(m, in.Attempt)
		if err != nil {
			return nil, mcpWindowError(err)
		}
		return &struct{ Body mcp.LoginWindow }{w}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getMCPLoginWindow", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}/login/{attempt}/window", Tags: tags,
		Description: "Returns a sign-in's login window, open or ended, with why it ended.",
	}, func(ctx context.Context, in *mcpWindowIn) (*struct{ Body mcp.LoginWindow }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		w, err := svc.Window(m, in.Attempt)
		if err != nil {
			return nil, mcpWindowError(err)
		}
		return &struct{ Body mcp.LoginWindow }{w}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "closeMCPLoginWindow", Method: http.MethodDelete, Path: "/api/environments/{env}/mcp/{id}/login/{attempt}/window", Tags: tags,
		Description: "Closes a sign-in's login window: its browser VM goes with everything the page kept. The sign-in stays, for the user's own browser.",
	}, func(ctx context.Context, in *mcpWindowIn) (*struct{}, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		return nil, mcpWindowError(svc.CloseWindow(m, in.Attempt))
	})
}

// mcpWindowLive relays a login window's screencast and the user's input to it.
func (s *Server) mcpWindowLive(w http.ResponseWriter, r *http.Request) {
	svc, m, err := s.mcpServer(r.Context(), r.PathValue("env"), r.PathValue("id"))
	if err != nil {
		http.Error(w, "MCP server not found", http.StatusNotFound)
		return
	}
	attempt := r.PathValue("attempt")
	if _, err := svc.Window(m, attempt); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	// Accept verifies that Origin matches Host, so other sites can't watch or drive.
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	if err := svc.RelayWindow(r.Context(), m, attempt, c); err != nil {
		msg := "the live view could not reach the login window's browser"
		if errors.Is(err, mcp.ErrNoWindow) {
			msg = err.Error()
		}
		c.Close(websocket.StatusTryAgainLater, msg)
	}
}
