package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A pull request the agent proposes while its push still waits for review goes on the push's own
// card: the user decides on both at once (docs/git-review.md#pushing).

// proposeHint asks the agent for the pull request of a push it just made. Only a branch new to
// the forge has one to propose with it: not the default branch, nor one with an open pull request,
// nor on a forge without them, for all of which the review offers none. A branch pushed before
// without a pull request was the user's choice.
func proposeHint(rv PushReview) string {
	if rv.PullRequest == nil || rv.PullRequestWritten || rv.Old != "" {
		return ""
	}
	return fmt.Sprintf("Sandbox Studio: propose its pull request now, and the user decides on both together: "+
		"studio pr create --branch %s --title \"<title>\" --body-file - (skip it if the user wants none).", rv.Branch)
}

// allowedHint asks for the pull request of a push that went to the forge without asking.
func allowedHint(rv PushReview, p store.GitPush) string {
	if proposeHint(rv) == "" || p.PRApprovalID != "" || p.PRResult != "" {
		return ""
	}
	return fmt.Sprintf("Sandbox Studio: propose its pull request now: studio pr create --branch %s --title \"<title>\" --body-file - (skip it if the user wants none).", rv.Branch)
}

// proposeWithPush puts the agent's pull request on the card of its push p, which still waits.
func (s *Service) proposeWithPush(ctx context.Context, sb store.Sandbox, p store.GitPush, want PullRequest) (map[string]any, error) {
	branch := want.Head
	a, err := s.Store.Approval(ctx, p.EnvironmentID, p.ApprovalID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	busy := integrations.ToolError("your push of %s is being decided right now; ask again in a moment", branch)
	if err != nil || a.Status != store.StatusPending {
		return nil, busy
	}
	rv, err := s.pushReview(ctx, p, a)
	if err != nil {
		return nil, err
	}
	if rv.OpenPullRequest != "" {
		return map[string]any{"status": "opened", "url": rv.OpenPullRequest}, nil
	}
	if rv.PullRequest == nil {
		if p.DefaultBranch == branch {
			return nil, integrations.ToolError("%s is the branch to merge into; push your changes to another branch", branch)
		}
		f, err := s.Store.Forge(ctx, p.EnvironmentID, p.ForgeID)
		if err != nil {
			return nil, integrations.ToolError("the forge %s was removed from Sandbox Studio", p.ForgeName)
		}
		if _, ok := apiForge(f); !ok {
			return nil, integrations.ToolError("%s", noAPI(f))
		}
		if want.Base == "" {
			return nil, integrations.ToolError("the forge did not say which branch is the default; give base")
		}
	} else if want.Base == "" {
		want.Base = rv.PullRequest.Base
	}
	if want.Base == branch {
		return nil, integrations.ToolError("%s is the branch to merge into; push your changes to another branch", branch)
	}
	want.Attribution = pushedBy(p.TeammateName, sb.Name)
	waiting := map[string]any{"status": "awaiting approval", "approval": a.ID, "with": "the push, on one card"}
	if rv.PullRequestWritten && *rv.PullRequest == want {
		return waiting, nil
	}
	rv.PullRequest, rv.PullRequestWritten = &want, true
	payload, err := json.Marshal(rv)
	if err != nil {
		return nil, err
	}
	if err := s.Store.SetPendingApprovalPayload(ctx, a.EnvironmentID, a.ID, payload); errors.Is(err, store.ErrNotFound) {
		return nil, busy
	} else if err != nil {
		return nil, err
	}
	s.publish(a.EnvironmentID, a.ID)
	return waiting, nil
}

// carryWritten keeps the pull request the agent wrote for a push that rv's replaces.
func (s *Service) carryWritten(ctx context.Context, rv *PushReview, replaced store.GitPush) {
	if rv.PullRequest == nil || rv.PullRequestWritten {
		return
	}
	a, err := s.Store.Approval(ctx, replaced.EnvironmentID, replaced.ApprovalID)
	if err != nil {
		return
	}
	var old PushReview
	if json.Unmarshal(a.Payload, &old) == nil && old.PullRequestWritten && old.PullRequest != nil {
		rv.PullRequest, rv.PullRequestWritten = old.PullRequest, true
	}
}

// writtenWaits is the pull request the agent wrote on its push's card while that has no result:
// the push waits, or its pull request is being opened. It is nil for any other push.
func (s *Service) writtenWaits(ctx context.Context, p store.GitPush) map[string]any {
	if p.PRApprovalID != "" || p.PRResult != "" || p.State != store.PushPending && p.State != store.PushPushed {
		return nil
	}
	a, err := s.Store.Approval(ctx, p.EnvironmentID, p.ApprovalID)
	if err != nil || a.Status != store.StatusPending && time.Since(a.UpdatedAt) > 5*time.Minute+openFor {
		return nil
	}
	var rv PushReview
	if json.Unmarshal(a.Payload, &rv) != nil || !rv.PullRequestWritten {
		return nil
	}
	return map[string]any{"status": "awaiting approval", "approval": a.ID}
}

// chosen is the pull request as the decision has it: with the title and description the user saw
// or edited.
func (pr PullRequest) chosen(c *PullRequestChoice) PullRequest {
	if t := strings.TrimSpace(c.Title); t != "" {
		pr.Title = truncate(t, 200)
	}
	if c.Body != nil {
		pr.Body = strings.TrimSpace(*c.Body)
	}
	return pr
}

// notWithIt is the result of a pull request the agent wrote for a push the user approved without
// it.
const notWithIt = "not opened: the push was approved without it"
