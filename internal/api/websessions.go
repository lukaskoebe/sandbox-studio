package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// Browser sessions on the host (internal/webauth): what a login link gives a browser, the
// desktop app, the terminal UI or the studio command. Settings → General lists them and signs
// out everywhere. Only the host sees or ends them (tiers.go): paired devices have their own
// list in Settings → Remote access.

func (s *Server) registerWebSessions(api huma.API) {
	type sessionsOut struct {
		Body struct {
			Sessions []webauth.WebSession `json:"sessions" nullable:"false" doc:"The sessions that haven't expired, oldest first"`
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
