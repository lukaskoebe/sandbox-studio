package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
)

// The copy of the Studio repositories off this computer (gitreview.SetRepositoryCopy).

type repositoryCopyOut struct{ Body gitreview.CopyStatus }

func (s *Server) registerRepositoryCopy(api huma.API) {
	tags := []string{"environments"}
	const path = "/api/environments/{env}/settings/repository/copy"
	type envIn struct {
		Env string `path:"env" doc:"Environment ID"`
	}
	status := func(ctx context.Context, env string) (*repositoryCopyOut, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("this Studio keeps no repositories")
		}
		out, err := s.Git.RepositoryCopy(ctx, env)
		if err != nil {
			return nil, copyAPIError(err)
		}
		return &repositoryCopyOut{out}, nil
	}
	huma.Register(api, huma.Operation{
		OperationID: "getRepositoryCopy", Method: http.MethodGet, Path: path, Tags: tags,
		Summary:     "Where the copy of the Studio repositories goes, and what of it is up to date",
		Description: "forgeId is empty without a copy; repositories then lists what one would hold.",
	}, func(ctx context.Context, in *envIn) (*repositoryCopyOut, error) { return status(ctx, in.Env) })

	type repositoryCopyIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			ForgeID    string `json:"forgeId" doc:"One of the environment's forges"`
			Repository string `json:"repository" minLength:"1" maxLength:"800" doc:"The repository's path there, such as owner/repo. It must exist and be private"`
			Private    bool   `json:"private,omitempty" doc:"You know nobody else reads it: needed for a forge without an API, which Studio can't ask"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setRepositoryCopy", Method: http.MethodPut, Path: path, Tags: tags,
		Summary: "Keep a copy of the Studio repositories on a forge",
		Description: "Studio pushes main of the environment's repository (branch environment) and of each teammate's (teammate/<name>) to one private " +
			"repository, within a minute or two of a change, one way and never by force. It looks at the repository first: Studio's credential may push to it, " +
			"and nobody else may read it, which it asks again before every push. No computer reaches it through Studio. Only on this computer.",
	}, func(ctx context.Context, in *repositoryCopyIn) (*repositoryCopyOut, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("this Studio keeps no repositories")
		}
		if err := s.Git.SetRepositoryCopy(ctx, in.Env, in.Body.ForgeID, in.Body.Repository, in.Body.Private); err != nil {
			return nil, copyAPIError(err)
		}
		return status(ctx, in.Env)
	})

	huma.Register(api, huma.Operation{
		OperationID: "stopRepositoryCopy", Method: http.MethodDelete, Path: path, Tags: tags, DefaultStatus: http.StatusNoContent,
		Summary: "Stop copying the Studio repositories; what was copied stays there. Only on this computer.",
	}, func(ctx context.Context, in *envIn) (*struct{}, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("this Studio keeps no repositories")
		}
		return nil, copyAPIError(s.Git.StopRepositoryCopy(ctx, in.Env))
	})

	s.registerCopySetup(api)

	huma.Register(api, huma.Operation{
		OperationID: "pushRepositoryCopy", Method: http.MethodPost, Path: path + "/push", Tags: tags,
		Summary: "Copy what changed now, also what failed a moment ago; why something still fails is in the answer",
	}, func(ctx context.Context, in *envIn) (*repositoryCopyOut, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("this Studio keeps no repositories")
		}
		if err := s.Git.CopyRepositoriesNow(ctx, in.Env); err != nil {
			return nil, copyAPIError(err)
		}
		return status(ctx, in.Env)
	})
}

func copyAPIError(err error) error {
	if errors.Is(err, gitreview.ErrCopyRefused) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	if err == nil {
		return nil
	}
	return apiError(err)
}
