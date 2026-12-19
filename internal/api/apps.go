package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/apps"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// AppComputers starts the computers of apps and reaches their ports (apps.Computers).
type AppComputers struct{ S *Server }

// Ready starts the computer if it is off, and waits for its agent.
func (c AppComputers) Ready(ctx context.Context, envID, id string) error {
	return leadMessenger{c.S}.ready(ctx, envID, id)
}

// Listens reports whether something listens on a port of the computer.
func (c AppComputers) Listens(ctx context.Context, id string, port int) (bool, error) {
	ports, err := c.S.Sandboxes.Hub.Ports(ctx, id)
	return slices.ContainsFunc(ports, func(p agentproto.Port) bool { return p.Port == port }), err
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
	if errors.Is(err, apps.ErrNoServer) || errors.Is(err, apps.ErrDevices) {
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
		OperationID: "setAppDevices", Method: http.MethodPut, Path: base + "/{id}/devices", Tags: tags,
		Summary: "Let paired devices open a served app, or no longer",
		Description: "Off for every app. While one is open to devices, remote access answers by its names only: this computer's address is the apps', " +
			"each on a port of its own. 409 for a page, which devices open already, and while remote access is off or has no name.",
	}, func(ctx context.Context, in *struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"App ID"`
		Body struct {
			On bool `json:"on"`
		}
	}) (*out, error) {
		svc, err := service()
		if err != nil {
			return nil, err
		}
		if _, err := svc.SetDevices(ctx, in.Env, in.ID, in.Body.On); err != nil {
			return nil, appError(err)
		}
		// The ports open before the answer, which then says if one didn't.
		if s.Remote != nil {
			s.Remote.Refresh(ctx)
		}
		return answer(svc.Of(ctx, in.Env, in.ID))
	})

	type appLoginOut struct {
		URL string `json:"url" doc:"Opens the app in a tab of its own; works once, within a minute"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "openAppOnDevice", Method: http.MethodPost, Path: base + "/{id}/device-login", Tags: tags,
		Summary: "Get the address at which this paired device opens a served app",
		Description: "The app has an origin of its own there, with a sign-in of its own for 8 hours. 409 when devices may not open it, and for a " +
			"request from the computer running Studio, which opens previews (openPreview).",
	}, func(ctx context.Context, in *appIn) (*struct{ Body appLoginOut }, error) {
		if _, err := service(); err != nil {
			return nil, err
		}
		a, err := s.Store.App(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		d, ok := remote.DeviceFrom(ctx)
		if !ok || s.Remote == nil {
			return nil, huma.Error409Conflict("this is for paired devices: open the app here as a preview")
		}
		if st, err := s.previewSetting(ctx); err != nil {
			return nil, apiError(err)
		} else if !st.Enabled {
			return nil, huma.Error409Conflict("previews are off in Settings, and with them apps that a program serves")
		}
		local, _ := ctx.Value(http.LocalAddrContextKey).(net.Addr)
		u, err := s.Remote.AppLogin(d.ID, a.ID, local)
		if err != nil {
			return nil, huma.Error409Conflict(err.Error())
		}
		return &struct{ Body appLoginOut }{appLoginOut{u}}, nil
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
