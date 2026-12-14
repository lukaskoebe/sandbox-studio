package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// Browser sessions on the host (internal/webauth): what a login link gives a browser, the
// desktop app, the terminal UI or the studio command. Settings → General lists them, signs one
// out, and signs out everywhere. Only the host sees or ends them (tiers.go): paired devices have their own
// list in Settings → Remote access.

func (s *Server) registerWebSessions(api huma.API) {
	type sessionsOut struct {
		Body struct {
			Sessions []webauth.WebSession `json:"sessions" nullable:"false" doc:"The sessions that haven't expired: the asking one first, then by last use, latest first"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "listWebSessions", Method: http.MethodGet, Path: "/api/system/sessions", Tags: []string{"system"},
		Summary:     "List the browser sessions on this computer",
		Description: "The sessions login links started: the host's browsers, the desktop app, the terminal UI and running studio commands. Each lasts 30 days, or until it logs out. Only on the host.",
	}, func(ctx context.Context, _ *struct{}) (*sessionsOut, error) {
		out := &sessionsOut{}
		out.Body.Sessions = []webauth.WebSession{}
		if s.Auth != nil {
			current, _ := webauth.SessionFrom(ctx)
			out.Body.Sessions = s.Auth.Sessions(current)
		}
		return out, nil
	})

	type endIn struct {
		ID string `path:"id" doc:"The session's ID, from the list"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "signOutWebSession", Method: http.MethodPost, Path: "/api/system/sessions/{id}/sign-out", Tags: []string{"system"},
		Summary:     "End one browser session on this computer",
		Description: "Ends one session a login link started, as its own logout would: that browser, app or command needs a new login link. Its event streams and terminals close now. Only on the host.",
	}, func(ctx context.Context, in *endIn) (*struct{}, error) {
		if s.Auth == nil {
			return nil, huma.Error503ServiceUnavailable("Studio has no browser sessions here")
		}
		// The request's own context ends with its session, when it signs itself out.
		ended, err := s.Auth.EndSession(context.WithoutCancel(ctx), in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		if !ended {
			return nil, huma.Error404NotFound("no such session: it ended already")
		}
		return nil, nil
	})

	type signOutOut struct {
		Body struct {
			Ended int `json:"ended" doc:"How many sessions ended"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "signOutEverywhere", Method: http.MethodPost, Path: "/api/system/sessions/sign-out-everywhere", Tags: []string{"system"},
		Summary:     "End every browser session on this computer",
		Description: "Ends every session a login link started, the one asking included: each browser, the desktop app and the terminal UI need a new login link. Event streams and terminals open with them close now. Paired devices stay paired. Only on the host.",
	}, func(ctx context.Context, _ *struct{}) (*signOutOut, error) {
		if s.Auth == nil {
			return nil, huma.Error503ServiceUnavailable("Studio has no browser sessions here")
		}
		// The request's own context ends with its session.
		n, err := s.Auth.SignOutEverywhere(context.WithoutCancel(ctx))
		if err != nil {
			return nil, apiError(err)
		}
		out := &signOutOut{}
		out.Body.Ended = n
		return out, nil
	})
}
