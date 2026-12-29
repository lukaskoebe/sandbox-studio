package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// ComputerScreen is a computer's screen for graphical programs.
type ComputerScreen struct {
	State   string `json:"state" enum:"off,installing,starting,on,failed"`
	Message string `json:"message,omitempty" doc:"Why it failed"`
	Port    int    `json:"port" doc:"The preview port that shows it while it is on"`
	Display string `json:"display" doc:"The DISPLAY of programs shown on it"`
}

// registerScreen adds the operations of the Screen tab.
func (s *Server) registerScreen(api huma.API) {
	type screenOut struct{ Body ComputerScreen }
	ask := func(action string) func(context.Context, *sandboxPath) (*screenOut, error) {
		return func(ctx context.Context, in *sandboxPath) (*screenOut, error) {
			v, err := s.Sandboxes.Screen(ctx, in.Env, in.ID, action)
			if err != nil {
				if strings.Contains(err.Error(), "unknown stream kind") {
					return nil, huma.Error409Conflict("restart the computer to use its screen: its agent is from an older Studio")
				}
				return nil, apiError(err)
			}
			return &screenOut{ComputerScreen{State: v.State, Message: v.Error, Port: agentproto.ScreenPort, Display: agentproto.ScreenDisplay}}, nil
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "getScreen", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/screen", Tags: []string{"sandboxes"},
		Summary: "A computer's screen for graphical programs",
	}, ask(""))
	huma.Register(api, huma.Operation{
		OperationID: "startScreen", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/screen/start", Tags: []string{"sandboxes"},
		Summary:     "Start a computer's screen",
		Description: "Answers at once. The first start downloads the screen into the computer's home; getScreen says when it is on.",
	}, ask("start"))
	huma.Register(api, huma.Operation{
		OperationID: "stopScreen", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/screen/stop", Tags: []string{"sandboxes"},
		Summary: "Stop a computer's screen and the programs on it",
	}, ask("stop"))
}
