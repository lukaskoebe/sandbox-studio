package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// A teammate's settings in its Studio repository (docs/design/studio-repository.md#settings-as-files):
// soul.md, teammate.yaml, tasks/ and network/rules.yaml are the truth, and the rows what Studio
// applies when they land. An edit on a settings page writes the rows and commits the files, by
// the user, under the repository's lock: settingsEdit.

// settingsEdit runs write, which changes settings rows of the teammates, and commits them into
// their repositories where their settings live there, under the repositories' locks. A commit
// the checks refuse puts the rows back, and is configrepo.ErrRefused (422 through apiError).
//
// The environment's files follow too, where its settings live in its repository: the
// environment's lock is taken first, then the teammates'.
func (s *Server) settingsEdit(ctx context.Context, env string, teammateIDs []string, write func(context.Context) error) error {
	if s.EnvRepo != nil {
		return s.EnvRepo.Edit(ctx, env, studiorepo.AnswerOf(ctx), func(ctx context.Context) error {
			return s.teammatesEdit(ctx, env, teammateIDs, write)
		})
	}
	return s.teammatesEdit(ctx, env, teammateIDs, write)
}

func (s *Server) teammatesEdit(ctx context.Context, env string, teammateIDs []string, write func(context.Context) error) error {
	if s.SettingsRepo == nil {
		return write(ctx)
	}
	ran := false
	err := s.SettingsRepo.EditMany(ctx, env, teammateIDs, func(ctx context.Context) error {
		ran = true
		return write(ctx)
	})
	if !ran && errors.Is(err, gitreview.ErrNoStudioRepo) {
		return write(ctx) // this Studio keeps no repositories
	}
	return err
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

	type appliedIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Teammate ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getTeammateSettingsApplied", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/settings/applied", Tags: []string{"teammates"},
		Summary: "What Studio applied of a teammate's settings files",
		Description: "For a teammate whose settings live in its Studio repository: main's commit Studio last applied, and the files of it " +
			"that didn't apply, with why (a schedule past the limit of scheduled tasks, a model no longer offered). Studio tries them again " +
			"with every change of main and at start; a change on the settings page or a fix of the file on main makes them take.",
	}, func(ctx context.Context, in *appliedIn) (*struct{ Body store.SettingsApplied }, error) {
		tm, err := s.Store.Teammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		if s.SettingsRepo == nil {
			return &struct{ Body store.SettingsApplied }{store.SettingsApplied{Pending: []string{}}}, nil
		}
		a, err := s.SettingsRepo.Applied(ctx, tm)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body store.SettingsApplied }{a}, nil
	})
}
