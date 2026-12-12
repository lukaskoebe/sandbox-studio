package studiorepo

import (
	"context"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Landing says how a change came to main, for what Studio applies when it lands: who made it,
// from which computer, through which approval. Its presence in a context also says Studio is
// applying a landed change, so the writes it makes aren't committed back to the files.
type Landing struct {
	// By is who changed the files: ByTeammate (its push, or its proposal the user approved),
	// ByUser (an edit in Studio) or ByStudio.
	By string
	// SandboxID is the computer a push or a proposal came from.
	SandboxID string
	// Approval is the approval of a merged proposal.
	Approval string
	// Proposed are the gated files the merged proposal changed: a task whose schedule file is
	// one of them runs on the proposal's computer, as the teammate's.
	Proposed []string
	// From is main before the change, for a teammate Studio has applied nothing of yet: only
	// the files that changed since are applied, so that what Studio changed in the rows itself
	// (a task a run started) stays. Otherwise Studio applies what changed since the commit it
	// last applied (store.SettingsApplied). Zero for neither: all of them.
	From plumbing.Hash
}

// Who made a change.
const (
	ByTeammate = "teammate"
	ByUser     = "user"
	ByStudio   = "studio"
)

type landingKey struct{}

// WithLanding marks ctx as Studio applying a change that landed on main, made as l says.
func WithLanding(ctx context.Context, l Landing) context.Context {
	return context.WithValue(ctx, landingKey{}, l)
}

// LandingOf is ctx's landing, if Studio is applying one.
func LandingOf(ctx context.Context) (Landing, bool) {
	l, ok := ctx.Value(landingKey{}).(Landing)
	return l, ok
}

// ProposalRequest is a proposal Studio makes for a teammate on its repository, as the wrappers
// of `studio soul propose`, `studio task schedule` and `studio suggest` do: a commit by the
// teammate on top of main, on a branch propose/<Name>, raised as a proposal.
type ProposalRequest struct {
	// Name names the branch, propose/<Name>; a branch of that name already there gets a
	// number, since no branch is ever moved back.
	Name string
	// Title and Reason are the commit's message: what it changes, and why.
	Title, Reason string
	// Chat is the chat that asked, for the commit's Chat: trailer.
	Chat string
	// Edit makes the change from main's files, which read reads: the new contents by path, nil
	// removing a file.
	Edit func(read func(path string) ([]byte, bool)) (map[string][]byte, error)
}

// ProposalResult is the proposal a request made.
type ProposalResult struct {
	Approval string `json:"approval"`
	Branch   string `json:"branch"`
	Commit   string `json:"commit"`
	// Files are the files it changes.
	Files []string `json:"files"`
}

// Proposer makes proposals on teammates' repositories (gitreview.Service.Propose).
type Proposer interface {
	Propose(ctx context.Context, sb store.Sandbox, req ProposalRequest) (ProposalResult, error)
}

// SettingsInRepository reports whether tm's settings live in its Studio repository: its gated
// files are the truth, and the wrappers propose them.
func SettingsInRepository(tm store.Teammate) bool {
	return tm.StudioRepo && tm.SettingsStorage == store.SettingsInRepository
}

// Answer is the user's answer to a card, which commits what it settles to the teammate's
// repository (phase 4): a lasting network rule into network/rules.yaml, an older soul or
// schedule card, a proposal's merge. The commit names the approval in an Approval: trailer, and
// whoever commits sets Commit, for the activity log.
type Answer struct {
	// Approval is the card's ID.
	Approval string
	// Title is the commit's title: what the answer did, such as "Allow api.example.com:443".
	// Empty: what the edit changed.
	Title string
	// Commit is set to the commit the answer made, if it made one.
	Commit string
}

type answerKey struct{}

// WithAnswer marks ctx as the user answering a card: an edit it makes commits as a.
func WithAnswer(ctx context.Context, a *Answer) context.Context {
	return context.WithValue(ctx, answerKey{}, a)
}

// AnswerOf is ctx's answer, if the user is answering a card.
func AnswerOf(ctx context.Context) *Answer {
	a, _ := ctx.Value(answerKey{}).(*Answer)
	return a
}
