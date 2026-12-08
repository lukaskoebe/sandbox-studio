package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
)

// registerMCPViews adds the sentences of an MCP server's calls (docs/mcp.md#a-sentence-per-call):
// the views of its tools that cards show, and Reset of one the utility model wrote.
func (s *Server) registerMCPViews(api huma.API, tags []string) {
	huma.Register(api, huma.Operation{
		OperationID: "listMCPToolViews", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}/views", Tags: tags,
		Description: "The views of the server's tools, for their current definitions: the sentence an mcp.call card shows above the arguments, " +
			"from Studio's template of the server, else the one the utility model wrote at the tool's first review. A tool without one isn't listed, " +
			"and its cards show the form.",
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body []mcp.ToolCallView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := svc.ToolViews(ctx, m)
		return &struct{ Body []mcp.ToolCallView }{list}, apiError(err)
	})

	type viewIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Name string `path:"name" doc:"Tool name"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "resetMCPToolView", Method: http.MethodDelete, Path: "/api/environments/{env}/mcp/{id}/tools/{name}/view", Tags: tags,
		DefaultStatus: http.StatusNoContent,
		Description:   "Drops the view the utility model wrote for a tool, or its refused answer: the tool's next call to review has it written again. 404 when it has none; a template's view can't be reset.",
	}, func(ctx context.Context, in *viewIn) (*struct{}, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		return nil, apiError(svc.ResetView(ctx, m, in.Name))
	})
}
