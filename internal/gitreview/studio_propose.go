package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Proposals as pull requests (docs/design/studio-repository.md#proposals): for a teammate whose
// settings live in its Studio repository, a branch propose/<name> that changes gated files is a
// proposal. A push of one raises a studio.proposal card, or replaces the one it had; Approve
// merges the branch into main as the user, with an Approval: trailer, after the checks ran on
// the merged tree; Studio then applies main's files. Decline closes the card and leaves the
// branch as it is: no branch is ever moved back or deleted, and the history shows what was
// proposed. The wrappers (`studio soul propose`, `studio task schedule`, `studio suggest`) make
// such a branch themselves (Propose).

// KindProposal is a teammate's proposal: a branch propose/<name> of its Studio repository.
const KindProposal = "studio.proposal"

// ProposeBranch starts the branches that are proposals.
const ProposeBranch = "propose/"

// ProposalPayload is a proposal's card.
type ProposalPayload struct {
	// Key is the teammate and the branch: a newer push of the branch replaces the card.
	Key          string   `json:"key"`
	TeammateID   string   `json:"teammateId"`
	TeammateName string   `json:"teammateName"`
	SandboxName  string   `json:"sandboxName,omitempty"`
	ChatID       string   `json:"chatId,omitempty" doc:"The chat the proposal's commit names in its Chat: trailer"`
	Branch       string   `json:"branch" doc:"The branch, propose/<name>"`
	Head         string   `json:"head" doc:"The branch's commit the card shows"`
	Base         string   `json:"base" doc:"Main's commit when it was proposed"`
	Title        string   `json:"title" doc:"The first line of the commit's message"`
	Reason       string   `json:"reason,omitempty" doc:"The rest of the message: why"`
	Files        []string `json:"files" doc:"The gated files it changes"`
	Others       []string `json:"others,omitempty" doc:"Other files the branch changes, which the merge brings to main too"`
	// State is what became of it.
	State string `json:"state,omitempty" enum:"merged,declined,replaced" doc:"merged: approved and merged into main; declined: the user said no; replaced: a newer push of the branch took its place"`
	Merge string `json:"merge,omitempty" doc:"The merge commit on main, once merged"`
	Note  string `json:"note,omitempty" doc:"The user's note when they declined it"`
	// UserTasks are the files of Files that are the task.md of a task the user made, whose
	// title and brief the user approves (studiorepo.Facts.UserTasks).
	UserTasks []string `json:"userTasks,omitempty" doc:"The files among files that are the task.md of a task you made: approving it may also turn on the teammate's Always approve (option alwaysApproveTasks)"`
	// Decided is "always" for a change no one was asked about: the teammate's Always approve let
	// its push to main through, and the card, approved at once, records it in the activity.
	Decided string `json:"decided,omitempty" enum:"always" doc:"always: no one was asked; the teammate's Always approve let its change of your tasks land on main, and this card records it"`
}

// ProposalOptions are a proposal's decision's options.
type ProposalOptions struct {
	AlwaysApproveTasks bool `json:"alwaysApproveTasks,omitempty" doc:"studio.proposal: with allow, also turn on the teammate's Always approve, so that its later changes to the title and brief of your tasks land without asking; only for a proposal that changes a task you made"`
}

// ReadProposal reads a proposal's card.
func ReadProposal(a store.Approval) (*ProposalPayload, error) {
	var p ProposalPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// settingsInRepository reports whether tm's settings live in its repository: its gated files
// are proposals then.
func settingsInRepository(tm store.Teammate) bool { return studiorepo.SettingsInRepository(tm) }

// userTasks are the folders, tasks/<name>/, of the tasks the user made for tm, whose title
// and brief the teammate changes on main only through a proposal (studiorepo.Facts.UserTasks).
func (s *Service) userTasks(ctx context.Context, tm store.Teammate) (map[string]bool, error) {
	list, err := s.Store.TeammateTasks(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, t := range list {
		if t.CreatedBy == store.TaskByUser && t.RepoName != "" {
			out[t.RepoName] = true
		}
	}
	return out, nil
}

// facts are what the checks know of tm beyond its files, with userTasks.
func facts(tm store.Teammate, userTasks map[string]bool) studiorepo.Facts {
	return studiorepo.Facts{Models: offeredModels(tm), Now: time.Now(), UserTasks: userTasks, ApproveTasks: tm.AlwaysApproveTasks}
}

// offeredModels are the models tm offers, for the checks.
func offeredModels(tm store.Teammate) []string {
	out := slices.Clone(tm.Models)
	if tm.Model != "" {
		out = append(out, tm.Model)
	}
	return out
}

// proposalKind is the approval kind of proposals.
func (s *Service) proposalKind() integrations.ApprovalKind {
	return integrations.ApprovalKind{Kind: KindProposal, Decide: s.decideProposal, Proposed: s.proposedChange, Outcome: s.proposalOutcome,
		Options: ProposalOptions{}}
}

// branchFiles are the files branch head changes since it left main: gated ones, and others.
func branchFiles(repo *git.Repository, main, head plumbing.Hash, in studiorepo.Input) (gated, others []string, base plumbing.Hash, err error) {
	mc, err := repo.CommitObject(main)
	if err != nil {
		return nil, nil, base, err
	}
	hc, err := repo.CommitObject(head)
	if err != nil {
		return nil, nil, base, err
	}
	bases, err := mc.MergeBase(hc)
	if err != nil {
		return nil, nil, base, err
	}
	if len(bases) != 1 {
		return nil, nil, base, studiorepo.ErrNoMergeBase
	}
	base = bases[0].Hash
	bt, err := bases[0].Tree()
	if err != nil {
		return nil, nil, base, err
	}
	ht, err := hc.Tree()
	if err != nil {
		return nil, nil, base, err
	}
	changes, err := object.DiffTree(bt, ht)
	if err != nil {
		return nil, nil, base, err
	}
	for _, ch := range changes {
		p := ch.To.Name
		if p == "" {
			p = ch.From.Name
		}
		if studiorepo.Proposable(p, in) {
			gated = append(gated, p)
		} else {
			others = append(others, p)
		}
	}
	slices.Sort(gated)
	slices.Sort(others)
	return gated, others, base, nil
}

// messageParts splits a commit's message into its title, the rest without trailers, and its
// Chat: trailer.
func messageParts(msg string) (title, reason, chat string) {
	lines := strings.Split(strings.TrimRight(msg, "\n"), "\n")
	title = strings.TrimSpace(lines[0])
	var rest []string
	for _, l := range lines[1:] {
		if v, ok := strings.CutPrefix(l, "Chat: "); ok {
			chat = strings.TrimSpace(v)
			continue
		}
		rest = append(rest, l)
	}
	return title, strings.TrimSpace(strings.Join(rest, "\n")), chat
}

// raiseProposal makes the card of branch at head, a propose/ branch a push of t's teammate
// moved, and says what the push is told. The caller holds the repository's lock.
func (s *Service) raiseProposal(ctx context.Context, tm store.Teammate, sb store.Sandbox, repo *git.Repository, branch string, head plumbing.Hash) ([]string, string) {
	mainRef, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return []string{"Sandbox Studio: " + branch + " is kept, but Studio could not read main to make it a proposal."}, ""
	}
	in := studiorepo.Input{Settings: settingsInRepository(tm), EnvCopies: s.envRepoOn(ctx, tm.EnvironmentID)}
	users, err := s.userTasks(ctx, tm)
	if err != nil {
		s.Log.Warn("studio repository: read a teammate's tasks for a proposal", "teammate", tm.ID, "err", err)
		return []string{"Sandbox Studio: " + branch + " is kept, but Studio could not read your tasks to make it a proposal; push it again."}, ""
	}
	in.Facts.UserTasks = users
	gated, others, base, err := branchFiles(repo, mainRef.Hash(), head, in)
	if errors.Is(err, studiorepo.ErrNoMergeBase) {
		return []string{"Sandbox Studio: " + branch + " shares no commit with main, so it can't be proposed; start it from main."}, ""
	}
	if err != nil {
		s.Log.Warn("studio repository: read a proposal", "teammate", tm.ID, "branch", branch, "err", err)
		return []string{"Sandbox Studio: " + branch + " is kept, but Studio could not read it to make it a proposal."}, ""
	}
	if len(gated) == 0 {
		return []string{"Sandbox Studio: " + branch + " changes nothing that needs the user's approval (soul.md, teammate.yaml, " +
			"a schedule, a task.md of a task the user made, network/rules.yaml, apps/<name>/app.yaml, tools/mcp/); push other files to main."}, ""
	}
	if envFiles := envCopiesOf(gated); len(envFiles) > 0 && (len(envFiles) < len(gated) || len(others) > 0) {
		return []string{"Sandbox Studio: " + branch + " is kept, but it changes the environment's files (" + strings.Join(envFiles, ", ") +
			") with others: propose the environment's files on a branch of their own, from main."}, ""
	}
	hc, err := repo.CommitObject(head)
	if err != nil {
		return []string{"Sandbox Studio: " + branch + " is kept, but Studio could not read its commit."}, ""
	}
	title, reason, chat := messageParts(hc.Message)
	p := ProposalPayload{Key: tm.ID + ":" + branch, TeammateID: tm.ID, TeammateName: tm.Name, SandboxName: sb.Name, ChatID: chat,
		Branch: branch, Head: head.String(), Base: base.String(), Title: title, Reason: reason, Files: gated, Others: others}
	for _, f := range gated {
		if studiorepo.UserTaskFile(f, in) {
			p.UserTasks = append(p.UserTasks, f)
		}
	}
	raw, _ := json.Marshal(p)
	a, _, err := s.Store.RequestApprovalInstead(ctx, store.Approval{EnvironmentID: tm.EnvironmentID, SandboxID: sb.ID, Kind: KindProposal,
		// The branch is in the subject: a card of the same subject from the same computer is
		// taken for the same request, and two branches may carry one title.
		Subject: tm.Name + ": " + title + " (" + branch + ")", Payload: raw}, store.Instead{Field: "key", Value: p.Key, Keep: 10})
	if err != nil {
		s.Log.Warn("studio repository: raise a proposal", "teammate", tm.ID, "branch", branch, "err", err)
		return []string{"Sandbox Studio: " + branch + " is kept, but Studio could not show it to the user; push it again."}, ""
	}
	s.publish(tm.EnvironmentID, a.ID)
	return []string{
		fmt.Sprintf("Sandbox Studio: proposal waiting for the user: %s (%s).", title, strings.Join(gated, ", ")),
		"They see it in Studio. Push " + branch + " again to change it; once they approve, Studio merges it into main.",
	}, a.ID
}

// recordAlwaysApproved records the changes to the title and brief of the user's tasks that u, a
// push to main, brought while the teammate's Always approve was on: as a proposal's card,
// approved at once (Decided "always"), which shows what changed and which the activity log
// keeps, as it keeps the user's own answers. No one is asked.
func (s *Service) recordAlwaysApproved(ctx context.Context, tm store.Teammate, sb store.Sandbox, repo *git.Repository, u studioUpdate) {
	title, reason, chat := "", "", ""
	if c, err := repo.CommitObject(u.pushed); err == nil {
		title, reason, chat = messageParts(c.Message)
	}
	p := ProposalPayload{Key: tm.ID + ":" + studiorepo.Branch + ":" + u.new.String(), TeammateID: tm.ID, TeammateName: tm.Name, SandboxName: sb.Name,
		ChatID: chat, Branch: studiorepo.Branch, Head: u.new.String(), Base: u.old.String(), Title: title, Reason: reason, Files: u.approved,
		UserTasks: u.approved, State: "merged", Merge: u.new.String(), Decided: "always"}
	raw, _ := json.Marshal(p)
	a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: tm.EnvironmentID, SandboxID: sb.ID, Kind: KindProposal,
		Subject: tm.Name + ": " + title + " (main, " + u.new.String()[:10] + ")", Payload: raw})
	if err == nil {
		err = s.Store.DecideApprovalPayload(ctx, tm.EnvironmentID, a.ID, store.StatusApproved, raw)
	}
	if err != nil {
		s.Log.Warn("studio repository: record a change of the user's tasks that Always approve let through", "teammate", tm.ID, "files", u.approved, "err", err)
		return
	}
	s.Log.Info("studio repository: Always approve let a change of the user's tasks through", "teammate", tm.ID, "files", u.approved, "approval", a.ID)
	s.publish(tm.EnvironmentID, a.ID)
}

// Propose makes a proposal for the teammate of sb: req's change as a commit by the teammate on
// top of main, on a new branch propose/<name>, checked as a push of it would be, and its card.
func (s *Service) Propose(ctx context.Context, sb store.Sandbox, req studiorepo.ProposalRequest) (studiorepo.ProposalResult, error) {
	var out studiorepo.ProposalResult
	tm, ok := s.studioTeammate(ctx, sb)
	if !ok || !settingsInRepository(tm) {
		return out, fmt.Errorf("%w: the teammate's settings don't live in its Studio repository", ErrInvalid)
	}
	if req.Chat == "" {
		req.Chat = agentproto.CallerChat(ctx)
	}
	if n := len(s.pendingProposals(ctx, tm, "")); n >= MaxProposals {
		return out, fmt.Errorf("%w: %d of your proposals wait for the user, the most there may be: let them answer those first", ErrInvalid, n)
	}
	if _, err := s.EnsureStudioRepo(tm); err != nil {
		return out, err
	}
	dir := s.studioRepoPath(tm.EnvironmentID, tm.ID)
	unlock := s.lock(dir)
	defer unlock()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		return out, err
	}
	defer closeRepo(repo)
	mainRef, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return out, err
	}
	tip, err := repo.CommitObject(mainRef.Hash())
	if err != nil {
		return out, err
	}
	tree, err := tip.Tree()
	if err != nil {
		return out, err
	}
	read := func(p string) ([]byte, bool) {
		f, err := tree.File(p)
		if err != nil {
			return nil, false
		}
		c, err := f.Contents()
		return []byte(c), err == nil
	}
	files, err := req.Edit(read)
	if err != nil {
		return out, err
	}
	for p, c := range files {
		if old, ok := read(p); ok == (c != nil) && string(old) == string(c) {
			delete(files, p)
		}
	}
	if len(files) == 0 {
		return out, fmt.Errorf("%w: nothing to propose: main says this already", ErrInvalid)
	}
	branch := freeBranch(repo, ProposeBranch+req.Name)
	sig := s.commitSig(ctx, tm, studiorepo.ByTeammate)
	msg := strings.TrimSpace(req.Title)
	if r := strings.TrimSpace(req.Reason); r != "" {
		msg += "\n\n" + r
	}
	if req.Chat != "" {
		msg += "\n\nChat: " + req.Chat
	}
	h, err := studiorepo.CommitFiles(repo.Storer, tip.Hash, files, sig, msg)
	if err != nil {
		return out, err
	}
	in, err := studiorepo.PushInput(repo, branch, plumbing.ZeroHash, h, []plumbing.Hash{tip.Hash})
	if err != nil {
		return out, err
	}
	in.Author, in.Settings, in.Facts.Models = tm.Name, true, offeredModels(tm)
	if ds := studiorepo.Check(in); studiorepo.Errors(ds) > 0 {
		var lines []string
		for _, d := range ds {
			if d.Severity == studiorepo.Error {
				lines = append(lines, d.String())
			}
		}
		return out, fmt.Errorf("%w: the proposal doesn't pass the repository's checks: %s", ErrInvalid, strings.Join(lines, "; "))
	}
	if err := setStudioRef(dir, repo, plumbing.NewBranchReferenceName(branch), h, plumbing.ZeroHash); err != nil {
		return out, err
	}
	_, id := s.raiseProposal(ctx, tm, sb, repo, branch, h)
	if id == "" {
		return out, errors.New("Studio could not show the proposal to the user")
	}
	s.replaceProposals(ctx, tm, ProposeBranch+req.Name, id)
	out = studiorepo.ProposalResult{Approval: id, Branch: branch, Commit: h.String()}
	for p := range files {
		out.Files = append(out.Files, p)
	}
	slices.Sort(out.Files)
	return out, nil
}

// MaxProposals bounds a teammate's proposals that the wrappers make while others wait.
const MaxProposals = 10

// pendingProposals are tm's waiting proposals, those of branch name and name-<n> where name is
// given.
func (s *Service) pendingProposals(ctx context.Context, tm store.Teammate, name string) []store.Approval {
	list, err := s.Store.Approvals(ctx, tm.EnvironmentID, store.StatusPending, 500)
	if err != nil {
		return nil
	}
	var out []store.Approval
	for _, a := range list {
		if a.Kind != KindProposal {
			continue
		}
		p, err := ReadProposal(a)
		if err != nil || p.TeammateID != tm.ID {
			continue
		}
		if name != "" {
			rest, ok := strings.CutPrefix(p.Branch, name)
			if !ok || (rest != "" && !numbered(rest)) {
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

// numbered reports whether s is -<n>, as freeBranch numbers a branch.
func numbered(s string) bool {
	d, ok := strings.CutPrefix(s, "-")
	return ok && d != "" && strings.Trim(d, "0123456789") == ""
}

// replaceProposals closes the waiting proposals the wrappers made of branch name before keep,
// as a newer soul or schedule took the old card's place: one of each waits.
func (s *Service) replaceProposals(ctx context.Context, tm store.Teammate, name, keep string) {
	for _, a := range s.pendingProposals(ctx, tm, name) {
		if a.ID == keep {
			continue
		}
		p, _ := ReadProposal(a)
		p.State = store.ApprovalReplaced
		raw, _ := json.Marshal(p)
		if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, raw); err == nil {
			s.publish(a.EnvironmentID, a.ID)
		}
	}
}

// freeBranch is name, or name-2, -3 … when a branch has it: proposals never move a branch back.
func freeBranch(repo *git.Repository, name string) string {
	out := name
	for i := 2; ; i++ {
		if _, err := repo.Reference(plumbing.NewBranchReferenceName(out), false); errors.Is(err, plumbing.ErrReferenceNotFound) {
			return out
		}
		out = fmt.Sprintf("%s-%d", name, i)
	}
}

// commitSig is who commits as by for tm.
func (s *Service) commitSig(ctx context.Context, tm store.Teammate, by string) object.Signature {
	var sig object.Signature
	if s.Signature != nil {
		sig = s.Signature(ctx, tm, by)
	} else if by == studiorepo.ByUser {
		sig = studiorepo.User
	} else {
		sig = object.Signature{Name: tm.Name, Email: tm.GitEmail}
	}
	sig.When = time.Now()
	return sig
}

// --- deciding -----------------------------------------------------------------------------

// ErrProposalStale is a proposal that can't merge as it is: its branch or main moved.
var ErrProposalStale = fmt.Errorf("%w: the proposal can't be merged as it is", store.ErrConflict)

func (s *Service) decideProposal(ctx context.Context, a store.Approval, d integrations.Decision) error {
	p, err := ReadProposal(a)
	if err != nil {
		return err
	}
	var opts ProposalOptions
	if err := d.Read(&opts); err != nil {
		return err
	}
	if opts.AlwaysApproveTasks && (d.Action != integrations.Allow || len(p.UserTasks) == 0) {
		return fmt.Errorf("%w: alwaysApproveTasks goes with allow, on a proposal that changes a task you made", integrations.ErrAction)
	}
	switch d.Action {
	case integrations.Allow:
		return s.mergeProposal(ctx, a, p)
	case integrations.Deny, integrations.Dismiss:
		status, state := store.StatusDenied, "declined"
		if d.Action == integrations.Dismiss {
			status, state = store.StatusDismissed, ""
		}
		p.State, p.Note = state, strings.TrimSpace(d.Note)
		raw, _ := json.Marshal(p)
		if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
			return err
		}
		s.publish(a.EnvironmentID, a.ID)
		return nil
	}
	return integrations.ErrAction
}

// mergeProposal merges an approved proposal into main as the user: the branch must still be
// where the card shows it, the files it and main change since they parted mustn't overlap,
// and the merged tree passes the checks. Then Studio applies main's files.
func (s *Service) mergeProposal(ctx context.Context, a store.Approval, p *ProposalPayload) error {
	if a.Status != store.StatusPending {
		return store.ErrApprovalDecided
	}
	tm, err := s.Store.Teammate(ctx, a.EnvironmentID, p.TeammateID)
	if err != nil {
		return err
	}
	if envFiles := envCopiesOf(p.Files); len(envFiles) > 0 {
		return s.mergeEnvProposal(ctx, a, p, tm)
	}
	if !settingsInRepository(tm) {
		return fmt.Errorf("%w: %s's settings moved back to the database; decline it", ErrProposalStale, tm.Name)
	}
	if _, err := s.EnsureStudioRepo(tm); err != nil {
		return err
	}
	dir := s.studioRepoPath(tm.EnvironmentID, tm.ID)
	unlock := s.lock(dir)
	defer unlock()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		return err
	}
	defer closeRepo(repo)
	headRef, err := repo.Reference(plumbing.NewBranchReferenceName(p.Branch), true)
	if err != nil || headRef.Hash().String() != p.Head {
		return fmt.Errorf("%w: %s moved since; the newest push shows on a card of its own", ErrProposalStale, p.Branch)
	}
	head := headRef.Hash()
	mainName := plumbing.NewBranchReferenceName(studiorepo.Branch)
	mainRef, err := repo.Reference(mainName, true)
	if err != nil {
		return err
	}
	current := mainRef.Hash()
	headCommit, err := repo.CommitObject(head)
	if err != nil {
		return err
	}
	var tree plumbing.Hash
	if cur, err := repo.CommitObject(current); err == nil {
		if ok, _ := cur.IsAncestor(headCommit); ok {
			tree = headCommit.TreeHash
		}
	}
	if tree.IsZero() {
		m, err := studiorepo.MergeTrees(repo, current, head)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrProposalStale, err)
		}
		if len(m.Overlap) > 0 {
			return fmt.Errorf("%w: main changed %s since it was proposed; ask %s to propose it again against main",
				ErrProposalStale, strings.Join(m.Overlap, ", "), tm.Name)
		}
		tree = m.Tree
	}
	// The merge may change only the gated files the card shows, and whose operations the
	// step-up was asked for: main moved since the push, and what the branch changes against it
	// can be more than it was against the base it was pushed on.
	if extra, err := gatedBeyond(repo, current, tree, p.Files); err != nil {
		return err
	} else if len(extra) > 0 {
		return fmt.Errorf("%w: merged with main as it is now, it would also change %s, which the card doesn't show; ask %s to propose it again against main",
			ErrProposalStale, strings.Join(extra, ", "), tm.Name)
	}
	// The checks once more, on what main would be: main moved since the push was checked.
	in, err := studiorepo.MergeInput(repo, studiorepo.Branch, current, head, tree, nil)
	if err != nil {
		return err
	}
	in.Author, in.Settings, in.Gated, in.Memory = tm.Name, true, true, tm.MemoryStorage == store.MemoryInRepository
	in.Facts.Models = offeredModels(tm)
	in.Commits = nil // checked when they were pushed; the merge is the user's
	if ds := studiorepo.Check(in); studiorepo.Errors(ds) > 0 {
		var lines []string
		for _, d := range ds {
			if d.Severity == studiorepo.Error {
				lines = append(lines, d.String())
			}
		}
		return fmt.Errorf("%w: merged with main it doesn't pass the checks: %s", ErrInvalid, strings.Join(lines, "; "))
	}
	sig := s.commitSig(ctx, tm, studiorepo.ByUser)
	msg := fmt.Sprintf("Merge %s: %s\n\nApproval: %s", p.Branch, p.Title, a.ID)
	merge, err := studiorepo.MergeCommit(repo, current, head, tree, sig, msg)
	if err != nil {
		return err
	}
	if err := setStudioRef(dir, repo, mainName, merge, current); err != nil {
		return fmt.Errorf("%w: %v", ErrProposalStale, err)
	}
	p.State, p.Merge = "merged", merge.String()
	if ans := studiorepo.AnswerOf(ctx); ans != nil && ans.Approval == a.ID {
		ans.Commit = merge.String()
	}
	raw, _ := json.Marshal(p)
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusApproved, raw); err != nil {
		s.Log.Warn("studio repository: a merged proposal's card", "approval", a.ID, "err", err)
	}
	s.publish(a.EnvironmentID, a.ID)
	if s.Landed != nil {
		lctx := studiorepo.WithLanding(context.WithoutCancel(ctx), studiorepo.Landing{By: studiorepo.ByTeammate, SandboxID: a.SandboxID, Approval: a.ID, From: current,
			Proposed: p.Files})
		if cur, err := s.Store.Teammate(ctx, tm.EnvironmentID, tm.ID); err == nil {
			s.Landed(lctx, cur, repo)
		}
	}
	return nil
}

// gatedBeyond are the gated files that tree changes against main's commit and that shown
// doesn't list.
func gatedBeyond(repo *git.Repository, main, tree plumbing.Hash, shown []string) ([]string, error) {
	c, err := repo.CommitObject(main)
	if err != nil {
		return nil, err
	}
	old, err := c.Tree()
	if err != nil {
		return nil, err
	}
	merged, err := repo.TreeObject(tree)
	if err != nil {
		return nil, err
	}
	changes, err := object.DiffTree(old, merged)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, ch := range changes {
		for _, name := range []string{ch.From.Name, ch.To.Name} {
			if name == "" || slices.Contains(shown, name) || slices.Contains(out, name) {
				continue
			}
			if t, ok := studiorepo.TypeOf(name); ok && t.Class == studiorepo.Gated {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Service) proposalOutcome(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	p, err := ReadProposal(a)
	if err != nil {
		return nil, true, err
	}
	out := map[string]any{"branch": p.Branch}
	if p.State != "" {
		out["state"] = p.State
	}
	if p.Merge != "" {
		out["merge"] = p.Merge
		out["note"] = "Merged into main: git pull to get it."
	}
	if p.Note != "" {
		out["note"] = p.Note
	}
	return out, true, nil
}

// proposedChange is what a proposal's card shows: each file as its type's renderer shows it,
// against main as it is now, with its diff; and why it can't merge, while that is so.
func (s *Service) proposedChange(ctx context.Context, a store.Approval) (*approvals.ProposedChange, error) {
	p, err := ReadProposal(a)
	if err != nil {
		return nil, err
	}
	tm, err := s.Store.Teammate(ctx, a.EnvironmentID, p.TeammateID)
	if err != nil {
		return nil, err
	}
	out := &approvals.ProposedChange{What: "Studio repository", Verb: approvals.Changes, By: p.TeammateName, On: p.SandboxName}
	if len(p.Files) == 1 {
		out.Path = p.Files[0]
	}
	err = s.ReadStudioRepo(tm, func(repo *git.Repository) error {
		head, err := repo.CommitObject(plumbing.NewHash(p.Head))
		if err != nil {
			return err
		}
		headTree, err := head.Tree()
		if err != nil {
			return err
		}
		// A decided proposal shows what it changed: against main as it was then.
		against := plumbing.NewHash(p.Base)
		if a.Status == store.StatusPending {
			if ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true); err == nil {
				against = ref.Hash()
			}
		}
		base, err := repo.CommitObject(against)
		if err != nil {
			return err
		}
		baseTree, err := base.Tree()
		if err != nil {
			return err
		}
		read := func(t *object.Tree, p string) []byte {
			f, err := t.File(p)
			if err != nil {
				return nil
			}
			c, err := f.Contents()
			if err != nil {
				return nil
			}
			return []byte(c)
		}
		known := facts(tm, nil)
		for _, path := range p.Files {
			old, new := read(baseTree, path), read(headTree, path)
			out.Files = append(out.Files, RenderProposedFile(path, old, new, studiorepo.TreeOf(headTree), known))
		}
		if a.Status == store.StatusPending {
			out.Stale = s.proposalStale(repo, p, against)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(p.Files) == 1 && len(out.Files) == 1 {
		out.What = out.Files[0].What
	}
	return out, nil
}

// proposalStale says why a pending proposal can't merge now, or "".
func (s *Service) proposalStale(repo *git.Repository, p *ProposalPayload, main plumbing.Hash) string {
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(p.Branch), true)
	if err != nil || ref.Hash().String() != p.Head {
		return p.Branch + " moved since; the newest push shows on a card of its own."
	}
	if main.String() == p.Base {
		return ""
	}
	m, err := studiorepo.MergeTrees(repo, main, plumbing.NewHash(p.Head))
	if err != nil {
		return "It no longer shares one commit with main."
	}
	if len(m.Overlap) > 0 {
		return "Main changed " + strings.Join(m.Overlap, ", ") + " since it was proposed."
	}
	return ""
}

// RenderProposedFile is one file of a proposal as its type's renderer shows it, with the diff
// every file has.
func RenderProposedFile(path string, old, new []byte, tree studiorepo.Tree, facts studiorepo.Facts) approvals.ProposedFile {
	f := approvals.ProposedFile{Path: path, What: "File", Verb: approvals.Changes, Renderer: approvals.RenderDiff,
		Patch: approvals.Patch("", string(old), string(new))}
	switch {
	case old == nil:
		f.Verb = approvals.Adds
	case new == nil:
		f.Verb = approvals.Removes
	}
	_, t, ok := studiorepo.ModuleOf(path)
	if !ok {
		return f
	}
	if t.What != "" {
		f.What = t.What
	}
	if t.Render != nil {
		if r := t.Render(studiorepo.RenderInput{Path: path, Old: old, New: new, Tree: tree, Facts: facts}); r != nil {
			f.Renderer, f.Before, f.After, f.Schedule, f.Rules, f.Settings, f.App = r.Renderer, r.Before, r.After, r.Schedule, r.Rules, r.Settings, r.App
		}
	}
	return f
}

// ProposalOperations are the settings operations a proposal's files stand for, whose tiers
// approving it needs (internal/api/tiers.go).
func ProposalOperations(a store.Approval) []string {
	p, err := ReadProposal(a)
	if err != nil {
		return []string{"updateTeammate"} // the strictest of them
	}
	var out []string
	for _, f := range p.Files {
		if _, t, ok := studiorepo.ModuleOf(f); ok && t.Operation != "" && !slices.Contains(out, t.Operation) {
			out = append(out, t.Operation)
		}
	}
	return out
}

// envCopiesOf are the files of paths that are copies of the environment's.
func envCopiesOf(paths []string) []string {
	var out []string
	for _, p := range paths {
		if studiorepo.EnvSource(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

// mergeEnvProposal applies an approved proposal of the environment's files: not to the
// teammate's main, but to the environment's repository, as the user's commit, from where the
// copy comes back to the teammate. The teammate's repository is read under its lock and let go
// before the environment's is taken: the environment's lock comes first, as when it copies.
func (s *Service) mergeEnvProposal(ctx context.Context, a store.Approval, p *ProposalPayload, tm store.Teammate) error {
	if s.EnvProposal == nil || !s.envRepoOn(ctx, tm.EnvironmentID) {
		return fmt.Errorf("%w: the environment's settings don't live in a repository now; decline it", ErrProposalStale)
	}
	files, bases := map[string][]byte{}, map[string][]byte{}
	err := s.ReadStudioRepo(tm, func(repo *git.Repository) error {
		ref, err := repo.Reference(plumbing.NewBranchReferenceName(p.Branch), true)
		if err != nil || ref.Hash().String() != p.Head {
			return fmt.Errorf("%w: %s moved since; the newest push shows on a card of its own", ErrProposalStale, p.Branch)
		}
		head, err := repo.CommitObject(ref.Hash())
		if err != nil {
			return err
		}
		base, err := repo.CommitObject(plumbing.NewHash(p.Base))
		if err != nil {
			return err
		}
		ht, err := head.Tree()
		if err != nil {
			return err
		}
		bt, err := base.Tree()
		if err != nil {
			return err
		}
		for _, f := range p.Files {
			src := studiorepo.EnvSource(f)
			files[src], bases[src] = treeFile(ht, f), treeFile(bt, f)
		}
		return nil
	})
	if err != nil {
		return err
	}
	commit, err := s.EnvProposal(ctx, tm, a.ID, files, bases)
	if err != nil {
		return err
	}
	p.State, p.Merge = "merged", commit
	if ans := studiorepo.AnswerOf(ctx); ans != nil && ans.Approval == a.ID {
		ans.Commit = commit
	}
	raw, _ := json.Marshal(p)
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusApproved, raw); err != nil {
		s.Log.Warn("studio repository: a merged proposal's card", "approval", a.ID, "err", err)
	}
	s.publish(a.EnvironmentID, a.ID)
	return nil
}

// treeFile is p's contents in t, nil where it has none.
func treeFile(t *object.Tree, p string) []byte {
	f, err := t.File(p)
	if err != nil {
		return nil
	}
	c, err := f.Contents()
	if err != nil {
		return nil
	}
	return []byte(c)
}
