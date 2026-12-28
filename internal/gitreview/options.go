package gitreview

// The options of the git kinds' decisions (integrations.ApprovalKind.Options): what the user
// chose or edited on the card, beyond allow and deny. The tags are the API's, and bound what a
// decision may carry.

// PushOptions are a git.push decision's own.
type PushOptions struct {
	// PullRequest, for a push the review offers a pull request with, says whether to open it
	// along with the push. Nil leaves it to a git.pr approval.
	PullRequest *PullRequestChoice `json:"pullRequest,omitempty" doc:"When the review offers a pull request: whether to open it now. Omitted, the pull request waits for a git.pr approval"`
	// Force approves a push that rewrites its branch, which allow alone doesn't.
	Force bool `json:"force,omitempty" doc:"Approve a push whose review is forced, which rewrites the branch and drops commits. allow without it is refused for such a push"`
	// UpdateCheckedOut, for a push to the branch a local working copy has checked out, says
	// whether to update its files too, which git otherwise refuses. Nil does.
	UpdateCheckedOut *bool `json:"updateCheckedOut,omitempty" doc:"When the review says checkedOut: update the working copy's files along with the branch, as git's receive.denyCurrentBranch=updateInstead does. Omitted, it does; false pushes as git would, which refuses"`
}

// PROptions are a git.pr decision's own.
type PROptions struct {
	PullRequest *PullRequestChoice `json:"pullRequest,omitempty" doc:"The pull request's title and whether it names who pushed it"`
}

// PullRequestChoice is whether a push opens its pull request, and under what title.
type PullRequestChoice struct {
	Open  bool   `json:"open" doc:"Open the review's pull request along with the push; false pushes without one. A git.pr approval ignores it"`
	Title string `json:"title,omitempty" maxLength:"200" doc:"The pull request's title; empty keeps the proposed one"`
	// Body and Base are the proposal as the user saw it, which the agent may have changed since.
	Body *string `json:"body,omitempty" maxLength:"65536" doc:"The pull request's description, as shown or edited; omitted keeps the proposed one"`
	Base string  `json:"base,omitempty" maxLength:"255" doc:"For a push: the branch the shown pull request merges into. The decision is refused if the agent proposed another since"`
	// Attribution ends the description with the line naming the teammate and sandbox the
	// push came from.
	Attribution bool `json:"attribution,omitempty" doc:"End the pull request's description with its attribution line, which names the teammate and sandbox the push came from"`
}

// ReviewOptions are a git.review decision's own.
type ReviewOptions struct {
	// Review is the review as the user edited it. Nil posts the draft as it is.
	Review *ReviewEdit `json:"review,omitempty" doc:"The review as edited, which Studio posts. Omitted posts the draft as it is"`
}

// ReviewEdit is a pull request review as the user posts it.
type ReviewEdit struct {
	Verdict  string              `json:"verdict" enum:"comment,approve,request_changes"`
	Summary  string              `json:"summary" maxLength:"20000"`
	Comments []ReviewEditComment `json:"comments" maxItems:"50"`
	// Attribution ends the review with "Review by <teammate> (agent)".
	Attribution bool `json:"attribution,omitempty" doc:"End the review with \"Review by <teammate> (agent)\""`
}

// ReviewEditComment is a comment on one line of the pull request's diff.
type ReviewEditComment struct {
	Path string `json:"path" maxLength:"500"`
	Line int    `json:"line" minimum:"1"`
	Side string `json:"side,omitempty" enum:"new,old" doc:"new (default): an added or kept line, numbered in the new file; old: a removed line"`
	Body string `json:"body" maxLength:"5000"`
}

// CommentOptions are a git.comment decision's own.
type CommentOptions struct {
	// Comment is the comment as the user edited it. Nil posts it as it is.
	Comment *CommentEdit `json:"comment,omitempty" doc:"The comment as edited, which Studio posts. Omitted posts it as it is"`
}

// CommentEdit is a comment on a pull request's conversation as the user posts it.
type CommentEdit struct {
	Body string `json:"body" minLength:"1" maxLength:"20000"`
	// Attribution ends the comment with "Comment by <teammate> (agent)".
	Attribution bool `json:"attribution,omitempty" doc:"End the comment with a line saying the teammate wrote it"`
}
