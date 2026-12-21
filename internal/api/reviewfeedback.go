package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// FeedbackOut says how review feedback went to the agent.
type FeedbackOut struct {
	Queued bool   `json:"queued" doc:"The chat was busy: the feedback goes out when its running turn ends"`
	Chat   string `json:"chat,omitempty" doc:"The chat started for it, when sent to a new chat"`
	Left   bool   `json:"left,omitempty" doc:"The comments were left on the waiting push for its agent to read"`
	Text   string `json:"text,omitempty" doc:"With preview: the message, which was not sent"`
}

func (s *Server) registerReviewFeedback(api huma.API) {
	type feedbackIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Approval ID of a git push, pull request or review"`
		Body struct {
			Note     string `json:"note,omitempty" maxLength:"8000" doc:"The reviewer's comments, line comments included"`
			Chat     string `json:"chat,omitempty" doc:"A chat of the approval's sandbox to send the feedback to"`
			Terminal string `json:"terminal,omitempty" pattern:"^[A-Za-z0-9_-]{1,64}$" doc:"Or an agent's terminal in that sandbox: a tmux session where claude, codex or opencode runs"`
			NewChat  bool   `json:"newChat,omitempty" doc:"Or a new chat in that sandbox, with the feedback as its first prompt"`
			Preview  bool   `json:"preview,omitempty" doc:"Return the message as text instead of sending it or leaving the note, so the user can edit it and send it with feedbackFor"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "sendReviewFeedback", Method: http.MethodPost, Path: "/api/environments/{env}/approvals/{id}/feedback", Tags: []string{"git"},
		Summary: "Send review feedback to the agent",
		Description: "Tells an agent in the approval's sandbox how its push or pull request was reviewed, or what became of its review of a pull request, with the note: as a prompt in one of " +
			"its chats (after the running turn, if one runs), as the first prompt of a new chat, or pasted into an agent's terminal and " +
			"submitted. A plain shell takes no " +
			"feedback, since the text would run as commands. Once sent, the push's next fetch and next prompt don't repeat it. " +
			"With neither, the note is left on a push that still waits, for any agent in the sandbox to read: git_push_status and " +
			"approval_status show it, and the sandbox's next chat prompt carries it; an empty note takes it back. " +
			"With preview, nothing is sent or left: text is the message, for a prompt the user sends with feedbackFor.",
	}, func(ctx context.Context, in *feedbackIn) (*struct{ Body FeedbackOut }, error) {
		n := btoi(in.Body.Chat != "") + btoi(in.Body.Terminal != "") + btoi(in.Body.NewChat)
		if n > 1 {
			return nil, huma.Error422UnprocessableEntity("name a chat or a terminal, or ask for a new chat")
		}
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("git review is not available")
		}
		if n == 0 && !in.Body.Preview {
			if err := s.Git.LeaveNote(ctx, in.Env, in.ID, in.Body.Note); err != nil {
				return nil, apiError(err)
			}
			return &struct{ Body FeedbackOut }{FeedbackOut{Left: true}}, nil
		}
		approval, err := s.Store.Approval(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		var text string
		var sent func()
		if approval.Kind == gitreview.KindReview {
			text, sent, err = s.Git.ReviewFeedback(ctx, in.Env, in.ID, in.Body.Note)
		} else {
			var push store.GitPush
			push, text, err = s.Git.Feedback(ctx, in.Env, in.ID, in.Body.Note)
			sent = func() { s.Git.FeedbackSent(context.WithoutCancel(ctx), push) }
		}
		if err != nil {
			return nil, apiError(err)
		}
		if in.Body.Preview {
			return &struct{ Body FeedbackOut }{FeedbackOut{Text: text}}, nil
		}
		delivered := sent
		sent = func() {
			delivered()
			s.Decisions.Told(ctx, in.ID)
		}

		from, err := s.reviewOf(ctx, approval)
		if err != nil {
			return nil, apiError(err)
		}
		if in.Body.Terminal != "" {
			if err := s.Sandboxes.SendToAgent(ctx, in.Env, approval.SandboxID, in.Body.Terminal, text); err != nil {
				return nil, apiError(err)
			}
			sent()
			return &struct{ Body FeedbackOut }{}, nil
		}
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		if in.Body.NewChat {
			sb, err := s.sessionSandbox(ctx, in.Env, approval.SandboxID)
			if err != nil {
				return nil, err
			}
			launch, err := s.chatLaunch(ctx, sb)
			if err != nil {
				return nil, err
			}
			c, err := chats.Create(ctx, sb, launch.Harness.Name())
			if err != nil {
				return nil, apiError(err)
			}
			if _, err := chats.Send(context.WithoutCancel(ctx), in.Env, c.ID, launch, chat.Prompt{Text: text, Review: from}); err != nil {
				_ = chats.Delete(context.WithoutCancel(ctx), in.Env, c.ID)
				return nil, apiError(err)
			}
			sent()
			return &struct{ Body FeedbackOut }{FeedbackOut{Chat: c.ID}}, nil
		}
		c, err := s.Store.Chat(ctx, in.Env, in.Body.Chat)
		if err != nil {
			return nil, apiError(err)
		}
		if c.SandboxID != approval.SandboxID {
			return nil, huma.Error422UnprocessableEntity("the chat is in another sandbox than the push")
		}
		launch, err := s.chatLaunchFor(ctx, in.Env, c.ID)
		if err != nil {
			return nil, err
		}
		queued, err := chats.Queue(context.WithoutCancel(ctx), in.Env, c.ID, launch, chat.Prompt{Text: text, Review: from}, sent)
		return &struct{ Body FeedbackOut }{FeedbackOut{Queued: queued}}, apiError(err)
	})
}

func (s *Server) registerReviewHead(api huma.API) {
	type headIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Approval ID of a git.review"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getReviewHead", Method: http.MethodGet, Path: "/api/environments/{env}/approvals/{id}/review-head", Tags: []string{"git"},
		Summary:     "Where a reviewed pull request is now",
		Description: "Asks the forge for the pull request's head, and counts the commits pushed to it since the teammate drafted the review.",
	}, func(ctx context.Context, in *headIn) (*struct{ Body gitreview.ReviewHead }, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("git review is not available")
		}
		h, err := s.Git.ReviewHead(ctx, in.Env, in.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, huma.Error502BadGateway(err.Error())
		}
		return &struct{ Body gitreview.ReviewHead }{h}, apiError(err)
	})
}

// reviewOf is what a message about the user's review of a says it is of and came to.
func (s *Server) reviewOf(ctx context.Context, a store.Approval) (*chat.FromReview, error) {
	r := &chat.FromReview{ID: a.ID, Kind: "push", Outcome: "waiting"}
	switch a.Status {
	case store.StatusDenied, store.StatusDismissed:
		r.Outcome = "rejected"
	case store.StatusApproved:
		r.Outcome = "approved"
	}
	if a.Kind == gitreview.KindReview {
		g, err := s.Store.GitReviewByApproval(ctx, a.EnvironmentID, a.ID)
		if err != nil {
			return nil, err
		}
		r.Kind, r.Subject = "review", fmt.Sprintf("%s/%s#%d", g.Owner, g.Repo, g.Number)
		switch g.State {
		case store.ReviewFailed:
			r.Outcome = "failed"
		case store.ReviewSuperseded:
			r.Outcome = "replaced"
		}
		return r, nil
	}
	p, err := s.Store.GitPushByApproval(ctx, a.EnvironmentID, a.ID)
	if err != nil {
		return nil, err
	}
	r.Subject = strings.TrimPrefix(p.Ref, "refs/heads/")
	if a.Kind == gitreview.KindPR {
		r.Kind = "pull_request"
		if r.Outcome == "approved" && p.PRURL == "" && p.PRResult != "" {
			r.Outcome = "failed"
		}
		return r, nil
	}
	switch p.State {
	case store.PushFailed:
		r.Outcome = "failed"
	case store.PushSuperseded:
		r.Outcome = "replaced"
	}
	return r, nil
}

// feedbackTold is what a prompt to chatID says of the push, pull request or review of
// approvalID it tells the agent about (PromptRequest.FeedbackFor), and what records that it
// did, to call once the prompt went; nil without one. 422 when the approval is of another
// sandbox than the chat.
func (s *Server) feedbackTold(ctx context.Context, env, chatID, approvalID string) (*chat.FromReview, func(), error) {
	if approvalID == "" {
		return nil, nil, nil
	}
	if s.Git == nil {
		return nil, nil, huma.Error503ServiceUnavailable("git review is not available")
	}
	c, err := s.Store.Chat(ctx, env, chatID)
	if err != nil {
		return nil, nil, apiError(err)
	}
	sandbox, done, err := s.Git.FeedbackTold(ctx, env, approvalID)
	if err != nil {
		return nil, nil, apiError(err)
	}
	if sandbox != c.SandboxID {
		return nil, nil, huma.Error422UnprocessableEntity("the chat is in another sandbox than the push")
	}
	a, err := s.Store.Approval(ctx, env, approvalID)
	if err != nil {
		return nil, nil, apiError(err)
	}
	from, err := s.reviewOf(ctx, a)
	return from, done, apiError(err)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Server) registerCommitDiff(api huma.API) {
	type commitIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Approval ID of a git push"`
		SHA string `path:"sha" pattern:"^[0-9a-f]{40}$" doc:"A commit the push's review lists"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getPushCommit", Method: http.MethodGet, Path: "/api/environments/{env}/approvals/{id}/commits/{sha}", Tags: []string{"git"},
		Summary:     "One commit of a push and its diff",
		Description: "The changes of one commit the push's review lists, from its first parent. 404 when the review doesn't list it or Studio no longer keeps it.",
	}, func(ctx context.Context, in *commitIn) (*struct{ Body gitreview.CommitDiff }, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("git review is not available")
		}
		d, err := s.Git.CommitDiff(ctx, in.Env, in.ID, in.SHA)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body gitreview.CommitDiff }{d}, nil
	})
}

func (s *Server) registerPushAgain(api huma.API) {
	type againIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Approval ID of a git push"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "pushAgain", Method: http.MethodPost, Path: "/api/environments/{env}/approvals/{id}/push-again", Tags: []string{"git"},
		Summary: "Push an approved push that failed again",
		Description: "Retries the upstream push of an approved push that failed, for example after its forge's token was given write access. " +
			"The push's state and result say how it went; a failure records the new reason. 409 when the push didn't fail.",
	}, func(ctx context.Context, in *againIn) (*struct{ Body ApprovalView }, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("git review is not available")
		}
		if _, err := s.Git.PushAgain(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		a, err := s.Store.Approval(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body ApprovalView }{s.approvalView(ctx, a)}, nil
	})
}

func (s *Server) registerOpenPullRequest(api huma.API) {
	type openIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Approval ID of a git push"`
		Body *struct {
			Title       string `json:"title,omitempty" maxLength:"200" doc:"The pull request's title; empty keeps the proposed one"`
			Attribution bool   `json:"attribution,omitempty" doc:"End the pull request's description with its attribution line, which names the teammate and sandbox the push came from"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "openPullRequest", Method: http.MethodPost, Path: "/api/environments/{env}/approvals/{id}/pull-request", Tags: []string{"git"},
		Summary: "Open a pushed branch's pull request",
		Description: "Opens the pull request of a push approved without one, or whose pull request failed to open or was not approved. " +
			"409 when the push isn't pushed, went to the default branch, or its pull request is open or waiting for approval; " +
			"502 when the forge refuses it. If one turns out to be open from the branch already, the push records that it updates it.",
	}, func(ctx context.Context, in *openIn) (*struct{ Body ApprovalView }, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("git review is not available")
		}
		title, attribute := "", false
		if in.Body != nil {
			title, attribute = in.Body.Title, in.Body.Attribution
		}
		if _, err := s.Git.OpenPullRequest(ctx, in.Env, in.ID, title, attribute); err != nil {
			if errors.Is(err, gitreview.ErrForge) {
				return nil, huma.Error502BadGateway(err.Error())
			}
			return nil, apiError(err)
		}
		a, err := s.Store.Approval(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body ApprovalView }{s.approvalView(ctx, a)}, nil
	})
}

func (s *Server) registerPushPullRequest(api huma.API) {
	type prIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Approval ID of a git push or its pull request"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getPushPullRequest", Method: http.MethodGet, Path: "/api/environments/{env}/approvals/{id}/pull-request", Tags: []string{"git"},
		Summary: "What became of a push's pull request",
		Description: "Asks the push's forge for the pull request Studio opened for it, or else the one from the pushed branch: its state, " +
			"the sum of its CI checks and how many comments it has. Answers are kept for a minute. found is false, with a note, when " +
			"there is none to read, such as for a push to the default branch or a forge without an API.",
	}, func(ctx context.Context, in *prIn) (*struct{ Body gitreview.PushPR }, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("git review is not available")
		}
		pr, err := s.Git.PushPullRequest(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body gitreview.PushPR }{pr}, nil
	})
}
