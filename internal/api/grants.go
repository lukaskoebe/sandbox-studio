package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/browser"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// grantSources are every store of kept answers: the network's rules, and what the
// integrations keep (docs/approvals.md#standing-answers).
func (s *Server) grantSources() approvals.Sources {
	out := approvals.Sources{}
	if s.Policy != nil {
		out = append(out, s.Policy)
	}
	return append(out, s.Integrations.GrantSources()...)
}

func (s *Server) registerGrants(api huma.API) {
	type listIn struct {
		Env    string `path:"env" doc:"Environment ID"`
		Kind   string `query:"kind" doc:"Only the kept answers to this approval kind, such as network or mcp.call"`
		Source string `query:"source" doc:"Only those of this source, such as rule"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listGrants", Method: http.MethodGet, Path: "/api/environments/{env}/grants", Tags: []string{"approvals"},
		Description: "What stays answered in an environment, across kinds: the network rules that allow or deny, the browser patterns that decide actions and " +
			"what was allowed for a browser's session, the MCP tools someone allowed without review, and the credentials allowed for good, for a time or " +
			"until a sandbox stops. Only what still holds is listed. Each kind's own page shows and edits its own in full; this is the one list of them all.",
	}, func(ctx context.Context, in *listIn) (*struct{ Body []approvals.Grant }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.grantSources().List(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		teammates, sandboxes := map[string]string{}, map[string]string{}
		if tms, err := s.Store.Teammates(ctx, in.Env); err == nil {
			for _, t := range tms {
				teammates[t.ID] = t.Name
			}
		}
		if sbs, err := s.Store.Sandboxes(ctx, in.Env); err == nil {
			for _, sb := range sbs {
				sandboxes[sb.ID] = sb.Name
			}
		}
		out := make([]approvals.Grant, 0, len(list))
		for _, g := range list {
			if in.Kind != "" && g.Kind != in.Kind || in.Source != "" && g.Source != in.Source {
				continue
			}
			g.Teammate, g.Sandbox = teammates[g.TeammateID], sandboxes[g.SandboxID]
			out = append(out, g)
		}
		return &struct{ Body []approvals.Grant }{out}, nil
	})

	type revokeIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `query:"id" required:"true" doc:"The grant's ID, as the list gives it"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "revokeGrant", Method: http.MethodDelete, Path: "/api/environments/{env}/grants", Tags: []string{"approvals"},
		DefaultStatus: http.StatusNoContent,
		Description: "Removes a kept answer, as its kind's own page does: the rule is deleted, the pattern removed, the tool put back at review, the " +
			"credentials asked for again. What it covered is asked about from then on; removing a deny lets the request ask again too.",
	}, func(ctx context.Context, in *revokeIn) (*struct{}, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		if err := s.revokeGrant(ctx, in.Env, in.ID); err != nil {
			return nil, httpError(err)
		}
		// The list changed, whichever kind kept the answer: open pages read it again.
		if s.Bus != nil {
			s.Bus.Publish(events.Event{Topic: events.TopicRules, EnvironmentID: in.Env})
		}
		return nil, nil
	})
}

// revokeGrant removes a kept answer. A network rule goes as the Rules page deletes it: where
// it is a teammate's network/rules.yaml's, the file loses it in the user's commit of its own,
// under the repository's lock, so no landing brings it back.
func (s *Server) revokeGrant(ctx context.Context, env, id string) error {
	if patternID, ok := strings.CutPrefix(id, browser.PatternGrantSource+":"); ok {
		return s.revokeBrowserPattern(ctx, env, id, patternID)
	}
	if s.Policy == nil {
		return apiError(s.grantSources().Revoke(ctx, env, id))
	}
	ruleID, isRule := strings.CutPrefix(id, s.Policy.GrantSource()+":")
	if !isRule || ruleID == "" {
		return apiError(s.grantSources().Revoke(ctx, env, id))
	}
	r, err := s.Store.Rule(ctx, env, ruleID)
	if err != nil {
		return apiError(err)
	}
	ans := &studiorepo.Answer{Title: oneLine("Revoke "+r.Action+" "+r.Host, 120)}
	_, err = s.changeRule(studiorepo.WithAnswer(ctx, ans), env, ruleChange{ID: ruleID, Delete: true}, nil)
	return err
}

// revokeBrowserPattern removes a browser's kept answer: one for good leaves the teammate's
// browser/rules.yaml in the user's commit of its own.
func (s *Server) revokeBrowserPattern(ctx context.Context, env, id, patternID string) error {
	list, err := s.Store.EnvironmentBrowserPatterns(ctx, env)
	if err != nil {
		return apiError(err)
	}
	var whose []string
	ans := &studiorepo.Answer{}
	for _, p := range list {
		if p.ID == patternID && studiorepo.KeptPattern(p) {
			whose = []string{p.TeammateID}
			ans.Title = oneLine("Revoke "+p.Verdict+" "+p.Action+" on "+p.Origin, 120)
		}
	}
	return apiError(s.settingsEdit(studiorepo.WithAnswer(ctx, ans), env, whose, func(ctx context.Context) error {
		return s.grantSources().Revoke(ctx, env, id)
	}))
}
