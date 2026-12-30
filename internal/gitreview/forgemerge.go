package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// KindMerge is the approval an ask to merge a pull request raises (docs/git-review.md#merging).
// Studio merges the commit the card showed and no other: what is pushed to the pull request
// afterwards has to be looked at first.
const KindMerge = "git.merge"

// Ways to merge.
const (
	MethodMerge  = "merge"  // a merge commit
	MethodSquash = "squash" // one commit of all
	MethodRebase = "rebase" // the commits on top of the base branch
)

// Whether the forge would merge now.
const (
	ReadyYes     = "yes"
	ReadyNo      = "no"
	ReadyUnknown = "unknown" // it is still working it out, or doesn't say
)

// MergeInfo is what a forge says about merging a pull request, now.
type MergeInfo struct {
	Head      string // the commit it would merge
	Base      string // the branch it merges into
	Open      bool
	Merged    bool
	Draft     bool
	Ready     string
	Conflicts bool     // it is not ready since it conflicts with the base branch
	Why       string   // why it isn't ready, in words
	Methods   []string // the ways the repository allows, its usual one first
}

// Merger merges pull requests.
type Merger interface {
	// MergeInfo asks whether and how a pull request can be merged.
	MergeInfo(ctx context.Context, token, owner, repo string, number int) (MergeInfo, error)
	// Merge merges the pull request if head is still its newest commit, and returns the commit
	// it made on the base branch, where the forge says.
	Merge(ctx context.Context, token, owner, repo string, number int, method, head string) (string, error)
}

// MergeDraft is the payload of a git.merge approval: the pull request as it was read, and once
// decided what became of it.
type MergeDraft struct {
	Teammate  string `json:"teammate,omitempty" doc:"The teammate owning the sandbox; empty for unowned sandboxes"`
	Sandbox   string `json:"sandbox" doc:"The sandbox's name"`
	Forge     string `json:"forge"`
	ForgeID   string `json:"forgeId"`
	ForgeHost string `json:"forgeHost" doc:"The forge's host"`
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	Account   string `json:"account,omitempty" doc:"The forge account that merges: the user's token's"`

	PullRequest   MergePullRequest `json:"pullRequest"`
	Diff          string           `json:"diff" doc:"The pull request's unified diff"`
	DiffTruncated bool             `json:"diffTruncated,omitempty"`
	CIFiles       []string         `json:"ciFiles,omitempty" doc:"The CI files, such as .github/workflows, that it changes"`
	CheckState    string           `json:"checkState" enum:"none,pending,success,failure" doc:"The sum of its checks"`
	Checks        []PRCheck        `json:"checks" nullable:"false" doc:"The CI checks of its newest commit"`
	ChecksNote    string           `json:"checksNote,omitempty" doc:"What couldn't be read of the checks"`
	Ready         string           `json:"ready" enum:"yes,no,unknown" doc:"Whether the forge would merge it as it is"`
	Conflicts     bool             `json:"conflicts,omitempty" doc:"It conflicts with the branch it merges into"`
	Why           string           `json:"why,omitempty" doc:"Why it isn't ready"`
	Methods       []string         `json:"methods" nullable:"false" doc:"The ways the repository allows: merge, squash and rebase"`
	Method        string           `json:"method" enum:"merge,squash,rebase" doc:"The way proposed, and once approved the one the user chose"`
	ReadAt        time.Time        `json:"readAt" doc:"When the forge said all this"`
	Asks          string           `json:"asks,omitempty" doc:"Why it asks although the repository's rules allow merging"`

	// IdempotencyKey is the agent's key for the ask: asking again with it answers with this one.
	IdempotencyKey string `json:"idempotencyKey,omitempty" doc:"The agent's key for this ask, so that asking again doesn't ask twice"`
	State          string `json:"state,omitempty" enum:"merged,discarded,failed" doc:"Empty until it is decided and, once approved, merged"`
	MergedSHA      string `json:"mergedSha,omitempty" doc:"The commit on the base branch, where the forge said"`
	Result         string `json:"result,omitempty" doc:"Why merging failed"`
	Note           string `json:"note,omitempty" doc:"The user's note"`
	// ChatID is the chat that asked, which hears of the answer (internal/decisions).
	ChatID string `json:"chatId,omitempty" hidden:"true"`
}

// MergePullRequest is the pull request of a merge: what PullRequestInfo has without its reviews
// and comments.
type MergePullRequest struct {
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	Body        string     `json:"body,omitempty"`
	URL         string     `json:"url,omitempty"`
	Author      string     `json:"author"`
	Base        PRBranch   `json:"base"`
	Head        PRBranch   `json:"head" doc:"Its sha is the commit that is merged"`
	Commits     []PRCommit `json:"commits" nullable:"false"`
	MoreCommits bool       `json:"moreCommits,omitempty"`
	Files       []PRFile   `json:"files" nullable:"false"`
	MoreFiles   bool       `json:"moreFiles,omitempty"`
}

// Merge states.
const (
	MergeDone      = "merged"
	MergeDiscarded = "discarded"
	MergeFailed    = "failed"
)

// MergeOptions are a git.merge decision's own.
type MergeOptions struct {
	Method string `json:"method,omitempty" enum:"merge,squash,rebase" doc:"How to merge, one of the card's methods; empty merges as the card proposes"`
	Head   string `json:"head,omitempty" maxLength:"64" doc:"The newest commit the user saw. The decision is refused if the card shows another by now"`
}

// ErrMoved is an allow for a pull request that changed since its card showed it. The card shows it
// as it is now.
var ErrMoved = errors.New("the pull request changed since you looked: its card now shows it as it is, so look again")

// ErrMerge is a pull request that can't be read or merged now.
var ErrMerge = errors.New("could not merge")

// MergeDetail returns the draft of a git.merge approval.
func MergeDetail(a store.Approval) (*MergeDraft, error) {
	var d MergeDraft
	if err := json.Unmarshal(a.Payload, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// merges is a pull request on its forge, for merging it.
type merges struct {
	forge  store.Forge
	rv     Reviewer
	merger Merger
	token  string
	owner  string
	repo   string
	number int
}

func (m merges) path() string { return target{owner: m.owner, repo: m.repo}.path() }

// mergesOf is the pull request of a draft.
func (s *Service) mergesOf(ctx context.Context, envID string, d *MergeDraft) (merges, error) {
	m := merges{owner: d.Owner, repo: d.Repo, number: d.PullRequest.Number}
	f, err := s.Store.Forge(ctx, envID, d.ForgeID)
	if err != nil {
		return m, errors.New("the forge was removed from Sandbox Studio")
	}
	f, ok := apiForge(f)
	if !ok {
		return m, errors.New(noAPI(f))
	}
	ad, err := adapter(f, s.httpClient())
	if err != nil {
		return m, err
	}
	m.forge = f
	m.rv, _ = ad.(Reviewer)
	if m.merger, ok = ad.(Merger); !ok || m.rv == nil {
		return m, fmt.Errorf("%s has no API to merge with", f.Name)
	}
	if m.token, err = s.token(ctx, f); err != nil {
		return m, fmt.Errorf("the forge's token: %w", err)
	}
	return m, nil
}

// mergeAskTimes is how often, and mergeAskEvery how far apart, a forge is asked that still works out
// whether it can merge.
const (
	mergeAskTimes = 4
	mergeAskEvery = 1500 * time.Millisecond
)

// readMerge reads the pull request into d. All of it is of one commit: where one is pushed while
// it reads, it reads again.
func (s *Service) readMerge(ctx context.Context, m merges, d *MergeDraft) (MergeInfo, error) {
	var last MergeInfo
	for range 3 {
		info, err := m.rv.ReadPullRequest(ctx, m.token, m.owner, m.repo, m.number)
		if err != nil {
			return last, err
		}
		d.PullRequest = MergePullRequest{Number: info.Number, Title: info.Title, Body: info.Body, URL: info.URL, Author: info.Author, Base: info.Base,
			Head: info.Head, Commits: info.Commits, MoreCommits: info.MoreCommits, Files: info.Files, MoreFiles: info.MoreFiles}
		if d.Diff, d.DiffTruncated, err = m.rv.PullRequestDiff(ctx, m.token, m.owner, m.repo, m.number, s.Limits.MaxDiff); err != nil {
			return last, fmt.Errorf("the pull request's diff: %w", err)
		}
		checksHead := info.Head.SHA
		d.CheckState, d.Checks, d.ChecksNote = "none", []PRCheck{}, ""
		if cr, ok := m.rv.(CheckReader); !ok {
			d.ChecksNote = "Studio can't read this forge's checks"
		} else if checks, err := cr.PullRequestChecks(ctx, m.token, m.owner, m.repo, m.number); err != nil {
			d.ChecksNote = "the checks couldn't be read: " + mask(err.Error(), m.token)
		} else {
			checksHead, d.CheckState, d.Checks, d.ChecksNote = checks.Head, checks.State, checks.Checks, checks.Note
		}
		for i := range mergeAskTimes {
			if i > 0 {
				select {
				case <-ctx.Done():
					return last, ctx.Err()
				case <-time.After(mergeAskEvery):
				}
			}
			if last, err = m.merger.MergeInfo(ctx, m.token, m.owner, m.repo, m.number); err != nil {
				return last, err
			}
			if last.Ready != ReadyUnknown || !last.Open {
				break
			}
		}
		d.Ready, d.Conflicts, d.Why, d.Methods, d.ReadAt = last.Ready, last.Conflicts, last.Why, last.Methods, time.Now()
		if d.Methods == nil {
			d.Methods = []string{}
		}
		d.CIFiles = nil
		for _, f := range d.PullRequest.Files {
			if isCIFile(f.Path) {
				d.CIFiles = append(d.CIFiles, f.Path)
			}
		}
		if last.Head == info.Head.SHA && checksHead == info.Head.SHA && last.Base == info.Base.Ref {
			return last, nil
		}
	}
	return last, errors.New("the pull request keeps changing; ask again once its pushes are done")
}

// whyMergeAsks says why merging asks where the rules allow it: only a pull request whose checks
// passed, that the forge would merge and that leaves the CI alone goes through. Empty: it does.
func whyMergeAsks(d *MergeDraft) string {
	passed := slices.ContainsFunc(d.Checks, func(c PRCheck) bool { return c.State == CheckSuccess })
	switch {
	case d.ChecksNote != "":
		return "its checks couldn't all be read"
	case d.CheckState == CheckPending:
		return "its checks haven't finished"
	case d.CheckState == CheckFailure:
		return "a check failed"
	case d.CheckState != CheckSuccess || !passed:
		return "it has no checks that passed"
	case d.Ready != ReadyYes:
		return "the forge doesn't say that it can be merged"
	case len(d.CIFiles) > 0:
		return "it changes CI files (" + listed(d.CIFiles, 3) + ")"
	case d.PullRequest.MoreFiles:
		return "it changes more files than Studio looks through for CI files"
	}
	return ""
}

func (s *Service) toolPullRequestMerge(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		pullRequestArgs
		Method string `json:"method"`
		Key    string `json:"idempotency_key"`
	}
	if err := decodeArgs(params, &in); err != nil {
		return nil, err
	}
	switch in.Method {
	case "", MethodMerge, MethodSquash, MethodRebase:
	default:
		return nil, integrations.ToolError("method is merge, squash or rebase, not %q", in.Method)
	}
	key := strings.TrimSpace(in.Key)
	if key != "" {
		// Asked again, as after a timeout: the ask made with the key answers.
		a, err := s.Store.ApprovalByKey(ctx, sb.EnvironmentID, sb.ID, KindMerge, key)
		if err == nil {
			d, err := MergeDetail(a)
			if err != nil {
				return nil, err
			}
			return mergeView(a, *d), nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	forge, repository, err := s.pullRequestsOf(ctx, sb, in.Forge, in.Repository)
	if err != nil {
		return nil, err
	}
	in.Forge, in.Repository = forge, repository
	f, rv, err := s.reviewForge(ctx, sb.EnvironmentID, in.Forge)
	if err != nil {
		return nil, err
	}
	merger, ok := rv.(Merger)
	if !ok {
		return nil, integrations.ToolError("%s has no API to merge with", f.Name)
	}
	owner, repo, err := in.split(ctx, s, f)
	if err != nil {
		return nil, err
	}
	m := merges{forge: f, rv: rv, merger: merger, owner: owner, repo: repo, number: in.Number}
	rule, err := s.toolRule(ctx, sb.EnvironmentID, f.ID, m.path(), ActionMerge)
	if err != nil {
		return nil, err
	}
	if m.token, err = s.token(ctx, f); err != nil {
		return nil, fmt.Errorf("the forge's token: %w", err)
	}
	rctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	draft := MergeDraft{Forge: f.Name, ForgeID: f.ID, ForgeHost: forgeHost(f), Owner: owner, Repo: repo, Sandbox: sb.Name, IdempotencyKey: key,
		ChatID: agentproto.CallerChat(ctx)}
	info, err := s.readMerge(rctx, m, &draft)
	if err != nil {
		return nil, integrations.ToolError("%s", mask(err.Error(), m.token))
	}
	pr := fmt.Sprintf("%s#%d", m.path(), in.Number)
	switch {
	case info.Merged:
		return map[string]any{"status": MergeDone, "forge": f.Name, "pullRequest": pr, "url": draft.PullRequest.URL, "note": "it was merged already"}, nil
	case !info.Open:
		return nil, integrations.ToolError("%s is closed", pr)
	case info.Draft:
		return nil, integrations.ToolError("%s is a draft; the user marks it ready for review on %s", pr, f.Name)
	case info.Conflicts:
		return nil, integrations.ToolError("%s conflicts with %s: bring %s into its branch, resolve the conflicts and push, then ask again", pr, info.Base, info.Base)
	case len(info.Methods) == 0:
		return nil, integrations.ToolError("%s allows no way to merge that Studio knows", pr)
	}
	draft.Method = info.Methods[0]
	if in.Method != "" {
		if !slices.Contains(info.Methods, in.Method) {
			return nil, integrations.ToolError("the repository doesn't allow %s; it allows %s", in.Method, strings.Join(info.Methods, ", "))
		}
		draft.Method = in.Method
	}
	if ad, ok := rv.(Adapter); ok {
		if acct, err := ad.Check(rctx, m.token); err == nil {
			draft.Account = acct.User
		}
	}
	if sb.TeammateID != "" {
		if tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID); err == nil {
			draft.Teammate = tm.Name
		}
	}
	if rule == RuleAllow {
		draft.Asks = whyMergeAsks(&draft)
	}
	payload, err := json.Marshal(draft)
	if err != nil {
		return nil, err
	}
	a, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindMerge,
		Subject: fmt.Sprintf("%s/%s", f.Name, pr), Payload: payload})
	if err != nil {
		return nil, err
	}
	if !created {
		// The card that waits shows the pull request as it is now.
		if err := s.Store.SetPendingApprovalPayload(ctx, a.EnvironmentID, a.ID, payload); errors.Is(err, store.ErrNotFound) {
			return nil, integrations.ToolError("the user is deciding on %s right now; ask again in a moment", pr)
		} else if err != nil {
			return nil, err
		}
		a.Payload = payload
	}
	if rule == RuleAllow && draft.Asks == "" {
		if a, err = s.byRule(ctx, a, s.decideMerge, MergeOptions{Head: draft.PullRequest.Head.SHA}); errors.Is(err, ErrMoved) {
			return nil, integrations.ToolError("%s changed while Studio read it; ask again", pr)
		} else if err != nil {
			return nil, err
		}
		if d, err := MergeDetail(a); err == nil {
			draft = *d
		}
		return mergeView(a, draft), nil
	}
	s.publish(sb.EnvironmentID, a.ID)
	return mergeView(a, draft), nil
}

// mergeView is an ask to merge as git_pull_request_merge and approval_status show it.
func mergeView(a store.Approval, d MergeDraft) map[string]any {
	v := map[string]any{"forge": d.Forge, "pullRequest": fmt.Sprintf("%s#%d", target{owner: d.Owner, repo: d.Repo}.path(), d.PullRequest.Number)}
	switch {
	case d.State == MergeDone:
		v["status"], v["method"], v["url"] = MergeDone, d.Method, d.PullRequest.URL
		if d.MergedSHA != "" {
			v["commit"] = d.MergedSHA
		}
	case d.State == MergeFailed:
		v["status"], v["reason"] = "failed", d.Result
	case d.State == MergeDiscarded:
		v["status"] = "declined"
		if a.Status == store.StatusDismissed {
			v["status"] = "dismissed"
		}
	case a.Status == store.StatusPending:
		v["status"], v["approval"], v["checks"] = "awaiting approval", a.ID, d.CheckState
		if d.Asks != "" {
			v["asks"] = "the repository's rules allow merging, but " + d.Asks
		}
	default:
		v["status"] = "merging"
	}
	if d.Note != "" {
		v["note"] = d.Note
	}
	return v
}

// mergeOutcome is what became of an ask to merge: merged, declined, or failed.
func (s *Service) mergeOutcome(ctx context.Context, a store.Approval) (map[string]any, bool, error) {
	d, err := MergeDetail(a)
	if err != nil {
		return nil, false, err
	}
	if d.State == "" {
		return nil, false, nil
	}
	return mergeView(a, *d), true, nil
}

// RefreshMerge reads the pull request of a git.merge approval that waits again, so its card shows
// it with the checks it has now.
func (s *Service) RefreshMerge(ctx context.Context, envID, approvalID string) (store.Approval, error) {
	s.httpClient()
	a, err := s.Store.Approval(ctx, envID, approvalID)
	if err != nil {
		return a, err
	}
	if a.Kind != KindMerge {
		return a, ErrNotReview
	}
	if a.Status != store.StatusPending {
		return a, nil
	}
	d, err := MergeDetail(a)
	if err != nil {
		return a, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	m, err := s.mergesOf(ctx, envID, d)
	if err != nil {
		return a, fmt.Errorf("%w: %v", ErrMerge, err)
	}
	was := *d
	if _, err := s.readMerge(ctx, m, d); err != nil {
		return a, fmt.Errorf("%w: %s", ErrMerge, mask(err.Error(), m.token))
	}
	return s.updateMerge(ctx, a, was, d)
}

// updateMerge puts d, the pull request read again, on its card. One that was decided meanwhile
// stays as it is.
func (s *Service) updateMerge(ctx context.Context, a store.Approval, was MergeDraft, d *MergeDraft) (store.Approval, error) {
	if !slices.Contains(d.Methods, d.Method) && len(d.Methods) > 0 {
		d.Method = d.Methods[0]
	}
	if was.Asks != "" {
		d.Asks = whyMergeAsks(d)
	}
	payload, err := json.Marshal(d)
	if err != nil {
		return a, err
	}
	if err := s.Store.SetPendingApprovalPayload(ctx, a.EnvironmentID, a.ID, payload); err != nil && !errors.Is(err, store.ErrNotFound) {
		return a, err
	}
	// Open pages read a card that changed; one that only was read again says nothing new.
	was.ReadAt, a.Payload = d.ReadAt, payload
	if before, err := json.Marshal(was); err != nil || string(before) != string(payload) {
		s.publish(a.EnvironmentID, a.ID)
	}
	return s.Store.Approval(ctx, a.EnvironmentID, a.ID)
}

// decideMerge settles a git.merge approval. Approving merges the pull request at the commit the
// card showed, the way the user chose; when it moved on, the card shows it anew and still waits.
func (s *Service) decideMerge(ctx context.Context, a store.Approval, d integrations.Decision) error {
	s.httpClient()
	st, err := status(d.Action)
	if err != nil {
		return err
	}
	var o MergeOptions
	if err := d.Read(&o); err != nil {
		return err
	}
	draft, err := MergeDetail(a)
	if err != nil {
		return err
	}
	if err := checkKeep(d, ActionMerge); err != nil {
		return err
	}
	// Decided, it settles even if the user's request goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	var m merges
	merged := false
	if st == store.StatusApproved {
		if o.Method != "" {
			if !slices.Contains(draft.Methods, o.Method) {
				return fmt.Errorf("%w: the repository doesn't allow %s", integrations.ErrAction, o.Method)
			}
			draft.Method = o.Method
		}
		if o.Head != "" && o.Head != draft.PullRequest.Head.SHA {
			return ErrMoved
		}
		if m, err = s.mergesOf(ctx, a.EnvironmentID, draft); err != nil {
			return fmt.Errorf("%w: %v", ErrMerge, err)
		}
		now, err := m.merger.MergeInfo(ctx, m.token, m.owner, m.repo, m.number)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrMerge, mask(err.Error(), m.token))
		}
		if now.Head != draft.PullRequest.Head.SHA || now.Base != draft.PullRequest.Base.Ref {
			was := *draft
			if _, err := s.readMerge(ctx, m, draft); err != nil {
				return fmt.Errorf("%w: %s", ErrMerge, mask(err.Error(), m.token))
			}
			if _, err := s.updateMerge(ctx, a, was, draft); err != nil {
				return err
			}
			return ErrMoved
		}
		if !now.Merged && !now.Open {
			return fmt.Errorf("%w: the pull request is closed", ErrMerge)
		}
		merged = now.Merged
	}
	if err := s.Store.DecideApproval(ctx, a.EnvironmentID, a.ID, st, ""); err != nil {
		return err
	}
	defer s.publish(a.EnvironmentID, a.ID)
	draft.Note = strings.TrimSpace(d.Note)
	switch {
	case st != store.StatusApproved:
		draft.State = MergeDiscarded
	case merged:
		draft.State, draft.Result = MergeDone, "it was merged already"
	default:
		s.keep(ctx, a.EnvironmentID, draft.ForgeID, m.path(), ActionMerge, d)
		sha, err := m.merger.Merge(ctx, m.token, m.owner, m.repo, m.number, draft.Method, draft.PullRequest.Head.SHA)
		if err != nil {
			s.Log.Info("git remote: approved merge failed", "approval", a.ID, "err", err)
			draft.State, draft.Result = MergeFailed, mask(err.Error(), m.token)
			break
		}
		draft.State, draft.MergedSHA = MergeDone, sha
		// The mirrors of the repository are behind now: the next push fetches first.
		s.fetches.forget(mirrorKey(target{sb: store.Sandbox{ID: a.SandboxID, EnvironmentID: a.EnvironmentID}, forge: m.forge, owner: m.owner, repo: m.repo}))
	}
	payload, err := json.Marshal(draft)
	if err != nil {
		return err
	}
	sctx, scancel := settleCtx(ctx)
	defer scancel()
	return s.Store.SetApprovalPayload(sctx, a.EnvironmentID, a.ID, payload)
}

// allowedMethods puts the repository's usual way to merge first.
func allowedMethods(usual string, allowed map[string]bool) []string {
	var out []string
	for _, m := range []string{MethodMerge, MethodSquash, MethodRebase} {
		if !allowed[m] {
			continue
		}
		if m == usual {
			out = slices.Insert(out, 0, m)
		} else {
			out = append(out, m)
		}
	}
	return out
}

// yes reads a setting that a forge leaves out where the token may not see it, or for its default.
func yes(v *bool) bool { return v == nil || *v }

func repoAPIPath(owner, repo string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

// --- Forgejo and Gitea ----------------------------------------------------------------------

func (f *Forgejo) MergeInfo(ctx context.Context, token, owner, repo string, number int) (MergeInfo, error) {
	var pr struct {
		State     string   `json:"state"`
		Merged    bool     `json:"merged"`
		Draft     bool     `json:"draft"`
		Mergeable bool     `json:"mergeable"`
		Base      PRBranch `json:"base"`
		Head      PRBranch `json:"head"`
	}
	base := repoAPIPath(owner, repo)
	if err := f.call(ctx, token, http.MethodGet, base+"/pulls/"+strconv.Itoa(number), nil, &pr); err != nil {
		return MergeInfo{}, err
	}
	var r struct {
		Merge   *bool  `json:"allow_merge_commits"`
		Rebase  *bool  `json:"allow_rebase"`
		Squash  *bool  `json:"allow_squash_merge"`
		Default string `json:"default_merge_style"`
	}
	if err := f.call(ctx, token, http.MethodGet, base, nil, &r); err != nil {
		return MergeInfo{}, err
	}
	info := MergeInfo{Head: pr.Head.SHA, Base: pr.Base.Ref, Open: pr.State == "open", Merged: pr.Merged, Draft: pr.Draft, Ready: ReadyYes,
		Methods: allowedMethods(r.Default, map[string]bool{MethodMerge: yes(r.Merge), MethodSquash: yes(r.Squash), MethodRebase: yes(r.Rebase)})}
	switch {
	case !info.Open:
		info.Ready = ReadyNo
	case pr.Draft:
		info.Ready, info.Why = ReadyNo, "It is a draft."
	case !pr.Mergeable:
		// It says no more: a conflict, a protected branch, or a check it still makes.
		info.Ready, info.Why = ReadyNo, "The forge says it can't be merged now: it may conflict with "+pr.Base.Ref+"."
	}
	return info, nil
}

// Merge merges with the forge's own message. The answer has no body, so the commit isn't known.
func (f *Forgejo) Merge(ctx context.Context, token, owner, repo string, number int, method, head string) (string, error) {
	return "", f.call(ctx, token, http.MethodPost, repoAPIPath(owner, repo)+"/pulls/"+strconv.Itoa(number)+"/merge",
		map[string]any{"Do": method, "head_commit_id": head}, nil)
}

// --- GitHub ---------------------------------------------------------------------------------

func (g *GitHub) MergeInfo(ctx context.Context, token, owner, repo string, number int) (MergeInfo, error) {
	var pr struct {
		State          string   `json:"state"`
		Merged         bool     `json:"merged"`
		Draft          bool     `json:"draft"`
		Mergeable      *bool    `json:"mergeable"`
		MergeableState string   `json:"mergeable_state"`
		Base           PRBranch `json:"base"`
		Head           PRBranch `json:"head"`
	}
	base := repoAPIPath(owner, repo)
	if err := g.rest(ctx, token, http.MethodGet, base+"/pulls/"+strconv.Itoa(number), nil, &pr); err != nil {
		return MergeInfo{}, err
	}
	var r struct {
		Merge  *bool `json:"allow_merge_commit"`
		Rebase *bool `json:"allow_rebase_merge"`
		Squash *bool `json:"allow_squash_merge"`
	}
	if err := g.rest(ctx, token, http.MethodGet, base, nil, &r); err != nil {
		return MergeInfo{}, err
	}
	info := MergeInfo{Head: pr.Head.SHA, Base: pr.Base.Ref, Open: pr.State == "open", Merged: pr.Merged, Draft: pr.Draft, Ready: ReadyYes,
		Methods: allowedMethods(MethodMerge, map[string]bool{MethodMerge: yes(r.Merge), MethodSquash: yes(r.Squash), MethodRebase: yes(r.Rebase)})}
	switch {
	case !info.Open:
		info.Ready = ReadyNo
	case pr.Draft || pr.MergeableState == "draft":
		info.Ready, info.Why = ReadyNo, "It is a draft."
	case pr.Mergeable == nil:
		info.Ready, info.Why = ReadyUnknown, "GitHub is still working out whether it can be merged."
	case !*pr.Mergeable || pr.MergeableState == "dirty":
		info.Ready, info.Conflicts, info.Why = ReadyNo, true, "It conflicts with "+pr.Base.Ref+"."
	case pr.MergeableState == "blocked":
		info.Ready, info.Why = ReadyNo, "The rules of "+pr.Base.Ref+" hold it back: a review or a check it needs is missing."
	case pr.MergeableState == "behind":
		info.Ready, info.Why = ReadyNo, "Its branch has to be brought up to date with "+pr.Base.Ref+" first."
	}
	return info, nil
}

func (g *GitHub) Merge(ctx context.Context, token, owner, repo string, number int, method, head string) (string, error) {
	var out struct {
		SHA string `json:"sha"`
	}
	err := g.rest(ctx, token, http.MethodPut, repoAPIPath(owner, repo)+"/pulls/"+strconv.Itoa(number)+"/merge",
		map[string]any{"merge_method": method, "sha": head}, &out)
	return out.SHA, err
}

// --- GitLab ---------------------------------------------------------------------------------

// gitlabHolds are the words for why GitLab wouldn't merge, by its detailed_merge_status.
var gitlabHolds = map[string]string{
	"ci_must_pass":             "Its pipeline has to pass first.",
	"ci_still_running":         "Its pipeline still runs.",
	"discussions_not_resolved": "It has threads that aren't resolved.",
	"draft_status":             "It is a draft.",
	"need_rebase":              "Its branch has to be rebased first.",
	"not_approved":             "It needs an approval.",
	"requested_changes":        "A reviewer asked for changes.",
	"merge_request_blocked":    "Another merge request blocks it.",
	"external_status_checks":   "An external check has to pass first.",
}

func (g *GitLab) MergeInfo(ctx context.Context, token, owner, repo string, number int) (MergeInfo, error) {
	var mr struct {
		State     string `json:"state"`
		SHA       string `json:"sha"`
		Target    string `json:"target_branch"`
		Draft     bool   `json:"draft"`
		Conflicts bool   `json:"has_conflicts"`
		Status    string `json:"detailed_merge_status"`
		Squash    bool   `json:"squash"`
	}
	if err := g.call(ctx, token, http.MethodGet, g.mr(owner, repo, number), nil, &mr); err != nil {
		return MergeInfo{}, err
	}
	var p struct {
		Method string `json:"merge_method"`
		Squash string `json:"squash_option"`
	}
	if err := g.call(ctx, token, http.MethodGet, "/projects/"+gitlabProject(owner, repo), nil, &p); err != nil {
		return MergeInfo{}, err
	}
	// A project that only fast-forwards puts the commits on the target branch as they are.
	plain := MethodMerge
	if p.Method == "ff" {
		plain = MethodRebase
	}
	usual := plain
	if mr.Squash {
		usual = MethodSquash
	}
	state, merged := gitlabState(mr.State)
	info := MergeInfo{Head: mr.SHA, Base: mr.Target, Open: state == "open", Merged: merged, Draft: mr.Draft, Ready: ReadyNo,
		Methods: allowedMethods(usual, map[string]bool{plain: p.Squash != "always", MethodSquash: p.Squash != "never"})}
	switch {
	case !info.Open:
	case mr.Status == "mergeable":
		info.Ready = ReadyYes
	case mr.Conflicts || mr.Status == "conflict" || mr.Status == "broken_status":
		info.Conflicts, info.Why = true, "It conflicts with "+mr.Target+"."
	case mr.Status == "" || mr.Status == "checking" || mr.Status == "unchecked" || mr.Status == "preparing" || mr.Status == "approvals_syncing":
		info.Ready, info.Why = ReadyUnknown, "GitLab is still working out whether it can be merged."
	default:
		if info.Why = gitlabHolds[mr.Status]; info.Why == "" {
			info.Why = "GitLab holds it back: " + strings.ReplaceAll(mr.Status, "_", " ") + "."
		}
	}
	return info, nil
}

func (g *GitLab) Merge(ctx context.Context, token, owner, repo string, number int, method, head string) (string, error) {
	var out struct {
		State  string `json:"state"`
		Merge  string `json:"merge_commit_sha"`
		Squash string `json:"squash_commit_sha"`
	}
	if err := g.call(ctx, token, http.MethodPut, g.mr(owner, repo, number)+"/merge", map[string]any{"sha": head, "squash": method == MethodSquash}, &out); err != nil {
		return "", err
	}
	if _, merged := gitlabState(out.State); !merged {
		return "", fmt.Errorf("GitLab took the request but left the merge request %s", out.State)
	}
	if out.Merge != "" {
		return out.Merge, nil
	}
	return out.Squash, nil
}
