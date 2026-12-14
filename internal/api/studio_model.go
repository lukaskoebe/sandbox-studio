package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
)

// StudioModel is the environment's choice of Studio's own model, and the one it comes to.
type StudioModel struct {
	Choice string `json:"choice" doc:"auto takes the provider of the oldest teammate whose provider has a small model; off turns Studio's own work that needs a model off; else a provider's ID"`
	// Using is the provider and model Studio's own work runs on now; absent while it is off.
	Using *StudioModelUse `json:"using,omitempty" doc:"The provider and model Studio's own work runs on now; absent while none does"`
}

// StudioModelUse is the provider and model Studio's own work runs on.
type StudioModelUse struct {
	ProviderID   string `json:"providerId"`
	ProviderName string `json:"providerName"`
	Model        string `json:"model"`
}

type studioModelBody struct {
	Choice string `json:"choice" minLength:"1" maxLength:"64" doc:"auto, off or a provider's ID"`
}

const studioModelAuto = "auto"

func (s *Server) studioModel(ctx context.Context, env string) (StudioModel, error) {
	choice, err := agentmem.StudioModelChoice(ctx, s.Store, env)
	if err != nil {
		return StudioModel{}, err
	}
	if choice == agentmem.StudioModelAuto {
		choice = studioModelAuto
	}
	out := StudioModel{Choice: choice}
	prov, ok, err := agentmem.EnvironmentUtility(ctx, s.Store, env)
	if err != nil {
		return out, err
	}
	if ok {
		m, _ := agentmem.UtilityFor(prov)
		out.Using = &StudioModelUse{ProviderID: prov.ID, ProviderName: prov.Name, Model: m.Model}
	}
	return out, nil
}

func (s *Server) registerStudioModel(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getStudioModel", Method: http.MethodGet, Path: "/api/environments/{env}/studio-model", Tags: []string{"providers"},
		Summary: "Studio's own model",
		Description: "The provider whose small model does Studio's own work in the environment: memory's learning and tidying, the Assisted network reviewer, the Lead's day summary and MCP tools' sentences. " +
			"A Claude subscription that signs in inside its computer can't be it.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body StudioModel }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		m, err := s.studioModel(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body StudioModel }{m}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "setStudioModel", Method: http.MethodPut, Path: "/api/environments/{env}/studio-model", Tags: []string{"providers"},
		Summary:     "Choose Studio's own model",
		Description: "auto, off, or the ID of a provider billed by token (an API key or an OpenAI-compatible endpoint), or a subscription Studio signs in.",
	}, func(ctx context.Context, in *struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body studioModelBody
	}) (*struct{ Body StudioModel }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		choice := in.Body.Choice
		if choice == studioModelAuto {
			choice = agentmem.StudioModelAuto
		}
		if err := agentmem.SetStudioModel(ctx, s.Store, in.Env, choice); errors.Is(err, agentmem.ErrNotStudioModel) {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		} else if err != nil {
			return nil, apiError(err)
		}
		m, err := s.studioModel(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body StudioModel }{m}, nil
	})
}
