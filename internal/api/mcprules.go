package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// registerMCPRules adds the user's rules for a tool's calls by their arguments
// (docs/mcp.md#rules-by-argument). Agents reach no route of this API.
func (s *Server) registerMCPRules(api huma.API, tags []string) {
	type ruleBody struct {
		Effect     string               `json:"effect" enum:"allow,ask,deny" doc:"allow: the calls go through without a card; ask: each raises one, also while the tool is at allow; deny: they are refused. A deny wins over an ask, and an ask over an allow"`
		Conditions []store.MCPCondition `json:"conditions" minItems:"1" maxItems:"64" doc:"What the call's arguments have to fit, all of them. An allow covers only calls that give no argument it doesn't name"`
	}
	type addIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Name string `path:"name" doc:"Tool name"`
		Body ruleBody
	}
	type rulePath struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Rule string `path:"rule" doc:"Rule ID"`
	}
	type setIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Rule string `path:"rule" doc:"Rule ID"`
		Body ruleBody
	}
	type ruleOut struct{ Body mcp.ToolRule }

	huma.Register(api, huma.Operation{
		OperationID: "listMCPRules", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}/rules", Tags: tags,
		Description: "The rules for a server's tools by their calls' arguments, by tool, oldest first.",
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body []mcp.ToolRule }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := svc.Rules(ctx, m)
		return &struct{ Body []mcp.ToolRule }{list}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "createMCPRule", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/tools/{name}/rules", Tags: tags,
		Description: "Adds a rule for a tool's calls by their arguments. It decides in place of the tool's policy for the calls it covers; a tool that is off stays off. " +
			"422 for conditions the tool's arguments can't have.",
	}, func(ctx context.Context, in *addIn) (*ruleOut, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		r, err := svc.AddRule(ctx, m, in.Name, in.Body.Effect, in.Body.Conditions)
		if err != nil {
			return nil, mcpError(err)
		}
		return &ruleOut{r}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "updateMCPRule", Method: http.MethodPut, Path: "/api/environments/{env}/mcp/{id}/rules/{rule}", Tags: tags,
		Description: "Changes a rule. Saving one, also as it was, confirms it for the tool's definition as it is now, so an allow that rested holds again.",
	}, func(ctx context.Context, in *setIn) (*ruleOut, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		r, err := svc.SetRule(ctx, m, in.Rule, in.Body.Effect, in.Body.Conditions)
		if err != nil {
			return nil, mcpError(err)
		}
		return &ruleOut{r}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteMCPRule", Method: http.MethodDelete, Path: "/api/environments/{env}/mcp/{id}/rules/{rule}", Tags: tags,
		Description: "Removes a rule: the tool's other rules and its policy decide the calls it covered.",
	}, func(ctx context.Context, in *rulePath) (*struct{}, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if err := svc.DeleteRule(ctx, m, in.Rule); err != nil {
			return nil, mcpError(err)
		}
		return nil, nil
	})
}
