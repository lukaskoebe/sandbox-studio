package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// What agents may do on a forge (docs/git-review.md#what-agents-may-do): for each action a
// repository's own rule, else the environment's, says whether it goes through, asks or is refused.
// An allowed action takes the same way as one the user approves: its approval is made and settled
// at once, so the records, the outcome and Activity are the same.

// The actions that have a rule.
const (
	ActionPushBranch  = "push_branch"  // push to a branch other than the default one
	ActionPushDefault = "push_default" // push to the default branch
	ActionPushTag     = "push_tag"     // push a new tag
	ActionForcePush   = "force_push"   // rewrite a branch
	ActionPullRequest = "pull_request" // open a pull request, comment, review, resolve threads
	ActionMerge       = "merge"        // merge a pull request
)

// Rules of an action.
const (
	RuleAllow = store.ActionAllow
	RuleAsk   = store.GitAsk
	RuleDeny  = store.ActionDeny
)

// GitActions are the actions with a rule, in the order the settings show them.
var GitActions = []string{ActionPushBranch, ActionPullRequest, ActionPushDefault, ActionPushTag, ActionMerge, ActionForcePush}

// actionWords name the actions in a refusal and in the list of standing answers.
var actionWords = map[string]string{
	ActionPushBranch:  "push to work branches",
	ActionPushDefault: "push to the default branch",
	ActionPushTag:     "push tags",
	ActionForcePush:   "rewrite branches",
	ActionPullRequest: "open pull requests, comment and review",
	ActionMerge:       "merge pull requests",
}

// ErrRule marks a rule that can't be set.
var ErrRule = errors.New("unknown rule")

// checkRule refuses an action or a rule that isn't one. A push that rewrites a branch loses
// commits, so it is never let through unseen.
func checkRule(action, rule string) error {
	if !slices.Contains(GitActions, action) {
		return fmt.Errorf("%w: no action %q", ErrRule, action)
	}
	switch rule {
	case RuleAsk, RuleDeny:
		return nil
	case RuleAllow:
		if action == ActionForcePush {
			return fmt.Errorf("%w: a push that rewrites a branch always asks, or is refused", ErrRule)
		}
		return nil
	}
	return fmt.Errorf("%w %q", ErrRule, rule)
}

// ruleFor is what holds for an action on a repository now.
func (s *Service) ruleFor(ctx context.Context, envID, forgeID, repository, action string) (string, error) {
	rule, err := s.Store.GitRuleFor(ctx, envID, forgeID, repository, action)
	if err != nil {
		return "", err
	}
	if checkRule(action, rule) != nil {
		return RuleAsk, nil
	}
	return rule, nil
}

// refusedByRule says why a rule refuses an action, for the agent.
func refusedByRule(action string) string {
	return "this repository's rules don't let agents " + actionWords[action] + "; the user can change that in Settings → Git forges"
}

// toolRule is ruleFor for a tool, which a deny stops.
func (s *Service) toolRule(ctx context.Context, envID, forgeID, repository, action string) (string, error) {
	rule, err := s.ruleFor(ctx, envID, forgeID, repository, action)
	if err == nil && rule == RuleDeny {
		return rule, integrations.ToolError("%s", refusedByRule(action))
	}
	return rule, err
}

// byRule settles a, which was just raised, as the user would who allows it as it is, because its
// repository's rule says so. It returns the approval as it stands then.
func (s *Service) byRule(ctx context.Context, a store.Approval, decide func(context.Context, store.Approval, integrations.Decision) error, options any) (store.Approval, error) {
	if err := s.Store.MarkApprovalByRule(ctx, a.EnvironmentID, a.ID, true); err != nil {
		return a, err
	}
	d := integrations.Decision{Action: integrations.Allow}
	if options != nil {
		d.Options = integrations.Options(options)
	}
	err := decide(ctx, a, d)
	ctx = context.WithoutCancel(ctx)
	if err != nil {
		// One that is still open waits for the user, whose decision it then is.
		if now, serr := s.Store.Approval(ctx, a.EnvironmentID, a.ID); serr == nil && now.Status == store.StatusPending {
			_ = s.Store.MarkApprovalByRule(ctx, a.EnvironmentID, a.ID, false)
		}
		s.publish(a.EnvironmentID, a.ID)
		return a, err
	}
	if err := s.Store.NoteActivityDecision(ctx, a.ID, store.ActivityDecision{By: "rule"}); err != nil {
		s.Log.Warn("git remote: note who decided", "approval", a.ID, "err", err)
	}
	return s.Store.Approval(ctx, a.EnvironmentID, a.ID)
}

// lasting are the lifetimes of the git kinds' answers: one for good, or for a time, is a rule of
// the repository.
var lasting = []string{approvals.Once, approvals.Timed, approvals.Always}

// pushLifetimes are lasting, but for a push that rewrites a branch.
func pushLifetimes(a store.Approval) []string {
	var rv PushReview
	if json.Unmarshal(a.Payload, &rv) == nil && rv.Forced {
		return nil
	}
	return lasting
}

// checkKeep refuses a decision that would keep an answer the action can't have.
func checkKeep(d integrations.Decision, action string) error {
	if !d.Always() && d.Lifetime.For == 0 {
		return nil
	}
	if d.Action != integrations.Allow {
		return fmt.Errorf("%w: only an allow can be kept here; Settings → Git forges refuses an action for good", integrations.ErrAction)
	}
	if err := checkRule(action, RuleAllow); err != nil {
		return fmt.Errorf("%w: %v", integrations.ErrAction, err)
	}
	return nil
}

// keep makes the decision's lasting allow the repository's rule. The request itself is decided by
// now and goes on whether or not that works.
func (s *Service) keep(ctx context.Context, envID, forgeID, repository, action string, d integrations.Decision) {
	if !d.Always() && d.Lifetime.For == 0 {
		return
	}
	err := s.Store.SetGitRule(context.WithoutCancel(ctx), store.GitRule{EnvironmentID: envID, ForgeID: forgeID, Repository: repository, Action: action,
		Rule: RuleAllow, Origin: "approval", ExpiresAt: d.Lifetime.Expiry(time.Now())})
	if err != nil {
		s.Log.Error("git remote: keep an answer", "repository", repository, "action", action, "err", err)
		return
	}
	s.rulesChanged(envID)
}

func (s *Service) rulesChanged(envID string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicRules, EnvironmentID: envID})
	}
}

// --- CI files ---------------------------------------------------------------------------------

// ciFolders and ciFiles are where forges and CI services keep what runs with a repository's
// secrets. A push that changes one always asks, as does merging a pull request that does.
var (
	ciFolders = []string{".github/workflows/", ".github/actions/", ".gitlab/ci/", ".forgejo/workflows/", ".forgejo/actions/", ".gitea/workflows/",
		".gitea/actions/", ".circleci/", ".buildkite/", ".woodpecker/", ".teamcity/", ".azure-pipelines/"}
	ciFiles = []string{".gitlab-ci.yml", ".gitlab-ci.yaml", ".woodpecker.yml", ".woodpecker.yaml", ".drone.yml", ".drone.yaml", ".travis.yml", "jenkinsfile",
		"azure-pipelines.yml", "azure-pipelines.yaml", "bitbucket-pipelines.yml", "appveyor.yml", ".appveyor.yml", ".cirrus.yml"}
)

// isCIFile reports whether a repository's path is one that its CI runs. The case doesn't count, as
// a forge on a file system without it may not mind it either.
func isCIFile(name string) bool {
	name = strings.ToLower(path.Clean(name))
	return slices.Contains(ciFiles, name) || slices.ContainsFunc(ciFolders, func(dir string) bool { return strings.HasPrefix(name, dir) })
}

// maxCIFiles is how many changed CI files a card names.
const maxCIFiles = 20

// ciChanged lists the CI files that the commits among objs, a push's new objects, change: each
// commit against its parents, not the push as a whole, as a commit whose change a later one takes
// back could be tagged or branched from afterwards. A merge that only brings in what one of its
// parents has changes nothing.
func ciChanged(r *git.Repository, objs []plumbing.Hash) ([]string, error) {
	changed := map[string]bool{}
	for _, h := range objs {
		c, err := r.CommitObject(h)
		if err != nil {
			continue // a tree, a blob or a tag
		}
		now, err := ciEntries(c)
		if err != nil {
			return nil, err
		}
		var names []string
		for i := range max(c.NumParents(), 1) {
			before := map[string]plumbing.Hash{}
			if c.NumParents() > 0 {
				parent, err := c.Parent(i)
				if err != nil {
					return nil, err
				}
				if before, err = ciEntries(parent); err != nil {
					return nil, err
				}
			}
			if differs := differing(before, now); i == 0 || len(differs) < len(names) {
				names = differs
			}
		}
		for _, name := range names {
			changed[name] = true
		}
	}
	return slices.Sorted(maps.Keys(changed)), nil
}

// ciBetween adds to also the CI files that differ between two commits.
func ciBetween(r *git.Repository, from, to plumbing.Hash, also []string) ([]string, error) {
	var entries [2]map[string]plumbing.Hash
	for i, h := range []plumbing.Hash{from, to} {
		c, err := r.CommitObject(h)
		if err != nil {
			return nil, err
		}
		if entries[i], err = ciEntries(c); err != nil {
			return nil, err
		}
	}
	list := append(differing(entries[0], entries[1]), also...)
	slices.Sort(list)
	return slices.Compact(list), nil
}

// differing are the paths that a and b don't have alike.
func differing(a, b map[string]plumbing.Hash) []string {
	var out []string
	for name, h := range b {
		if a[name] != h {
			out = append(out, name)
		}
	}
	for name := range a {
		if _, ok := b[name]; !ok {
			out = append(out, name)
		}
	}
	return out
}

// ciEntries are a commit's CI files, and what is in its CI folders, by path with their hashes.
func ciEntries(c *object.Commit) (map[string]plumbing.Hash, error) {
	root, err := c.Tree()
	if err != nil {
		return nil, err
	}
	out := map[string]plumbing.Hash{}
	for _, e := range root.Entries {
		if slices.Contains(ciFiles, strings.ToLower(e.Name)) {
			out[e.Name] = e.Hash
		}
	}
	for _, dir := range ciFolders {
		dir = strings.TrimSuffix(dir, "/")
		// Not there, or a file or link in the folder's place, which the forge doesn't run.
		sub, err := root.Tree(dir)
		if errors.Is(err, object.ErrDirectoryNotFound) || errors.Is(err, object.ErrEntryNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range sub.Entries {
			out[dir+"/"+e.Name] = e.Hash
		}
	}
	return out, nil
}

// --- the settings -----------------------------------------------------------------------------

// GitRules are an environment's rules as its settings show them.
type GitRules struct {
	Defaults     map[string]string `json:"defaults" doc:"What holds for a repository without a rule of its own, by action: push_branch, pull_request, push_default, push_tag, merge and force_push, each allow, ask or deny"`
	Repositories []RepositoryRules `json:"repositories" nullable:"false" doc:"The repositories with rules of their own"`
}

// RepositoryRules are the rules of one repository.
type RepositoryRules struct {
	ForgeID    string            `json:"forgeId"`
	Forge      string            `json:"forge" doc:"The forge's name"`
	Repository string            `json:"repository" doc:"owner/repo on the forge"`
	Rules      map[string]string `json:"rules" doc:"Its own rules by action; one that isn't there follows the environment's"`
	// Until are the actions a card's answer allowed for a time.
	Until map[string]time.Time `json:"until,omitempty" doc:"The actions allowed for a time, by when that ends; its own rule or the environment's holds again then"`
}

// Rules lists an environment's rules.
func (s *Service) Rules(ctx context.Context, envID string) (GitRules, error) {
	out := GitRules{Defaults: map[string]string{}, Repositories: []RepositoryRules{}}
	for _, a := range GitActions {
		out.Defaults[a] = RuleAsk
	}
	rules, err := s.Store.GitRules(ctx, envID)
	if err != nil {
		return out, err
	}
	names, err := s.forgeNames(ctx, envID)
	if err != nil {
		return out, err
	}
	at := map[string]int{}
	for _, r := range rules {
		if checkRule(r.Action, r.Rule) != nil {
			continue
		}
		if r.ForgeID == "" {
			out.Defaults[r.Action] = r.Rule
			continue
		}
		key := r.ForgeID + "/" + strings.ToLower(r.Repository)
		i, ok := at[key]
		if !ok {
			i = len(out.Repositories)
			at[key] = i
			out.Repositories = append(out.Repositories, RepositoryRules{ForgeID: r.ForgeID, Forge: names[r.ForgeID], Repository: r.Repository, Rules: map[string]string{}})
		}
		repo := &out.Repositories[i]
		if r.ExpiresAt == nil {
			repo.Rules[r.Action] = r.Rule
			continue
		}
		if repo.Until == nil {
			repo.Until = map[string]time.Time{}
		}
		repo.Until[r.Action] = *r.ExpiresAt
	}
	slices.SortFunc(out.Repositories, func(a, b RepositoryRules) int {
		return strings.Compare(a.Forge+"/"+strings.ToLower(a.Repository), b.Forge+"/"+strings.ToLower(b.Repository))
	})
	return out, nil
}

func (s *Service) forgeNames(ctx context.Context, envID string) (map[string]string, error) {
	forges, err := s.Store.Forges(ctx, envID)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, f := range forges {
		names[f.ID] = f.Name
	}
	return names, nil
}

// SetRule sets the rule of an action: of the environment without a forge and repository, or of a
// repository. An empty rule takes a repository's own away, and puts the environment's back at ask.
func (s *Service) SetRule(ctx context.Context, envID, forgeID, repository, action, rule string) error {
	s.httpClient()
	repository = strings.Trim(strings.TrimSpace(repository), "/")
	if (forgeID == "") != (repository == "") {
		return fmt.Errorf("%w: a repository's rule names its forge and the repository", ErrRule)
	}
	if forgeID != "" {
		f, err := s.Store.Forge(ctx, envID, forgeID)
		if err != nil {
			return err
		}
		owner, repo, ok := splitPath(repository)
		if !ok || badOwner(f.Kind, owner) {
			return fmt.Errorf("%w: %q is not a repository path on this forge", ErrRule, repository)
		}
		repository = target{owner: owner, repo: repo}.path()
	}
	if rule == "" {
		if err := checkRule(action, RuleAsk); err != nil {
			return err
		}
		if err := s.Store.ClearGitRule(ctx, envID, forgeID, repository, action, false); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	} else {
		if err := checkRule(action, rule); err != nil {
			return err
		}
		if err := s.Store.SetGitRule(ctx, store.GitRule{EnvironmentID: envID, ForgeID: forgeID, Repository: repository, Action: action, Rule: rule, Origin: "manual"}); err != nil {
			return err
		}
	}
	s.rulesChanged(envID)
	return nil
}

// ClearRepositoryRules takes every rule of its own from a repository.
func (s *Service) ClearRepositoryRules(ctx context.Context, envID, forgeID, repository string) error {
	if err := s.Store.ClearGitRepository(ctx, envID, forgeID, repository); err != nil {
		return err
	}
	s.rulesChanged(envID)
	return nil
}

// --- standing answers -------------------------------------------------------------------------

// GrantSources are the git remote's kept answers: the rules that allow or refuse without asking
// (docs/approvals.md#standing-answers).
func (s *Service) GrantSources() []approvals.Source { return []approvals.Source{ruleGrants{s}} }

type ruleGrants struct{ s *Service }

func (ruleGrants) GrantSource() string { return "git-rule" }

// actionKinds are the approval kinds the actions raise, for the list of standing answers.
var actionKinds = map[string]string{ActionPushBranch: KindPush, ActionPushDefault: KindPush, ActionPushTag: KindPush, ActionForcePush: KindPush,
	ActionPullRequest: KindPR, ActionMerge: KindMerge}

func (g ruleGrants) Grants(ctx context.Context, envID string) ([]approvals.Grant, error) {
	rules, err := g.s.Store.GitRules(ctx, envID)
	if err != nil {
		return nil, err
	}
	names, err := g.s.forgeNames(ctx, envID)
	if err != nil {
		return nil, err
	}
	var out []approvals.Grant
	for _, r := range rules {
		if r.Rule == RuleAsk || checkRule(r.Action, r.Rule) != nil {
			continue
		}
		where := "Every repository"
		var refs map[string]string
		if r.ForgeID != "" {
			where = names[r.ForgeID] + "/" + r.Repository
			refs = map[string]string{"forge": r.ForgeID}
		}
		timed := ""
		if r.ExpiresAt != nil {
			timed = "timed"
		}
		created := r.CreatedAt
		out = append(out, approvals.Grant{ID: grantID(r.Action, timed, r.ForgeID, r.Repository), Kind: actionKinds[r.Action], Effect: r.Rule,
			What: where + ": " + actionWords[r.Action], Scope: "environment", Lifetime: approvals.LifetimeOf(r.ExpiresAt), ExpiresAt: r.ExpiresAt,
			Origin: r.Origin, CreatedAt: &created, Refs: refs})
	}
	return out, nil
}

// grantID names a rule: the action, whether it is one for a time, the forge and the repository.
func grantID(parts ...string) string {
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

// RevokeGrant takes the rule away, so that the environment's holds for a repository again, or an
// action of the environment's asks.
func (g ruleGrants) RevokeGrant(ctx context.Context, envID, id string) error {
	parts := strings.Split(id, "/")
	if len(parts) != 4 {
		return store.ErrNotFound
	}
	for i := range parts {
		var err error
		if parts[i], err = url.PathUnescape(parts[i]); err != nil {
			return store.ErrNotFound
		}
	}
	if err := g.s.Store.ClearGitRule(ctx, envID, parts[2], parts[3], parts[0], parts[1] == "timed"); err != nil {
		return err
	}
	g.s.rulesChanged(envID)
	return nil
}
