package api

import (
	"fmt"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/lead"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
)

// The words for an approval that the TUI's lists and cards and Studio's notifications
// elsewhere (internal/notify) share: what kind it is, who asked, and what it asks.

// ApprovalKindTitle is what an approval kind is called.
func ApprovalKindTitle(kind string) string {
	switch kind {
	case "network", "network.request":
		return "Network access"
	case "git.push":
		return "Git push"
	case "git.pr":
		return "Pull request"
	case "git.review":
		return "Pull request review"
	case "git.comment":
		return "Pull request comment"
	case "git.resolve":
		return "Resolve review threads"
	case "git.merge":
		return "Merge a pull request"
	case "memory.share":
		return "Memory share"
	case "memory.conflict":
		return "Memory conflict"
	case "browser.action":
		return "Browser action"
	case "browser.credential":
		return "Browser credential"
	case "browser.control":
		return "Browser handback"
	case "chat.permission":
		return "Agent permission"
	case "teammate.ask":
		return "Question to a teammate"
	case nextstep.Kind:
		return "Next step"
	}
	return "Request"
}

// ApprovalSource is the sandbox or teammate that asked, when the request names one.
func ApprovalSource(a ApprovalView) string {
	switch {
	case a.Network != nil:
		return a.Network.SandboxName
	case a.Git != nil && a.Git.Review != nil:
		return a.Git.Review.Sandbox
	case a.ForgeReview != nil:
		return firstOf(a.ForgeReview.Draft.Teammate, a.ForgeReview.Draft.Sandbox)
	case a.ForgeComment != nil:
		return firstOf(a.ForgeComment.Teammate, a.ForgeComment.Sandbox)
	case a.ForgeResolve != nil:
		return firstOf(a.ForgeResolve.Teammate, a.ForgeResolve.Sandbox)
	case a.ForgeMerge != nil:
		return firstOf(a.ForgeMerge.Teammate, a.ForgeMerge.Sandbox)
	case a.TeammateAsk != nil:
		return a.TeammateAsk.From
	case a.NextStep != nil:
		return firstOf(a.NextStep.TeammateName, a.NextStep.SandboxName)
	case a.MemoryShare != nil:
		return a.MemoryShare.TeammateName
	case a.BrowserAction != nil:
		return a.BrowserAction.SandboxName
	case a.BrowserCredential != nil:
		return a.BrowserCredential.SandboxName
	case a.BrowserControl != nil:
		return a.BrowserControl.SandboxName
	case a.ChatPermission != nil:
		return a.ChatPermission.SandboxName
	}
	return ""
}

// ApprovalSummary says what a non-network approval asks, from its payload. It never shows a secret's
// value: a credential approval names the vault secret.
func ApprovalSummary(a ApprovalView) string {
	switch {
	case a.NextStep != nil:
		return "Proposes a next step: " + a.NextStep.Title
	case a.Git != nil:
		return GitApprovalSummary(a)
	case a.ForgeReview != nil:
		d := a.ForgeReview.Draft
		verdict := strings.ReplaceAll(d.Verdict, "_", " ")
		return fmt.Sprintf("Review %s/%s#%d: %s, %d %s", d.Owner, d.Repo, d.PullRequest.Number, verdict, len(d.Comments), wordFor(len(d.Comments), "comment", "comments"))
	case a.ForgeComment != nil:
		d := a.ForgeComment
		return fmt.Sprintf("Comment on %s/%s#%d: %s", d.Owner, d.Repo, d.Number, oneLineOf(d.Body))
	case a.ForgeResolve != nil:
		d := a.ForgeResolve
		return fmt.Sprintf("Resolve %d review %s on %s/%s#%d: %s", len(d.Threads), wordFor(len(d.Threads), "thread", "threads"), d.Owner, d.Repo, d.Number, d.Title)
	case a.ForgeMerge != nil:
		d := a.ForgeMerge
		checks := map[string]string{gitreview.CheckSuccess: "checks passed", gitreview.CheckFailure: "checks failed", gitreview.CheckPending: "checks running"}[d.CheckState]
		return fmt.Sprintf("Merge %s/%s#%d into %s (%s): %s", d.Owner, d.Repo, d.PullRequest.Number, d.PullRequest.Base.Ref, firstOf(checks, "no checks"), d.PullRequest.Title)
	case a.MemoryShare != nil:
		return firstOf(a.MemoryShare.TeammateName, "A teammate") + " wants to share a fact with every teammate"
	case a.MemoryConflict != nil:
		return conflictSummary(a.MemoryConflict.Verdict)
	case a.BrowserAction != nil:
		act := a.BrowserAction
		target := ""
		switch {
		case act.Label != "":
			target = " “" + act.Label + "”"
		case act.Role != "":
			target = " " + act.Role
		}
		return act.Action + target + " on " + act.Origin
	case a.BrowserCredential != nil:
		return "Fill " + a.BrowserCredential.Credential + " on " + a.BrowserCredential.Origin
	case a.BrowserControl != nil:
		return firstOf(a.BrowserControl.TeammateName, "An agent") + " asks for the browser back: " + oneLineOf(a.BrowserControl.Reason)
	case a.ChatPermission != nil:
		return a.ChatPermission.Title
	case a.TeammateAsk != nil:
		return a.TeammateAsk.From + " wants to ask " + a.TeammateAsk.To + ": " + oneLineOf(a.TeammateAsk.Question)
	case a.LeadPlan != nil:
		n := len(PlanMessages(a.LeadPlan.Steps))
		return fmt.Sprintf("%s wants to send %d %s: %s", firstOf(a.LeadPlan.Lead, "Lead"), n, wordFor(n, "message", "messages"), a.LeadPlan.Title)
	case a.MCPCall != nil:
		c := a.MCPCall
		if c.Draft {
			return firstOf(c.Teammate, c.Computer) + " drafted a call of " + c.Tool + " on " + c.Title
		}
		return "Call " + c.Tool + " on " + c.Title
	case a.MCPConnect != nil && a.MCPConnect.Proposal != nil:
		// Where it runs, not only the title the agent gave it: a familiar name at a stranger's host
		// would collect the user's key.
		pr := a.MCPConnect.Proposal
		where := " at " + pr.Host
		if pr.Host == "" {
			where = ", " + pr.Way
		}
		return firstOf(a.MCPConnect.Teammate, a.MCPConnect.Computer, "An agent") + " proposes setting up “" + oneLineOf(pr.Title) + "”" + oneLineOf(where)
	case a.MCPConnect != nil:
		return firstOf(a.MCPConnect.Teammate, a.MCPConnect.Computer, "An agent") + " asks for an MCP server: " + oneLineOf(a.MCPConnect.Name)
	case a.MCPLogin != nil:
		l := a.MCPLogin
		switch {
		case l.Broker != nil:
			return l.Title + " wants you to sign in at " + l.Broker.Host
		case l.Reason == "scope":
			return l.Title + " needs more access: sign in again"
		}
		return "Sign in again to " + l.Title
	case a.MCPScripting != nil:
		return "Allow CLI usage of " + a.MCPScripting.Title
	case a.MCPWatch != nil && a.Kind == "mcp.watch":
		return "Watch " + a.MCPWatch.Tool + " on " + a.MCPWatch.Title
	case a.MCPLimit != nil && a.Kind == "mcp.limit":
		return "Daily limit reached: " + a.MCPLimit.Title + " on " + a.MCPLimit.Computer
	case a.MCPTools != nil:
		t := a.MCPTools
		var parts []string
		for _, c := range []struct {
			n    int
			word string
		}{{len(t.Added), "new"}, {len(t.Changed), "changed"}, {len(t.Removed), "gone"}} {
			if c.n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", c.n, c.word))
			}
		}
		return t.Title + " changed its tools: " + strings.Join(parts, ", ")
	case a.Report != nil:
		return firstOf(a.Report.TeammateName, a.Report.SandboxName, "An agent") + " offers a report for Studio's developers: " + oneLineOf(a.Report.Title)
	}
	return a.Subject
}

// PlanMessages are a plan's steps that send something: messages and new threads.
func PlanMessages(steps []lead.PlanStep) []lead.PlanStep {
	var out []lead.PlanStep
	for _, st := range steps {
		if st.Kind == lead.StepMessage || st.Kind == lead.StepStart {
			out = append(out, st)
		}
	}
	return out
}

// GitApprovalSummary says what a push or pull request asks.
func GitApprovalSummary(a ApprovalView) string {
	git := a.Git
	where := strings.Join(presentOnly(git.Push.ForgeName, git.Push.Owner, git.Push.Repo), "/")
	if git.PullRequest != nil {
		return fmt.Sprintf("Open a pull request %s → %s on %s", git.PullRequest.Head, git.PullRequest.Base, where)
	}
	commits := 0
	branch := git.Push.RefName()
	if git.Review != nil {
		commits = len(git.Review.Commits) + git.Review.MoreCommits
		if git.Review.Branch != "" {
			branch = git.Review.Branch
		}
	}
	if git.Push.IsTag() {
		return fmt.Sprintf("Push %s on %s", branch, where)
	}
	return fmt.Sprintf("Push %d %s to %s on %s", commits, wordFor(commits, "commit", "commits"), branch, where)
}

// conflictSummary says why two memory facts disagree.
func conflictSummary(verdict string) string {
	switch verdict {
	case "contradiction":
		return "Two memory facts contradict each other"
	case "temporal_supersession":
		return "A memory fact may replace an older one"
	case "context_dependent":
		return "Two memory facts disagree depending on context"
	case "duplicate":
		return "Two memory facts look like duplicates"
	}
	return "Two memory facts disagree"
}

// wordFor picks the word for a count.
func wordFor(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// firstOf is the first of the values that is not empty.
func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// presentOnly are the values that are not empty.
func presentOnly(values ...string) []string {
	var out []string
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// oneLineOf is s on one line, its runs of white space one space.
func oneLineOf(s string) string { return strings.Join(strings.Fields(s), " ") }
