package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// A terminal-only teammate's Claude Code signs in inside each of its computers (docs/harnesses.md,
// terminal only). These operations ask Claude Code whether it is signed in and sign it out; none
// of them reads the sign-in.

// TeammateSignOut is what signing a teammate's Claude Code out on its computers did.
type TeammateSignOut struct {
	SignedOut []string `json:"signedOut" doc:"The computers whose Claude Code signed out"`
	Skipped   []string `json:"skipped" doc:"The computers that didn't run, or had no Claude Code to sign out; a stopped computer keeps its sign-in until it is signed out there"`
}

func claudeSignInError(err error) error {
	switch {
	case errors.Is(err, sandboxes.ErrClaudeNotInstalled):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, agentchan.ErrNotConnected):
		return huma.Error409Conflict("the computer isn't running")
	}
	return apiError(err)
}

func (s *Server) registerClaudeSignIn(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getClaudeSignIn", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/claude-sign-in", Tags: []string{"sandboxes"},
		Summary: "Whether Claude Code is signed in in a running computer",
		Description: "Asks Claude Code in the computer (`claude auth status`, which prints no token) whether it is signed in to a Claude subscription and when the sign-in ends. " +
			"While it isn't, signInUrl is the sign-in page a Claude Code terminal of the computer shows. A computer that doesn't run, or has no Claude Code yet, answers 409.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body sandboxes.ClaudeSignIn }, error) {
		si, err := s.Sandboxes.ClaudeSignInOf(ctx, in.Env, in.ID)
		if err != nil {
			return nil, claudeSignInError(err)
		}
		return &struct{ Body sandboxes.ClaudeSignIn }{si}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "signOutClaude", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/claude-sign-in/sign-out", Tags: []string{"sandboxes"},
		Summary:     "Sign Claude Code out in a running computer",
		Description: "Runs `claude auth logout` in the computer, which removes the sign-in from its home and revokes it.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{}, error) {
		if err := s.Sandboxes.ClaudeSignOut(ctx, in.Env, in.ID); err != nil {
			return nil, claudeSignInError(err)
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "signOutTeammateComputers", Method: http.MethodPost, Path: "/api/environments/{env}/teammates/{id}/sign-out", Tags: []string{"teammates"},
		Summary: "Sign a teammate's Claude Code out on its computers",
		Description: "Runs `claude auth logout` in each running computer of the teammate. Stopped computers keep their sign-in until they are signed out there. " +
			"Use it after switching a terminal-only teammate to another provider, or when a computer may be compromised.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body TeammateSignOut }, error) {
		out, err := s.signOutTeammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		return &struct{ Body TeammateSignOut }{out}, nil
	})
}

func (s *Server) signOutTeammate(ctx context.Context, envID, id string) (TeammateSignOut, error) {
	t, err := s.Store.Teammate(ctx, envID, id)
	if err != nil {
		return TeammateSignOut{}, apiError(err)
	}
	if t.Harness != teammates.HarnessClaude {
		return TeammateSignOut{}, huma.Error409Conflict(t.Name + " doesn't run Claude Code")
	}
	all, err := s.Store.Sandboxes(ctx, envID)
	if err != nil {
		return TeammateSignOut{}, apiError(err)
	}
	out := TeammateSignOut{SignedOut: []string{}, Skipped: []string{}}
	for _, sb := range all {
		if sb.Kind != "" || sb.TeammateID != id {
			continue
		}
		if _, ok := s.Sandboxes.Hub.Connected(sb.ID); !ok {
			out.Skipped = append(out.Skipped, sb.Name)
			continue
		}
		if err := s.Sandboxes.ClaudeSignOut(ctx, envID, sb.ID); err != nil {
			s.Log.Warn("signing Claude Code out", "sandbox", sb.ID, "err", err)
			out.Skipped = append(out.Skipped, sb.Name)
			continue
		}
		out.SignedOut = append(out.SignedOut, sb.Name)
	}
	return out, nil
}
