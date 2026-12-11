package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
)

// registerMCPTry adds the user's own call of a tool from the server's page (docs/mcp.md#trying-a-tool).
func (s *Server) registerMCPTry(api huma.API, tags []string) {
	type tryIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Name string `path:"name" doc:"Tool name"`
		Body struct {
			Arguments json.RawMessage `json:"arguments,omitempty" doc:"The call's arguments: a JSON object, as the tool's input schema asks. Omitted is {}"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "tryMCPTool", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/tools/{name}/try", Tags: tags,
		Description: "Runs one call of the tool as the user: no review and no computer's limits, whatever the tool's policy. The result is cleaned and " +
			"masked as an agent's is, and the call is logged with decidedBy you. A call the server refused or failed is still 200, with ok false and " +
			"error or the server's error result. 404 for a tool the server doesn't list, 409 while the server is off or installing, 422 for arguments that aren't an object.",
	}, func(ctx context.Context, in *tryIn) (*struct{ Body mcp.TryResult }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		out, err := svc.TryTool(ctx, m, in.Name, in.Body.Arguments)
		switch {
		case errors.Is(err, mcp.ErrToolUnknown):
			return nil, huma.Error404NotFound(m.Title + " lists no tool " + in.Name)
		case errors.Is(err, mcp.ErrServerBusy):
			return nil, huma.Error409Conflict(err.Error())
		case err != nil:
			return nil, mcpError(err)
		}
		return &struct{ Body mcp.TryResult }{out}, nil
	})
}
