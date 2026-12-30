package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// prPayload is the payload of a git.pr approval.
type prPayload struct {
	PushID      string      `json:"pushId"`
	PullRequest PullRequest `json:"pullRequest"`
	// Pictures are the pictures the description places (pictures.go).
	Pictures []Picture `json:"pictures,omitempty"`
	// Note is what the user wrote with their decision, for the agent.
	Note string `json:"note,omitempty"`
}

// GitDetail is what the inbox shows for a git approval besides the approval itself.
type GitDetail struct {
	Push        store.GitPush `json:"push"`
	Review      *PushReview   `json:"review,omitempty" doc:"Set for git.push approvals"`
	PullRequest *PullRequest  `json:"pullRequest,omitempty" doc:"Set for git.pr approvals"`
	Pictures    []Picture     `json:"pictures,omitempty" doc:"The pictures a git.pr approval's description places with {{attach:<path>}}, uploaded once approved"`
}

// ApprovalKinds are the approvals the git remote raises.
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{
		{Kind: KindPush, Decide: s.decidePush, Outcome: s.pushOutcome, Options: PushOptions{}, Lifetimes: lasting, LifetimesOf: pushLifetimes},
		{Kind: KindPR, Decide: s.decidePR, Outcome: s.prOutcome, Lifetimes: lasting, Options: PROptions{}},
		{Kind: KindReview, Decide: s.decideReview, Outcome: s.reviewOutcome, Lifetimes: lasting, Options: ReviewOptions{}},
		{Kind: KindComment, Decide: s.decideComment, Outcome: s.commentOutcome, Lifetimes: lasting, Options: CommentOptions{}},
		{Kind: KindMerge, Decide: s.decideMerge, Outcome: s.mergeOutcome, Lifetimes: lasting, Options: MergeOptions{}},
		{Kind: KindResolve, Decide: s.decideResolve, Outcome: s.resolveOutcome, Lifetimes: lasting},
		{Kind: KindCredential, Decide: s.decideCredential},
		s.proposalKind(),
	}
}

// pushOutcome is what became of an approved push: pushed, or failed with the forge's answer.
func (s *Service) pushOutcome(ctx context.Context, a store.Approval) (map[string]any, bool, error) {
	p, err := s.Store.GitPushByApproval(ctx, a.EnvironmentID, a.ID)
	if err != nil {
		return nil, false, err
	}
	v := map[string]any{"status": p.State, "branch": p.RefName(), "forge": p.ForgeName, "repository": repoPath(p)}
	if p.State == store.PushPending {
		// While it waits, only the reviewer's comments so far, if there are any.
		if p.Note == "" {
			return nil, false, nil
		}
		v["note"] = p.Note
		return v, false, nil
	}
	if p.Result != "" {
		v["result"] = p.Result
	}
	if p.Note != "" {
		v["note"] = p.Note
	}
	if p.PRApprovalID != "" || p.PRResult != "" {
		v["pullRequest"] = pullRequestView(p)
	}
	return v, true, nil
}

// prOutcome is what became of a proposed pull request: opened with its URL, not opened, or
// failed, with the user's note.
func (s *Service) prOutcome(ctx context.Context, a store.Approval) (map[string]any, bool, error) {
	p, err := s.Store.GitPushByApproval(ctx, a.EnvironmentID, a.ID)
	if err != nil {
		return nil, false, err
	}
	if p.PRApprovalID == a.ID && p.PRResult == "" {
		if a.Status != store.StatusDenied && a.Status != store.StatusDismissed {
			return nil, false, nil
		}
		p.PRResult = "not opened: " + a.Status // decided; its record is being written
	}
	return withPRNote(pullRequestView(p), a), true, nil
}

// withPRNote adds the note the user decided a git.pr approval with to its pull request's view.
func withPRNote(v map[string]any, a store.Approval) map[string]any {
	var pp prPayload
	if json.Unmarshal(a.Payload, &pp) == nil && pp.Note != "" {
		v["note"] = pp.Note
	}
	return v
}

// reviewOutcome is what became of a drafted review: posted with its URL, discarded, or failed.
func (s *Service) reviewOutcome(ctx context.Context, a store.Approval) (map[string]any, bool, error) {
	r, err := s.Store.GitReviewByApproval(ctx, a.EnvironmentID, a.ID)
	if err != nil {
		return nil, false, err
	}
	if r.State == store.ReviewPending {
		return nil, false, nil
	}
	return reviewView(r), true, nil
}

// GitDetail describes a git approval for the inbox.
func (s *Service) GitDetail(ctx context.Context, a store.Approval) (*GitDetail, error) {
	p, err := s.Store.GitPushByApproval(ctx, a.EnvironmentID, a.ID)
	if err != nil {
		return nil, err
	}
	d := &GitDetail{Push: p}
	switch a.Kind {
	case KindPush:
		var rv PushReview
		if err := json.Unmarshal(a.Payload, &rv); err != nil {
			return nil, err
		}
		d.Review = &rv
	case KindPR:
		var pp prPayload
		if err := json.Unmarshal(a.Payload, &pp); err != nil {
			return nil, err
		}
		pr := pp.PullRequest.separated()
		d.PullRequest, d.Pictures = &pr, pp.Pictures
	}
	return d, nil
}

func status(action string) (string, error) {
	switch action {
	case integrations.Allow:
		return store.StatusApproved, nil
	case integrations.Deny:
		return store.StatusDenied, nil
	case integrations.Dismiss:
		return store.StatusDismissed, nil
	}
	return "", fmt.Errorf("%w %q", integrations.ErrAction, action)
}

// decidePush settles a git.push approval. Approving pushes the staged commit upstream
// right away; the outcome lands on the push record either way.
func (s *Service) decidePush(ctx context.Context, a store.Approval, d integrations.Decision) error {
	s.httpClient()
	st, err := status(d.Action)
	if err != nil {
		return err
	}
	var o PushOptions
	if err := d.Read(&o); err != nil {
		return err
	}
	p, err := s.Store.GitPushByApproval(ctx, a.EnvironmentID, a.ID)
	if err != nil {
		return err
	}
	if p.State != store.PushPending {
		// Replaced by a later push before the two were settled together: its card goes.
		if err := s.Store.DecideApproval(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, ""); err == nil {
			s.publish(a.EnvironmentID, a.ID)
		}
		if p.State == store.PushSuperseded {
			return ErrReplaced
		}
		return store.ErrConflict
	}
	var rv PushReview
	_ = json.Unmarshal(a.Payload, &rv)
	if st == store.StatusApproved && !o.Force && rv.Forced {
		return fmt.Errorf("%w: the push rewrites %s and drops %d commits; approve it with force", integrations.ErrAction, rv.Branch, len(rv.Dropped)+rv.MoreDropped)
	}
	action := pushAction(rv, p)
	if err := checkKeep(d, action); err != nil {
		return err
	}
	if c := o.PullRequest; st == store.StatusApproved && c != nil && c.Open && c.Base != "" && rv.PullRequest != nil && c.Base != rv.PullRequest.Base {
		return fmt.Errorf("%w: the pull request now merges into %s, not %s; look at it again", integrations.ErrAction, rv.PullRequest.Base, c.Base)
	}
	if err := s.Store.DecideApproval(ctx, a.EnvironmentID, a.ID, st, ""); err != nil {
		return err
	}
	defer s.publish(a.EnvironmentID, a.ID)
	// Comments left while it waited stay, unless the decision brings its own.
	if strings.TrimSpace(d.Note) == "" {
		d.Note = p.Note
	}
	if st != store.StatusApproved {
		result := ""
		if st == store.StatusDismissed {
			result = "dismissed without review"
		}
		return s.Store.SettleGitPush(ctx, p.EnvironmentID, p.ID, store.PushPending, store.PushRejected, result, d.Note)
	}
	s.keep(ctx, a.EnvironmentID, p.ForgeID, repoPath(p), action, d)

	// The push outlives the request that approved it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	update := rv.CheckedOut && (o.UpdateCheckedOut == nil || *o.UpdateCheckedOut)
	result, err := s.pushApproved(ctx, p, update)
	sctx, scancel := settleCtx(ctx)
	defer scancel()
	if err != nil {
		s.Log.Info("git remote: approved push failed", "push", p.ID, "err", err)
		return s.Store.SettleGitPush(sctx, p.EnvironmentID, p.ID, store.PushPending, store.PushFailed, err.Error(), d.Note)
	}
	if err := s.Store.SettleGitPush(sctx, p.EnvironmentID, p.ID, store.PushPending, store.PushPushed, result, d.Note); err != nil {
		return err
	}
	prCtx, prCancel := afterPushCtx(ctx)
	defer prCancel()
	s.pullRequestAfterPush(prCtx, p, a, o.PullRequest)
	return nil
}

// pushAction is what a push counts as for the rules. Reviews from before there were rules don't
// say it.
func pushAction(rv PushReview, p store.GitPush) string {
	switch {
	case rv.Action != "":
		return rv.Action
	case rv.Forced:
		return ActionForcePush
	case p.DefaultBranch == "" || p.RefName() == p.DefaultBranch:
		return ActionPushDefault
	}
	return ActionPushBranch
}

// ErrReplaced is a decision on a push that a later push to its branch replaced.
var ErrReplaced = errors.New("a later push to the branch replaced this one; review that one")

// settleCtx is for recording what came of a forge call once it returns. It has a few seconds
// of its own, as the call may have used up the time it was given, and a record left unwritten
// would show the push or post as under way for good.
func settleCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

// afterPushCtx is for the pull request of a push that went up: its own minute, however long
// the push took.
func afterPushCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
}

// pushApproved pushes p upstream. updateCheckedOut, for a local forge, also updates the
// files of a working copy that has the branch checked out.
func (s *Service) pushApproved(ctx context.Context, p store.GitPush, updateCheckedOut bool) (string, error) {
	f, err := s.Store.Forge(ctx, p.EnvironmentID, p.ForgeID)
	if errors.Is(err, store.ErrNotFound) {
		return "", errors.New("the forge was removed from Sandbox Studio")
	}
	if err != nil {
		return "", err
	}
	t := target{sb: store.Sandbox{ID: p.SandboxID, EnvironmentID: p.EnvironmentID}, forge: f, owner: p.Owner, repo: p.Repo, deny: s.protected()}
	token, err := s.token(ctx, f)
	if err != nil {
		return "", fmt.Errorf("the forge's credential: %w", err)
	}
	rm, err := s.remote(t, token)
	if err != nil {
		return "", err
	}
	path := s.stagingPath(t)
	unlock := s.lock(path)
	defer unlock()
	repo, err := openStaging(path)
	if err != nil {
		return "", fmt.Errorf("staging repository: %w", err)
	}
	if updateCheckedOut && f.Kind == KindLocal {
		result, err := pushUpdatingCheckedOut(ctx, t, path, repo, p)
		s.fetches.forget(mirrorKey(t))
		return result, err
	}
	result, err := rm.pushUpstream(ctx, repo, p)
	// Pushed or refused, the forge's branches may now be past every sandbox's mirror of the
	// repository, so the next push to it fetches again however recently the mirror did.
	s.fetches.forget(mirrorKey(t))
	if err != nil {
		return "", errors.New(mask(pushRefusal(err, t.path()).Error(), token))
	}
	return result, nil
}

// pushRefusal says what a forge's refusal of a push means for its credential. A forge answers
// 403 to a token that can read the repository but not write to it, which go-git words only as
// "authorization failed".
func pushRefusal(err error, path string) error {
	switch {
	case errors.Is(err, transport.ErrAuthorizationFailed):
		return fmt.Errorf("the forge refused to let Studio's credential push to %s (%v): it may only grant read access; give it write access to the repository's contents, then push again", path, err)
	case errors.Is(err, transport.ErrAuthenticationRequired):
		return fmt.Errorf("the forge did not accept Studio's credential for %s (%v): it may have expired or been revoked; replace it, then push again", path, err)
	case errors.Is(err, transport.ErrRepositoryNotFound):
		return fmt.Errorf("the forge has no repository %s, or Studio's credential can't see it (%v)", path, err)
	}
	return err
}

// ErrNotFailed is the refusal to push again a push that didn't fail upstream.
var ErrNotFailed = errors.New("only an approved push that failed upstream can be pushed again")

// PushAgain retries the upstream push of an approved push that failed, once its cause is
// fixed: a credential that may now write, a forge that was down. approvalID is the push's
// git.push approval. A retry that fails again records the new reason. Pushed, its pull request
// waits for a git.pr approval as when the push was approved without a choice.
func (s *Service) PushAgain(ctx context.Context, envID, approvalID string) (store.GitPush, error) {
	s.httpClient()
	a, err := s.Store.Approval(ctx, envID, approvalID)
	if err != nil {
		return store.GitPush{}, err
	}
	if a.Kind != KindPush {
		return store.GitPush{}, ErrNotReview
	}
	p, err := s.Store.GitPushByApproval(ctx, envID, approvalID)
	if err != nil {
		return p, err
	}
	if p.State != store.PushFailed {
		return p, ErrNotFailed
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	defer s.publish(envID, approvalID)
	// A push to a checked-out branch updates the working copy, as the card's default does.
	var rv PushReview
	_ = json.Unmarshal(a.Payload, &rv)
	result, err := s.pushApproved(ctx, p, rv.CheckedOut)
	sctx, scancel := settleCtx(ctx)
	defer scancel()
	if err != nil {
		s.Log.Info("git remote: push again failed", "push", p.ID, "err", err)
		if err := s.Store.SettleGitPush(sctx, envID, p.ID, store.PushFailed, store.PushFailed, err.Error(), p.Note); err != nil {
			return p, err
		}
		return s.Store.GitPush(sctx, envID, p.ID)
	}
	// A concurrent retry that pushed first leaves nothing to settle.
	if err := s.Store.SettleGitPush(sctx, envID, p.ID, store.PushFailed, store.PushPushed, result, p.Note); err != nil {
		return p, err
	}
	prCtx, prCancel := afterPushCtx(ctx)
	defer prCancel()
	s.pullRequestAfterPush(prCtx, p, a, nil)
	return s.Store.GitPush(sctx, envID, p.ID)
}

// defaultBranch is the repository's default branch, or "" when the forge has no API or
// did not say.
func (s *Service) defaultBranch(ctx context.Context, f store.Forge, owner, repo string) string {
	f, ok := apiForge(f)
	if !ok {
		return ""
	}
	ad, err := adapter(f, s.httpClient())
	if err != nil {
		return ""
	}
	token, err := s.token(ctx, f)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	base, err := ad.DefaultBranch(ctx, token, owner, repo)
	if err != nil {
		s.Log.Info("git remote: default branch", "forge", f.Name, "err", err)
		return ""
	}
	return base
}

// pullRequestFor fills in the pull request a push to rv.Branch comes with: the open one
// from the branch, which the push updates, or else a proposal, unless the branch is base,
// the repository's default branch. It does nothing while base is unknown.
func (s *Service) pullRequestFor(ctx context.Context, f store.Forge, rv *PushReview, base string) {
	if base == "" || base == rv.Branch {
		return
	}
	f, ok := apiForge(f)
	if !ok {
		return
	}
	ad, err := adapter(f, s.httpClient())
	if err != nil {
		return
	}
	token, err := s.token(ctx, f)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	open, err := ad.OpenPullRequestOf(ctx, token, rv.Owner, rv.Repo, rv.Branch)
	if err != nil {
		// Proposing one anyway: if one is open after all, opening it says so.
		s.Log.Info("git remote: open pull requests", "forge", f.Name, "err", err)
	}
	if open != "" {
		rv.OpenPullRequest = open
		return
	}
	pr := prProposal(*rv, base)
	rv.PullRequest = &pr
}

// pushReview is the review a git.push approval was raised with. A push recorded before
// reviews carried their pull request, or whose forge didn't answer then, has it looked up.
func (s *Service) pushReview(ctx context.Context, p store.GitPush, a store.Approval) (PushReview, error) {
	var rv PushReview
	if err := json.Unmarshal(a.Payload, &rv); err != nil {
		return rv, err
	}
	if rv.PullRequest == nil && rv.OpenPullRequest == "" && p.DefaultBranch == "" && !p.IsTag() {
		if f, err := s.Store.Forge(ctx, p.EnvironmentID, p.ForgeID); err == nil {
			s.pullRequestFor(ctx, f, &rv, s.defaultBranch(ctx, f, rv.Owner, rv.Repo))
		}
	}
	return rv, nil
}

// pullRequestAfterPush does with the pull request of an approved push what the decision
// chose: open it, or not. A decision without the choice, from a client that doesn't offer
// it, raises a git.pr approval instead. A push to a branch with an open pull request
// records that it updates it.
func (s *Service) pullRequestAfterPush(ctx context.Context, p store.GitPush, a store.Approval, choice *PullRequestChoice) {
	rv, err := s.pushReview(ctx, p, a)
	if err != nil {
		return
	}
	switch {
	case rv.OpenPullRequest != "":
		if err := s.Store.SetGitPushPR(ctx, p.EnvironmentID, p.ID, "", rv.OpenPullRequest, PRUpdated); err != nil {
			s.Log.Error("git remote: record the pull request a push updates", "push", p.ID, "err", err)
		}
	case rv.PullRequest == nil:
	case choice == nil:
		// With Studio's own wording, one the agent wrote, which waits for the branch already, stays.
		s.proposePR(ctx, p, *rv.PullRequest, nil, !rv.PullRequestWritten)
	case choice.Open:
		_, _ = s.openPRNow(ctx, p, rv.PullRequest.chosen(choice).attributed(choice.Attribution))
	case rv.PullRequestWritten:
		if err := s.Store.SetGitPushPR(ctx, p.EnvironmentID, p.ID, "", "", notWithIt); err != nil {
			s.Log.Error("git remote: record a pull request left out", "push", p.ID, "err", err)
		}
	}
}

// PRUpdated is the pull request result of a push to a branch with an open pull request.
const PRUpdated = "updated"

// openPRNow opens a pushed branch's pull request without a git.pr approval, since the
// reviewer chose to, and records how it went. The error is the forge's, if it refused.
func (s *Service) openPRNow(ctx context.Context, p store.GitPush, pr PullRequest) (store.GitPush, error) {
	url, openErr := s.openPR(ctx, p, pr, nil)
	p.PRApprovalID, p.PRURL, p.PRResult = "", url, "opened"
	if openErr != nil {
		p.PRURL, p.PRResult = "", "failed: "+openErr.Error()
	}
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if err := s.Store.SetGitPushPR(sctx, p.EnvironmentID, p.ID, "", p.PRURL, p.PRResult); err != nil {
		s.Log.Error("git remote: record a pull request", "push", p.ID, "err", err)
	}
	return p, openErr
}

// openPullRequestOf is the web URL of the pull request open from head in p's repository,
// or "" if there is none or the forge did not say.
func (s *Service) openPullRequestOf(ctx context.Context, p store.GitPush, head string) string {
	f, err := s.Store.Forge(ctx, p.EnvironmentID, p.ForgeID)
	if err != nil {
		return ""
	}
	f, ok := apiForge(f)
	if !ok {
		return ""
	}
	ad, err := adapter(f, s.httpClient())
	if err != nil {
		return ""
	}
	token, err := s.token(ctx, f)
	if err != nil {
		return ""
	}
	url, _ := ad.OpenPullRequestOf(ctx, token, p.Owner, p.Repo, head)
	return url
}

// Errors of OpenPullRequest.
var (
	ErrNoPullRequest  = errors.New("the push has no pull request to open: it went to the repository's default branch, or its forge has no API")
	ErrPullRequestSet = errors.New("the push's pull request is open, or waiting for its approval")
	ErrNotPushed      = errors.New("only a pushed branch can have a pull request opened")
	// ErrForge wraps the forge's refusal to open a pull request.
	ErrForge = errors.New("the forge did not open the pull request")
)

// OpenPullRequest opens the pull request of a push that was approved without one, or whose
// pull request failed to open or was not approved, under title if it is set. approvalID is
// the push's git.push approval. When one turns out to be open from the branch already, the
// push records that it updates it.
func (s *Service) OpenPullRequest(ctx context.Context, envID, approvalID, title string, attribute bool) (store.GitPush, error) {
	s.httpClient()
	a, err := s.Store.Approval(ctx, envID, approvalID)
	if err != nil {
		return store.GitPush{}, err
	}
	if a.Kind != KindPush {
		return store.GitPush{}, ErrNotReview
	}
	p, err := s.Store.GitPushByApproval(ctx, envID, approvalID)
	if err != nil {
		return p, err
	}
	if p.State != store.PushPushed {
		return p, ErrNotPushed
	}
	if p.PRURL != "" || (p.PRApprovalID != "" && p.PRResult == "") {
		return p, ErrPullRequestSet
	}
	rv, err := s.pushReview(ctx, p, a)
	if err != nil {
		return p, err
	}
	if rv.OpenPullRequest != "" {
		return p, ErrPullRequestSet
	}
	if rv.PullRequest == nil {
		return p, ErrNoPullRequest
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	defer s.publish(envID, approvalID)
	// Someone may have opened it on the forge since the push.
	if url := s.openPullRequestOf(ctx, p, rv.PullRequest.Head); url != "" {
		p.PRApprovalID, p.PRURL, p.PRResult = "", url, PRUpdated
		sctx, scancel := settleCtx(ctx)
		defer scancel()
		return p, s.Store.SetGitPushPR(sctx, p.EnvironmentID, p.ID, "", url, PRUpdated)
	}
	pr := *rv.PullRequest
	if t := strings.TrimSpace(title); t != "" {
		pr.Title = truncate(t, 200)
	}
	p, err = s.openPRNow(ctx, p, pr.attributed(attribute))
	if err != nil {
		return p, fmt.Errorf("%w: %v", ErrForge, err)
	}
	return p, nil
}

// proposePR raises the git.pr approval for an approved push. One that waits for the same branch,
// whatever its base, is replaced, or with keep stays, and the push waits for it too.
//
// Where the repository's rules allow it, the pull request opens at once.
func (s *Service) proposePR(ctx context.Context, p store.GitPush, pr PullRequest, pics []Picture, keep bool) {
	payload, err := json.Marshal(prPayload{PushID: p.ID, PullRequest: pr, Pictures: pics})
	if err != nil {
		s.removePictures(pics)
		return
	}
	a, replaced, err := s.Store.ProposeGitPR(ctx, store.Approval{
		EnvironmentID: p.EnvironmentID, SandboxID: p.SandboxID, Kind: KindPR,
		Subject: fmt.Sprintf("%s/%s/%s:%s->%s", p.ForgeName, p.Owner, p.Repo, pr.Head, pr.Base), Payload: payload,
	}, p.ID, keep)
	if err != nil {
		s.Log.Error("git remote: propose PR", "push", p.ID, "err", err)
		s.removePictures(pics)
		return
	}
	for _, r := range replaced {
		s.removePictures(ApprovalPictures(r))
		s.publish(r.EnvironmentID, r.ID)
	}
	// One that waits already was asked about: it goes on waiting.
	if rule, err := s.ruleFor(ctx, p.EnvironmentID, p.ForgeID, repoPath(p), ActionPullRequest); err == nil && rule == RuleAllow && !keep {
		if _, err = s.byRule(ctx, a, s.decidePR, nil); err == nil {
			return
		}
		s.Log.Error("git remote: open a pull request by rule", "approval", a.ID, "err", err)
	}
	s.publish(p.EnvironmentID, a.ID)
}

// openFor bounds opening a pull request the user allowed.
const openFor = time.Minute

// decidePR settles a git.pr approval. Approving opens the pull request on the forge.
func (s *Service) decidePR(ctx context.Context, a store.Approval, d integrations.Decision) error {
	s.httpClient()
	st, err := status(d.Action)
	if err != nil {
		return err
	}
	var o PROptions
	if err := d.Read(&o); err != nil {
		return err
	}
	var pp prPayload
	if err := json.Unmarshal(a.Payload, &pp); err != nil {
		return err
	}
	p, err := s.Store.GitPush(ctx, a.EnvironmentID, pp.PushID)
	if err != nil {
		return err
	}
	if err := checkKeep(d, ActionPullRequest); err != nil {
		return err
	}
	pp.Note = strings.TrimSpace(d.Note)
	payload, err := json.Marshal(pp)
	if err != nil {
		return err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, st, payload); err != nil {
		return err
	}
	defer s.publish(a.EnvironmentID, a.ID)
	defer s.removePictures(pp.Pictures)
	// Every push that waits for it is settled: the branch may have been pushed again since.
	settle := func(url, result string) error {
		sctx, scancel := settleCtx(ctx)
		defer scancel()
		return s.Store.SettleGitPushPRs(sctx, p.EnvironmentID, a.ID, url, result)
	}
	if st != store.StatusApproved {
		return settle("", "not opened: "+st)
	}
	s.keep(ctx, a.EnvironmentID, p.ForgeID, repoPath(p), ActionPullRequest, d)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openFor)
	defer cancel()
	pr := pp.PullRequest.separated()
	if c := o.PullRequest; c != nil {
		pr = pr.chosen(c).attributed(c.Attribution)
	} else {
		pr = pr.attributed(false)
	}
	url, err := s.openPR(ctx, p, pr, pp.Pictures)
	if err != nil {
		return settle("", "failed: "+err.Error())
	}
	return settle(url, "opened")
}

func (s *Service) openPR(ctx context.Context, p store.GitPush, pr PullRequest, pics []Picture) (string, error) {
	f, err := s.Store.Forge(ctx, p.EnvironmentID, p.ForgeID)
	if err != nil {
		return "", errors.New("the forge was removed from Sandbox Studio")
	}
	f, ok := apiForge(f)
	if !ok {
		return "", errors.New(noAPI(f))
	}
	ad, err := adapter(f, s.httpClient())
	if err != nil {
		return "", err
	}
	token, err := s.token(ctx, f)
	if err != nil {
		return "", fmt.Errorf("the forge's token: %w", err)
	}
	pl, err := s.placer(ad, f, token, p.Owner, p.Repo, 0, pics)
	if err != nil {
		return "", err
	}
	if pr.Body, err = pl.place(ctx, pr.Body); err != nil {
		return "", err
	}
	return ad.OpenPullRequest(ctx, token, p.Owner, p.Repo, pr)
}

// TestForge checks that a forge's token works and returns the account it belongs to. An ssh
// forge's API token is checked through its API, and a repository, if named, over SSH.
func (s *Service) TestForge(ctx context.Context, f store.Forge, repo string) (Check, error) {
	var c Check
	api, withAPI := apiForge(f)
	if withAPI {
		ad, err := adapter(api, s.httpClient())
		if err != nil {
			return c, err
		}
		token, err := s.token(ctx, api)
		if err != nil {
			return c, fmt.Errorf("the forge's token: %w", err)
		}
		if c.Account, err = ad.Check(ctx, token); err != nil {
			return c, err
		}
	}
	if repo == "" && f.Kind == KindLocal {
		if _, err := CheckLocalPath(f.BaseURL); err != nil {
			return c, err
		}
		return c, nil
	}
	if repo == "" {
		if !withAPI {
			return c, fmt.Errorf("%w: name a repository to test with", ErrInvalid)
		}
		return c, nil
	}
	owner, name, ok := splitPath(strings.Trim(repo, "/"))
	if !ok || badOwner(f.Kind, owner) {
		return c, fmt.Errorf("%w: %q is not a repository path on this forge", ErrInvalid, repo)
	}
	t := target{forge: f, owner: owner, repo: name, deny: s.protected()}
	n, err := s.branches(ctx, t)
	if err != nil {
		return c, err
	}
	c.Repo, c.Branches = t.path(), n
	c.PushRefused = s.pushRefused(ctx, t)
	return c, nil
}

// Check is the outcome of testing a forge.
type Check struct {
	Account
	Repo        string // the repository tested, if any
	Branches    int    // the branches it has
	PushRefused string // why the forge would refuse Studio's pushes to it, if it says so up front
}

// pushRefused asks the forge for the repository's refs as a push would, without pushing, and
// says why it refuses if it does: a token that can read but not write is refused here. Other
// errors are left to the push; the test already showed the forge answers. Only token forges
// are asked: over SSH it would take a second signature, which an agent may want confirmed,
// and a local folder has no credential to refuse.
func (s *Service) pushRefused(ctx context.Context, t target) string {
	if t.forge.Kind == KindSSH || t.forge.Kind == KindLocal {
		return ""
	}
	token, err := s.token(ctx, t.forge)
	if err != nil {
		return ""
	}
	rm, err := s.remote(t, token)
	if err != nil {
		return ""
	}
	sess, err := rm.tr.NewReceivePackSession(rm.ep, rm.auth)
	if err == nil {
		defer sess.Close()
		_, err = sess.AdvertisedReferencesContext(ctx)
	}
	if errors.Is(err, transport.ErrAuthorizationFailed) || errors.Is(err, transport.ErrAuthenticationRequired) {
		return mask(pushRefusal(err, t.path()).Error(), token)
	}
	return ""
}

// branches counts a repository's branches, reading its advertisement with Studio's
// credential.
func (s *Service) branches(ctx context.Context, t target) (int, error) {
	token, err := s.token(ctx, t.forge)
	if err != nil {
		return 0, fmt.Errorf("the forge's credential: %w", err)
	}
	rm, err := s.remote(t, token)
	if err != nil {
		return 0, err
	}
	sess, err := rm.tr.NewUploadPackSession(rm.ep, rm.auth)
	if err != nil {
		return 0, err
	}
	defer sess.Close()
	ar, err := sess.AdvertisedReferencesContext(ctx)
	switch {
	case errors.Is(err, transport.ErrEmptyRemoteRepository):
		return 0, nil
	case errors.Is(err, transport.ErrRepositoryNotFound):
		return 0, fmt.Errorf("the forge has no repository %s, or Studio's credential can't see it", t.path())
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed):
		return 0, fmt.Errorf("the forge refused Studio's credential for %s", t.path())
	case err != nil:
		return 0, err
	}
	n := 0
	for name := range ar.References {
		if plumbing.ReferenceName(name).IsBranch() {
			n++
		}
	}
	return n, nil
}

// Forget removes the staging repositories of a forge that was removed from an environment.
func (s *Service) Forget(envID, forgeID string) {
	dirs, _ := filepath.Glob(filepath.Join(s.Dir, envID, "*", forgeID))
	for _, d := range dirs {
		if err := os.RemoveAll(d); err != nil && s.Log != nil {
			s.Log.Error("git remote: remove staging", "dir", d, "err", err)
		}
	}
}
