package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
)

// registerMCPEdit adds Allow with changes on an mcp.call card (docs/mcp.md#editing-a-call):
// the user's edit of the call's arguments as a patch, which the server checks against the
// tool's pinned schema before the call runs. Deciding a call as it is stays decideApproval's.
func (s *Server) registerMCPEdit(api huma.API, tags []string) {
	type allowEditedIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Approval ID of an mcp.call"`
		Body struct {
			Patch []mcp.PatchOp `json:"patch" minItems:"1" maxItems:"200" doc:"What the user changed, as JSON Patch operations (replace, add, remove) on the arguments the card shows. Only these paths change: values the patch doesn't name run as the agent gave them"`
			Note  string        `json:"note,omitempty" maxLength:"8000" doc:"A note for the agent, which it reads with the changes"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "allowEditedMCPCall", Method: http.MethodPost, Path: "/api/environments/{env}/approvals/{id}/allow-edited", Tags: tags,
		Description: "Allows a waiting mcp.call, or sends a draft, with the user's changes to its arguments. The result must still fit the tool's input " +
			"as pinned when the call was made, the tool must be unchanged and not off, and no value may be a secret's; secret-like fields can't be " +
			"changed. The agent gets the changes and the note with the result. A tool's policy isn't changed by an edited call.",
	}, func(ctx context.Context, in *allowEditedIn) (*struct{ Body ApprovalView }, error) {
		a, err := s.approvalForDevice(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if a.Kind != mcp.KindCall {
			return nil, huma.Error422UnprocessableEntity("only an MCP call's arguments can be edited")
		}
		if _, ok := remote.DeviceFrom(ctx); ok {
			if err := deviceMayDecide(ctx, a, integrations.Allow, approvals.Lifetime{}, "", nil, "", false); err != nil {
				return nil, err
			}
		}
		d := integrations.Decision{Action: integrations.Allow, Note: strings.TrimSpace(in.Body.Note),
			Options: integrations.Options(mcp.CallOptions{ArgsPatch: in.Body.Patch})}
		decided, _, err := s.decideIntegration(ctx, in.Env, in.ID, d)
		if err != nil {
			return nil, err
		}
		return &struct{ Body ApprovalView }{s.approvalView(ctx, decided)}, nil
	})
}
