package api

import (
	"context"
	"errors"
	"net"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/apps"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// AppComputers starts the computers of apps and reaches their ports (apps.Computers).
type AppComputers struct{ S *Server }

// Ready starts the computer if it is off, and waits for its agent.
func (c AppComputers) Ready(ctx context.Context, envID, id string) error {
	return leadMessenger{c.S}.ready(ctx, envID, id)
}

// Dial connects to a loopback port of the computer.
func (c AppComputers) Dial(ctx context.Context, id string, port int) (net.Conn, error) {
	return c.S.Sandboxes.DialPreviewTCP(ctx, id, port)
}

// Connected reports whether the computer's agent is connected.
func (c AppComputers) Connected(id string) bool {
	_, ok := c.S.Sandboxes.Hub.Connected(id)
	return ok
}

func appError(err error) error {
	if errors.Is(err, apps.ErrNoServer) {
		return huma.Error409Conflict(err.Error())
	}
	return jobError(err)
}

// registerApps adds the apps teammates keep for the user (docs/design/apps.md): the Apps page,
// and opening, stopping and removing one. Adding one is an approval.
func (s *Server) registerApps(api huma.API) {
	tags := []string{"apps"}
	base := "/api/environments/{env}/apps"
	service := func() (*apps.Service, error) {
		if s.Apps == nil {
			return nil, huma.Error503ServiceUnavailable("apps are not available")
		}
		return s.Apps, nil
	}
	type appIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"App ID"`
	}
	type out = struct{ Body apps.AppState }
	answer := func(v apps.AppState, err error) (*out, error) {
		if err != nil {
			return nil, appError(err)
		}
		return &out{v}, nil
	}

	type listIn struct {
		Env        string `path:"env" doc:"Environment ID"`
		TeammateID string `query:"teammateId" doc:"Only this teammate's"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listApps", Method: http.MethodGet, Path: base, Tags: tags,
		Summary: "The apps teammates keep for the user",
		Description: "Small tools, by title, each with how it stands: a page of the teammate's Studio repository, which getTeammateArtifact serves, " +
			"or a program in its computer, which openApp starts. An apps event says when one changes, starts or stops.",
	}, func(ctx context.Context, in *listIn) (*struct {
		Body []apps.AppState `nullable:"false"`
	}, error) {
		svc, err := service()
		if err != nil {
			return nil, err
		}
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := svc.Views(ctx, in.Env, in.TeammateID)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct {
			Body []apps.AppState `nullable:"false"`
		}{list}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getApp", Method: http.MethodGet, Path: base + "/{id}", Tags: tags,
		Summary: "One app and how it stands",
	}, func(ctx context.Context, in *appIn) (*out, error) {
		svc, err := service()
		if err != nil {
			return nil, err
		}
		return answer(svc.Of(ctx, in.Env, in.ID))
	})

	huma.Register(api, huma.Operation{
		OperationID: "openApp", Method: http.MethodPost, Path: base + "/{id}/open", Tags: tags,
		Summary: "Open an app: start its computer and its program if they don't run",
		Description: "Answers at once; an app that has to start is starting, and an apps event says when it runs or failed. Opening one that runs " +
			"counts as a use of it: one nobody uses for its idleStop stops. One that failed is started again by restartApp only. The page itself is the " +
			"preview of its port (openPreview).",
	}, func(ctx context.Context, in *appIn) (*out, error) {
		svc, err := service()
		if err != nil {
			return nil, err
		}
		return answer(svc.Open(ctx, in.Env, in.ID, false))
	})

	huma.Register(api, huma.Operation{
		OperationID: "restartApp", Method: http.MethodPost, Path: base + "/{id}/restart", Tags: tags,
		Summary: "Start an app's program anew, also after it failed", Description: "409 for an app that is a page.",
	}, func(ctx context.Context, in *appIn) (*out, error) {
		svc, err := service()
		if err != nil {
			return nil, err
		}
		return answer(svc.Open(ctx, in.Env, in.ID, true))
	})

	huma.Register(api, huma.Operation{
		OperationID: "stopApp", Method: http.MethodPost, Path: base + "/{id}/stop", Tags: tags,
		Summary: "Stop an app's program", Description: "It starts again when opened. 409 for an app that is a page.",
	}, func(ctx context.Context, in *appIn) (*out, error) {
		svc, err := service()
		if err != nil {
			return nil, err
		}
		return answer(svc.Stop(ctx, in.Env, in.ID, store.JobByUser))
	})

	huma.Register(api, huma.Operation{
		OperationID: "removeApp", Method: http.MethodDelete, Path: base + "/{id}", Tags: tags, DefaultStatus: http.StatusNoContent,
		Summary: "Remove an app",
		Description: "Stops its program and takes it out of Studio; its code and data stay. Where the teammate's settings live in its Studio " +
			"repository, its files there go with a commit of the user's.",
	}, func(ctx context.Context, in *appIn) (*struct{}, error) {
		svc, err := service()
		if err != nil {
			return nil, err
		}
		a, err := s.Store.App(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		return nil, apiError(s.settingsEdit(ctx, in.Env, []string{a.TeammateID}, func(ctx context.Context) error { return svc.Drop(ctx, a) }))
	})
}
