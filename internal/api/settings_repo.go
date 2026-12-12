package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A teammate's settings in its Studio repository (docs/design/studio-repository.md#settings-as-files):
// soul.md, teammate.yaml, tasks/ and network/rules.yaml are the truth, and the rows what Studio
// applies when they land. An edit on a settings page writes the rows and then commits the files,
// by the user; settingsTouched is that second step.

// settingsTouched commits the teammate's settings into its repository after a page wrote them,
// where they live there. A commit the checks refuse puts the rows back, and is a 422.
func (s *Server) settingsTouched(ctx context.Context, env, teammateID string) error {
	if s.SettingsRepo == nil || teammateID == "" {
		return nil
	}
	err := s.SettingsRepo.Touched(ctx, env, teammateID)
	if errors.Is(err, configrepo.ErrRefused) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	if errors.Is(err, gitreview.ErrNoStudioRepo) {
		return nil
	}
	return apiError(err)
}

func (s *Server) registerSettingsStorage(api huma.API) {
	type storageIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			Storage string `json:"storage" enum:"database,repository" doc:"repository moves the settings into the repository's files; database is the way back"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateSettingsStorage", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/settings/storage", Tags: []string{"teammates"},
		Summary: "Move a teammate's settings into its repository, or back",
		Description: "repository commits the teammate's settings as files of its Studio repository, by Studio: soul.md, teammate.yaml, " +
			"tasks/<name>/task.md and schedule, tasks/check-ins/schedule and network/rules.yaml. From then on the files on main are the truth: " +
			"Studio applies them as they change, an edit here is a commit by you, and the teammate changes a gated file only by a proposal, " +
			"a branch propose/<name> you approve by merging. database is the way back: the rows are what the files said, and the files stay. " +
			"Asking for where they are already changes nothing. 409 without the repository.",
	}, func(ctx context.Context, in *storageIn) (*struct{ Body store.Teammate }, error) {
		tm, err := s.storageTeammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if s.SettingsRepo == nil {
			return nil, huma.Error503ServiceUnavailable("this Studio keeps no Studio repositories")
		}
		switch in.Body.Storage {
		case store.SettingsInRepository:
			tm, err = s.SettingsRepo.Move(ctx, tm)
			if errors.Is(err, configrepo.ErrNoRepository) {
				return nil, huma.Error409Conflict(err.Error())
			}
		case store.SettingsInDatabase:
			tm, err = s.SettingsRepo.MoveBack(ctx, tm)
		}
		if err != nil {
			return nil, storageError(err)
		}
		s.publishTeammates(in.Env)
		return &struct{ Body store.Teammate }{tm}, nil
	})
}
