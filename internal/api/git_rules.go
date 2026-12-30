package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
)

// registerGitRules serves what agents may do on the forges without asking, or not at all
// (docs/git-review.md#what-agents-may-do), and the pull request a merge asks about.
func (s *Server) registerGitRules(api huma.API) {
	type rulesOut struct{ Body gitreview.GitRules }
	rules := func(ctx context.Context, env string) (*rulesOut, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("the git remote is not running")
		}
		v, err := s.Git.Rules(ctx, env)
		if err != nil {
			return nil, apiError(err)
		}
		return &rulesOut{v}, nil
	}
	huma.Register(api, huma.Operation{
		OperationID: "getGitRules", Method: http.MethodGet, Path: "/api/environments/{env}/git-rules", Tags: []string{"git"},
		Summary: "What agents may do on the forges",
		Description: "For each action, whether agents may do it without asking (allow), the user is asked, or it is refused (deny): the environment's " +
			"defaults and the repositories with rules of their own.",
	}, func(ctx context.Context, in *envPath) (*rulesOut, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		return rules(ctx, in.Env)
	})

	type setIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			ForgeID    string `json:"forgeId,omitempty" maxLength:"64" doc:"With repository: the rule is that repository's own. Without both it is the environment's default"`
			Repository string `json:"repository,omitempty" maxLength:"300" doc:"owner/repo on the forge"`
			Action     string `json:"action" enum:"push_branch,pull_request,push_default,push_tag,merge,force_push"`
			Rule       string `json:"rule" enum:"allow,ask,deny,default" doc:"default takes a repository's own rule away, so that the environment's holds, and puts the environment's back at ask. force_push can't be allow"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setGitRule", Method: http.MethodPut, Path: "/api/environments/{env}/git-rules", Tags: []string{"git"},
		Summary: "Set what agents may do on the forges",
		Description: "Sets the rule of one action, for the environment or one repository. It holds from the next request; what waits already goes on waiting. " +
			"A push that changes CI files, a tag of commits the forge doesn't have, and a merge without checks that passed ask even where the rule is allow.",
	}, func(ctx context.Context, in *setIn) (*rulesOut, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("the git remote is not running")
		}
		rule := in.Body.Rule
		if rule == "default" {
			rule = ""
		}
		if err := s.Git.SetRule(ctx, in.Env, in.Body.ForgeID, in.Body.Repository, in.Body.Action, rule); err != nil {
			return nil, apiError(err)
		}
		return rules(ctx, in.Env)
	})

	type repoIn struct {
		Env        string `path:"env" doc:"Environment ID"`
		ForgeID    string `query:"forgeId" required:"true"`
		Repository string `query:"repository" required:"true" doc:"owner/repo on the forge"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "clearGitRules", Method: http.MethodDelete, Path: "/api/environments/{env}/git-rules", Tags: []string{"git"},
		Summary:     "Take a repository's own rules away",
		Description: "Removes every rule of the repository's own, those for a time too: the environment's hold for it again.",
	}, func(ctx context.Context, in *repoIn) (*rulesOut, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("the git remote is not running")
		}
		if err := s.Git.ClearRepositoryRules(ctx, in.Env, in.ForgeID, in.Repository); err != nil {
			return nil, apiError(err)
		}
		return rules(ctx, in.Env)
	})

	type refreshIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Approval ID of a git.merge"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "refreshMerge", Method: http.MethodPost, Path: "/api/environments/{env}/approvals/{id}/refresh-merge", Tags: []string{"git"},
		Summary:     "Read the pull request of a merge again",
		Description: "Asks the forge for the pull request, its checks and whether it can be merged, and puts them on the card that waits. A decided one stays as it is.",
	}, func(ctx context.Context, in *refreshIn) (*struct{ Body ApprovalView }, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("git review is not available")
		}
		a, err := s.Git.RefreshMerge(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body ApprovalView }{s.approvalView(ctx, a)}, nil
	})
}
