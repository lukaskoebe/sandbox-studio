package gitreview

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/filesystem"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// A push to a Studio repository (docs/design/studio-repository.md#the-checker):
//
//   - Its objects go to a quarantine beside the repository, as git's own receive-pack does, and
//     reach the repository only when an update is accepted: a refused push leaves nothing.
//   - The branches are not advertised as refs, only their tips as .have lines (git's
//     receive.hideRefs). So git sends every push, also one that is behind its branch, and Studio
//     merges one whose files main didn't change since (studiorepo.MergeTrees) instead of the
//     client refusing it locally. A push behind its branch that overlaps is refused with
//     `git pull --rebase`; nothing is ever forced.
//   - `git push -o mark-stale` and `-o skip=<check>` are read as push options.
//   - A push is all or nothing: when one of its branches is refused, none moves and none of
//     its objects stays.
//   - Branch names are lower case, so that two never share a file on a case-insensitive disk.

// advertiseStudio is a Studio repository's receive-pack advertisement: the tips of its branches
// as .have lines, which the client needn't send, and no refs.
func (s *Service) advertiseStudio(w http.ResponseWriter, repo *git.Repository) {
	refs, err := mirrorRefs(repo)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the Studio repository.")
		return
	}
	seen := map[plumbing.Hash]bool{}
	var haves []string
	for _, h := range refs {
		if !seen[h] {
			seen[h] = true
			haves = append(haves, h.String())
		}
	}
	sort.Strings(haves)
	caps := receiveCaps()
	_ = caps.Set(capability.PushOptions)
	w.Header().Set("Content-Type", "application/x-git-receive-pack-advertisement")
	w.Header().Set("Cache-Control", "no-cache")
	e := pktline.NewEncoder(w)
	_ = e.Encodef("# service=git-receive-pack\n")
	_ = e.Flush()
	if len(haves) == 0 {
		_ = e.Encodef("%s capabilities^{}\x00%s\n", plumbing.ZeroHash, caps.String())
	}
	for i, h := range haves {
		if i == 0 {
			_ = e.Encodef("%s .have\x00%s\n", h, caps.String())
		} else {
			_ = e.Encodef("%s .have\n", h)
		}
	}
	_ = e.Flush()
}

// studioOptions are a push's options.
type studioOptions struct {
	markStale bool
	skip      []string
}

// parseStudioOptions reads `git push -o` options: mark-stale, and skip=<check>[,<check>].
func parseStudioOptions(opts []string) (studioOptions, error) {
	var o studioOptions
	for _, opt := range opts {
		key, value, _ := strings.Cut(strings.TrimSpace(opt), "=")
		switch key {
		case "mark-stale":
			o.markStale = true
		case "skip":
			for _, code := range strings.Split(value, ",") {
				code = strings.TrimSpace(code)
				if !slices.Contains(studiorepo.Skippable, code) {
					return o, fmt.Errorf("-o skip=%s: a push may skip only the %s checks", code, strings.Join(studiorepo.Skippable, " and "))
				}
				o.skip = append(o.skip, code)
			}
		default:
			return o, fmt.Errorf("unknown push option %q; Studio takes -o mark-stale and -o skip=link or skip=size", opt)
		}
	}
	return o, nil
}

// studioUpdate is an accepted ref update: where the branch goes, from where.
type studioUpdate struct {
	name     plumbing.ReferenceName
	old, new plumbing.Hash
	// note is Studio's note on the pushed commit: the checks it was let past.
	note   string
	pushed plumbing.Hash
	// approved are the task.md files of the user's tasks whose title or brief the push to main
	// changed, which the teammate's Always approve let through: Studio records them on a card.
	approved []string
}

// receiveStudio takes a push into the repository at dir, under its lock.
func (s *Service) receiveStudio(w http.ResponseWriter, r *http.Request, t target, dir string, repo *git.Repository) {
	// The teammate as it is now, under the lock: a move of its memory may have flipped it
	// while the push waited, and its memory checks follow where its memory is.
	if tm, err := s.Store.Teammate(r.Context(), t.studio.EnvironmentID, t.studio.ID); err == nil {
		t.studio = &tm
	}
	t.envCopies = s.envRepoOn(r.Context(), t.studio.EnvironmentID)
	proposals := settingsInRepository(*t.studio) || t.envCopies
	if settingsInRepository(*t.studio) {
		var err error
		if t.userTasks, err = s.userTasks(r.Context(), *t.studio); err != nil {
			s.Log.Error("studio repository: read the teammate's tasks for a push", "teammate", t.studio.ID, "err", err)
			refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the teammate's tasks to check the push.")
			return
		}
	}
	q, err := newQuarantine(dir)
	if err != nil {
		s.Log.Error("studio repository: quarantine", "teammate", t.studio.ID, "err", err)
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not take the push.")
		return
	}
	defer q.remove()
	req, opts, ok := s.readPush(w, r, t, q.incoming)
	if !ok {
		return
	}
	work, err := git.Open(layered{Storer: repo.Storer, incoming: q.incoming}, nil)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the Studio repository.")
		return
	}
	statuses := make([]string, len(req.Commands))
	o, err := parseStudioOptions(opts)
	if err != nil {
		for i := range statuses {
			statuses[i] = "push option refused"
		}
		s.reply(w, req, "ok", statuses, []string{"Sandbox Studio: push refused: " + err.Error()})
		return
	}
	refs, err := mirrorRefs(repo)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the Studio repository.")
		return
	}
	var messages []string
	var updates []studioUpdate
	results := make([]studioResult, len(req.Commands))
	refused := false
	// The branches with a proposal waiting, for the limit of proposals: nil until a propose/
	// branch is pushed.
	var waiting map[string]bool
	for i, cmd := range req.Commands {
		start := time.Now()
		var res studioResult
		if branch := cmd.Name.Short(); proposals && strings.HasPrefix(branch, ProposeBranch) && !cmd.New.IsZero() {
			if waiting == nil {
				waiting = map[string]bool{}
				for _, a := range s.pendingProposals(r.Context(), *t.studio, "") {
					if p, err := ReadProposal(a); err == nil {
						waiting[p.Branch] = true
					}
				}
			}
			if !waiting[branch] && len(waiting) >= MaxProposals {
				res.err = fmt.Errorf("%d of your proposals wait for the user already, as many as may; wait for their answers (studio wait <approval>) before you propose more", MaxProposals)
			}
			waiting[branch] = true
		}
		if res.err == nil {
			res = s.studioCommand(t, work, refs, cmd, o)
		}
		s.Log.Info("studio repository: push", "sandbox", t.sb.ID, "teammate", t.studio.Name, "ref", cmd.Name.Short(),
			"files", res.files, "problems", len(res.ds), "merged", res.merged > 0, "refused", res.err != nil,
			"skip", o.skip, "took", time.Since(start))
		results[i] = res
		if res.err != nil {
			statuses[i] = res.err.Error()
			refused = true
			continue
		}
		if res.update != nil {
			updates = append(updates, *res.update)
			refs[cmd.Name] = res.update.new
		}
	}
	for i, cmd := range req.Commands {
		if refused && results[i].err == nil {
			// All or nothing: a refused branch keeps the others, and their objects, out too.
			statuses[i] = "atomic push failed: another branch of the push was refused"
			messages = append(messages, "Sandbox Studio: "+cmd.Name.Short()+" not updated: a push is all or nothing, and another branch of it was refused")
			continue
		}
		messages = append(messages, results[i].answer(cmd.Name.Short())...)
	}
	if refused {
		updates = nil
	}
	if len(updates) > 0 {
		if err := s.landStudio(q, dir, repo, updates); err != nil {
			updates = nil // nothing moved: no proposal to raise, nothing to apply
			s.Log.Error("studio repository: land a push", "teammate", t.studio.ID, "err", err)
			for i := range statuses {
				if statuses[i] == "" {
					statuses[i] = "internal error: Studio could not store the push"
				}
			}
			messages = append(messages, "Sandbox Studio: the push passed its checks, but Studio could not store it; push again.")
		}
	}
	if !refused && proposals {
		// A propose/ branch is a proposal: its card is raised once its objects are stored, from
		// the repository opened afresh, which sees the packs the push added.
		var fresh *git.Repository
		for _, u := range updates {
			if !strings.HasPrefix(u.name.Short(), ProposeBranch) {
				continue
			}
			if fresh == nil {
				if fresh, err = git.PlainOpen(dir); err != nil {
					break
				}
				defer closeRepo(fresh)
			}
			lines, _ := s.raiseProposal(r.Context(), *t.studio, t.sb, fresh, u.name.Short(), u.new)
			messages = append(messages, lines...)
		}
	}
	s.reply(w, req, "ok", statuses, messages)
	if len(updates) > 0 && s.Landed != nil && slices.ContainsFunc(updates, func(u studioUpdate) bool { return u.name.Short() == studiorepo.Branch }) {
		tm, err := s.Store.Teammate(r.Context(), t.studio.EnvironmentID, t.studio.ID)
		// Opened afresh, so that it sees the packs the push added.
		var from plumbing.Hash
		for _, u := range updates {
			if u.name.Short() == studiorepo.Branch {
				from = u.old
			}
		}
		ctx := studiorepo.WithLanding(context.WithoutCancel(r.Context()), studiorepo.Landing{By: studiorepo.ByTeammate, SandboxID: t.sb.ID, From: from})
		if fresh, oerr := git.PlainOpen(dir); err == nil && oerr == nil {
			s.Landed(ctx, tm, fresh)
			closeRepo(fresh)
		}
	}
	for _, u := range updates {
		if len(u.approved) > 0 {
			if fresh, err := git.PlainOpen(dir); err == nil {
				s.recordAlwaysApproved(context.WithoutCancel(r.Context()), *t.studio, t.sb, fresh, u)
				closeRepo(fresh)
			}
		}
	}
}

// landStudio moves the quarantined objects into the repository, then its branches, and adds
// Studio's notes.
func (s *Service) landStudio(q *quarantine, dir string, repo *git.Repository, updates []studioUpdate) error {
	added := map[plumbing.Hash]string{}
	for _, u := range updates {
		if u.note != "" {
			added[u.pushed] = u.note
		}
	}
	var notes, notesOld *plumbing.Reference
	if len(added) > 0 {
		h, old, err := studiorepo.Notes(layered{Storer: repo.Storer, incoming: q.incoming}, added, studioSig())
		if err != nil {
			return err
		}
		notes, notesOld = plumbing.NewHashReference(studiorepo.NotesRef, h), old
	}
	if err := q.migrate(dir); err != nil {
		return err
	}
	for _, u := range updates {
		if err := setStudioRef(dir, repo, u.name, u.new, u.old); err != nil {
			return err
		}
	}
	if notes != nil {
		var old plumbing.Hash
		if notesOld != nil {
			old = notesOld.Hash()
		}
		return setStudioRef(dir, repo, notes.Name(), notes.Hash(), old)
	}
	return nil
}

// setStudioRef moves ref name of the repository at dir from old (zero: it must not exist) to
// new as git does: under name.lock, written whole and renamed over the ref, so that a reader,
// such as an upload-pack at the same time, never sees it empty or half written. A ref that
// exists where old says none does, as refs/heads/Main on a case-insensitive disk that has
// main, is refused.
func setStudioRef(dir string, repo *git.Repository, name plumbing.ReferenceName, new, old plumbing.Hash) error {
	p := filepath.Join(dir, filepath.FromSlash(name.String()))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	lock := p + ".lock"
	f, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("lock %s: %w", name, err)
	}
	renamed := false
	defer func() {
		_ = f.Close()
		if !renamed {
			_ = os.Remove(lock)
		}
	}()
	cur, err := repo.Storer.Reference(name)
	switch {
	case errors.Is(err, plumbing.ErrReferenceNotFound):
		if !old.IsZero() {
			return fmt.Errorf("%s: gone since the push began", name)
		}
	case err != nil:
		return err
	case cur.Type() != plumbing.HashReference || cur.Hash() != old:
		return fmt.Errorf("%s: moved since the push began", name)
	}
	if _, err := f.WriteString(new.String() + "\n"); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// On Windows a reader that has the ref open, such as an upload-pack, holds the rename off
	// for a moment.
	err = os.Rename(lock, p)
	for i := 0; err != nil && runtime.GOOS == "windows" && i < 20; i++ {
		time.Sleep(50 * time.Millisecond)
		err = os.Rename(lock, p)
	}
	if err != nil {
		return err
	}
	renamed = true
	return nil
}

// caseClash says whether branches a and b would share a file or a folder on a disk that ignores
// case: a part of their paths, from the start, is the same but for case. wip/x clashes with
// Wip/y too, as both live in one folder there.
func caseClash(a, b string) bool {
	pa, pb := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		return strings.EqualFold(pa[i], pb[i])
	}
	return false
}

// studioBranchName is a branch the Studio repository takes: lower-case names of letters,
// digits, dots, dashes and underscores, separated by slashes.
var studioBranchName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(/[a-z0-9][a-z0-9._-]*)*$`)

func studioSig() object.Signature {
	sig := studiorepo.Studio
	sig.When = time.Now()
	return sig
}

// studioResult is how one ref update of a push went.
type studioResult struct {
	update *studioUpdate
	ds     []studiorepo.Diagnostic
	files  int
	err    error
	// merged counts the branch's newer commits a merge took in, by since.
	merged int
	since  string
	// relinked are the files Studio changed links in, marked says whether to stale.
	relinked []string
	marked   bool
	// already: the branch had the commits.
	already bool
	// overlap are the files a push behind its branch changes like the branch did.
	overlap []string
}

// answer is what a push of the branch is told: the checker's lines, how it landed.
func (r studioResult) answer(branch string) []string {
	var out []string
	var checks refusal
	switch {
	case len(r.overlap) > 0:
		return []string{
			fmt.Sprintf("Sandbox Studio: push to %s refused: %s has %s by %s that change files you change too: %s",
				branch, branch, studiorepo.Plural(r.merged, "newer commit", "newer commits"), r.since, strings.Join(r.overlap, ", ")),
			"git pull --rebase, then push again.",
		}
	case errors.As(r.err, &checks) && checks == refusedByChecks:
		n := studiorepo.Errors(r.ds)
		out = append(out, fmt.Sprintf("Sandbox Studio: push to %s refused, %s", branch, studiorepo.Plural(n, "problem", "problems")))
	case r.err != nil:
		return []string{"Sandbox Studio: push to " + branch + " refused: " + r.err.Error()}
	case r.already:
		return []string{fmt.Sprintf("Sandbox Studio: %s has these commits already", branch)}
	case r.merged > 0:
		out = append(out, fmt.Sprintf("Sandbox Studio: %s had %s by %s; Studio merged your push with them. git pull to get them.",
			branch, studiorepo.Plural(r.merged, "newer commit", "newer commits"), r.since))
	case len(r.ds) > 0:
		out = append(out, fmt.Sprintf("Sandbox Studio: %s updated, with %s", branch, studiorepo.Plural(len(r.ds), "warning", "warnings")))
	default:
		out = append(out, fmt.Sprintf("Sandbox Studio: %s updated; %s checked", branch, studiorepo.Plural(r.files, "file", "files")))
	}
	if r.merged > 0 && len(r.ds) > 0 && r.err == nil {
		out = append(out, fmt.Sprintf("%s:", studiorepo.Plural(len(r.ds), "warning", "warnings")))
	}
	for _, d := range r.ds {
		out = append(out, d.String())
	}
	if r.err != nil {
		out = append(out, "Fix these and push again. `studio lint` runs the same checks before you commit.")
	}
	if len(r.relinked) > 0 {
		what := "took the stale marks off links whose files are back"
		if r.marked {
			what = "marked the links to the removed files stale"
		}
		out = append(out, fmt.Sprintf("Studio %s, in a commit on top: %s. git pull to get it.", what, strings.Join(r.relinked, ", ")))
	}
	return out
}

// refusedByChecks is the status of a ref the checker refused; the lines say why.
const refusedByChecks refusal = "refused by Studio's checks"

// studioCommand checks one ref update of a push to a Studio repository: a new branch, a
// fast-forward, or a push behind its branch that Studio merges. It writes what the branch
// will point at, the merge and Studio's link marks, into work's quarantine.
func (s *Service) studioCommand(t target, work *git.Repository, refs map[plumbing.ReferenceName]plumbing.Hash, cmd *packp.Command, o studioOptions) (res studioResult) {
	fail := func(msg string) studioResult { return studioResult{err: refusal(msg)} }
	if !cmd.Name.IsBranch() || cmd.Name.Validate() != nil {
		return fail("only branches (refs/heads/...) can be pushed to the Studio repository")
	}
	if cmd.New.IsZero() {
		return fail("a branch of the Studio repository is never deleted")
	}
	short := cmd.Name.Short()
	if len(short) > 200 || !studioBranchName.MatchString(short) || strings.Contains(short, "..") || strings.HasSuffix(short, ".lock") {
		return fail("a branch of the Studio repository is named in lower case: letters, digits, . _ - and /")
	}
	current := refs[cmd.Name]
	if current.IsZero() {
		// A new branch that differs from one there only in case would share its file on a
		// case-insensitive disk.
		for name := range refs {
			if name.IsBranch() && caseClash(name.Short(), short) {
				return fail("the branch " + name.Short() + " exists already, named so in another case")
			}
		}
	}
	// Clients see no refs, so they send zero; one that names the branch's old tip is let past.
	if !cmd.Old.IsZero() && cmd.Old != current {
		return fail("stale info: the branch moved; git pull --rebase, then push again")
	}
	pushed, err := work.CommitObject(cmd.New)
	if err != nil {
		return fail("missing objects: the pushed commit was not received")
	}
	branch := cmd.Name.Short()
	var in studiorepo.Input
	var merge *studiorepo.Merge
	// Another branch may have taken in what main has got since: checked there already.
	var main []plumbing.Hash
	if h := refs[plumbing.NewBranchReferenceName(studiorepo.Branch)]; !h.IsZero() && !strings.EqualFold(branch, studiorepo.Branch) {
		main = []plumbing.Hash{h}
	}
	switch {
	case current.IsZero():
		var known []plumbing.Hash
		for name, h := range refs {
			if name.IsBranch() {
				known = append(known, h)
			}
		}
		in, err = studiorepo.PushInput(work, branch, current, cmd.New, known)
	case current == cmd.New:
		return studioResult{already: true}
	default:
		cur, cerr := work.CommitObject(current)
		if cerr != nil {
			return fail("internal error: the branch's commit is missing")
		}
		if ok, _ := cur.IsAncestor(pushed); ok {
			in, err = studiorepo.PushInput(work, branch, current, cmd.New, main)
			break
		}
		if ok, _ := pushed.IsAncestor(cur); ok {
			return studioResult{already: true}
		}
		m, merr := studiorepo.MergeTrees(work, current, cmd.New)
		if errors.Is(merr, studiorepo.ErrNoMergeBase) {
			return fail("non-fast-forward: the push and " + branch + " share no single commit; git pull --rebase, then push again")
		}
		if merr != nil {
			s.Log.Warn("studio repository: merge a push", "sandbox", t.sb.ID, "err", merr)
			return fail("missing objects: Studio could not read the push")
		}
		res.merged, res.since = len(m.Since), studiorepo.Who(m.Since)
		if len(m.Overlap) > 0 {
			res.overlap = m.Overlap
			res.err = refusal("fetch first: " + branch + " changed the same files; git pull --rebase, then push again")
			return res
		}
		merge = &m
		in, err = studiorepo.MergeInput(work, branch, current, cmd.New, m.Tree, main)
	}
	if errors.Is(err, studiorepo.ErrTooManyCommits) || errors.Is(err, studiorepo.ErrTooMuchToRead) {
		return fail(err.Error() + "; push them in parts")
	}
	if err != nil {
		s.Log.Warn("studio repository: read a push", "sandbox", t.sb.ID, "err", err)
		return fail("missing objects: Studio could not read the push")
	}
	in.Author = t.studio.Name
	in.Authors = s.studioAuthors(t)
	in.Reserved = s.reservedEmails(t)
	in.Memory = branch == studiorepo.Branch && t.studio.MemoryStorage == store.MemoryInRepository
	// Where the settings live in the repository, their files are checked as settings on every
	// branch, so that a proposal is refused on push and not when the user approves it.
	in.Settings = settingsInRepository(*t.studio)
	in.EnvCopies = t.envCopies
	in.Facts = facts(*t.studio, t.userTasks)
	in.MarkStale, in.Skip = o.markStale, o.skip
	res.ds = studiorepo.Check(in)
	res.files = len(in.Final)
	if studiorepo.Errors(res.ds) > 0 {
		res.err = refusedByChecks
		return res
	}
	tip := cmd.New
	if merge != nil {
		msg := fmt.Sprintf("Merge %s's push into %s\n\n%s had %s by %s that change other files.",
			t.studio.Name, branch, branch, studiorepo.Plural(len(merge.Since), "newer commit", "newer commits"), studiorepo.Who(merge.Since))
		if tip, err = studiorepo.MergeCommit(work, current, cmd.New, merge.Tree, studioSig(), msg); err != nil {
			return fail("internal error: Studio could not merge the push")
		}
	}
	// Links to the files the push removes, with -o mark-stale, and marked links whose files
	// are back: Studio rewrites them in a commit on top.
	var removed map[string]string
	if o.markStale {
		removed = studiorepo.Removed(in, tip.String())
	}
	added := slices.ContainsFunc(in.Final, func(ch studiorepo.Change) bool { return !ch.Deleted })
	if len(removed) > 0 || added {
		if files := studiorepo.Relinks(in.Tip, removed); len(files) > 0 {
			msg := "Take the stale marks off links whose files are back"
			if len(removed) > 0 {
				msg = "Mark the links to removed files stale\n\nRemoved: " + strings.Join(sortedKeys(removed), ", ")
			}
			if tip, err = studiorepo.CommitFiles(work.Storer, tip, files, studioSig(), msg); err != nil {
				return fail("internal error: Studio could not mark the links")
			}
			res.relinked, res.marked = studiorepo.RelinkPaths(files), len(removed) > 0
		}
	}
	u := &studioUpdate{name: cmd.Name, old: current, new: tip, pushed: cmd.New}
	if strings.EqualFold(branch, studiorepo.Branch) && in.Facts.ApproveTasks {
		for _, ch := range in.Final {
			if studiorepo.UserTaskFile(ch.Path, in) && !ch.Deleted && ch.Old != nil && studiorepo.TaskTextChanged(ch.Old, ch.New) {
				u.approved = append(u.approved, ch.Path)
			}
		}
	}
	if skipped := skippedLines(res.ds); len(skipped) > 0 {
		u.note = "Pushed with -o skip=" + strings.Join(o.skip, ",") + ", past:\n" + strings.Join(skipped, "\n")
		s.Log.Info("studio repository: a push skipped checks", "teammate", t.studio.Name, "ref", branch, "commit", cmd.New.String()[:10],
			"skipped", strings.Join(skipped, "; "))
	}
	res.update = u
	return res
}

// studioAuthors are the emails the teammate's commits may carry: its own, and the user's when
// it commits as the user. None, when it has no git identity: then the author isn't checked.
func (s *Service) studioAuthors(t target) []string {
	var out []string
	if t.studio.GitEmail != "" {
		out = append(out, t.studio.GitEmail)
	}
	if t.studio.UseHostGitIdentity && s.HostEmail != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := s.HostEmail(ctx); e != "" {
			out = append(out, e)
		}
	}
	return out
}

// reservedEmails are the addresses a push's commits may never carry: Studio's, Studio
// Memory's and the user's, which memory trusts, and the host's, unless the teammate commits as
// the host or has the host's address as its own.
func (s *Service) reservedEmails(t target) []string {
	out := []string{studiorepo.Studio.Email, studiorepo.Memory.Email, studiorepo.User.Email}
	if s.HostEmail != nil && !t.studio.UseHostGitIdentity {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := s.HostEmail(ctx); e != "" && !strings.EqualFold(e, t.studio.GitEmail) {
			out = append(out, e)
		}
	}
	return out
}

// skippedLines are the findings a skip let past.
func skippedLines(ds []studiorepo.Diagnostic) []string {
	var out []string
	for _, d := range ds {
		if strings.Contains(d.Message, "(pushed past it with -o skip=") {
			out = append(out, d.String())
		}
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- quarantine ------------------------------------------------------------------------------

// quarantine keeps a push's objects, and those Studio writes for it, in a folder of the
// repository until they are accepted: git's own receive-pack does the same.
type quarantine struct {
	dir      string
	incoming *filesystem.Storage
}

const quarantinePrefix = "quarantine-"

func newQuarantine(repoDir string) (*quarantine, error) {
	dir, err := os.MkdirTemp(repoDir, quarantinePrefix)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "objects", "pack"), 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return &quarantine{dir: dir, incoming: filesystem.NewStorage(osfs.New(dir), cache.NewObjectLRUDefault())}, nil
}

// remove forgets the quarantine and what it still holds.
func (q *quarantine) remove() {
	_ = q.incoming.Close()
	_ = os.RemoveAll(q.dir)
}

var looseDir = regexp.MustCompile(`^[0-9a-f]{2}$`)

// migrate moves the quarantine's objects into the repository at repoDir: loose objects, then
// packs, each pack's index before the pack, since a reader finds a pack by its .pack file.
func (q *quarantine) migrate(repoDir string) error {
	if err := q.incoming.Close(); err != nil {
		return err
	}
	from := filepath.Join(q.dir, "objects")
	to := filepath.Join(repoDir, "objects")
	dirs, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() || !looseDir.MatchString(d.Name()) {
			continue
		}
		objs, err := os.ReadDir(filepath.Join(from, d.Name()))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(to, d.Name()), 0o755); err != nil {
			return err
		}
		for _, o := range objs {
			dst := filepath.Join(to, d.Name(), o.Name())
			if _, err := os.Stat(dst); err == nil {
				continue // the repository has it
			}
			if err := os.Rename(filepath.Join(from, d.Name(), o.Name()), dst); err != nil {
				return err
			}
		}
	}
	packs, err := filepath.Glob(filepath.Join(from, "pack", "pack-*.pack"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(to, "pack"), 0o755); err != nil {
		return err
	}
	for _, p := range packs {
		base := strings.TrimSuffix(filepath.Base(p), ".pack")
		for _, ext := range []string{".idx", ".rev", ".pack"} {
			src := filepath.Join(from, "pack", base+ext)
			if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err := os.Rename(src, filepath.Join(to, "pack", base+ext)); err != nil {
				return err
			}
		}
	}
	return nil
}

// clearQuarantines removes what pushes left behind that ended without cleaning up: a crash.
func clearQuarantines(repoDir string, now time.Time) {
	old, _ := filepath.Glob(filepath.Join(repoDir, quarantinePrefix+"*"))
	for _, d := range old {
		if fi, err := os.Stat(d); err == nil && now.Sub(fi.ModTime()) > time.Hour {
			_ = os.RemoveAll(d)
		}
	}
}

// layered is the repository with a quarantine's objects on top: reads look in the quarantine
// first, writes go there.
type layered struct {
	storage.Storer
	incoming *filesystem.Storage
}

func (l layered) NewEncodedObject() plumbing.EncodedObject { return l.incoming.NewEncodedObject() }

func (l layered) SetEncodedObject(o plumbing.EncodedObject) (plumbing.Hash, error) {
	return l.incoming.SetEncodedObject(o)
}

func (l layered) EncodedObject(t plumbing.ObjectType, h plumbing.Hash) (plumbing.EncodedObject, error) {
	if o, err := l.incoming.EncodedObject(t, h); err == nil {
		return o, nil
	}
	return l.Storer.EncodedObject(t, h)
}

func (l layered) HasEncodedObject(h plumbing.Hash) error {
	if l.incoming.HasEncodedObject(h) == nil {
		return nil
	}
	return l.Storer.HasEncodedObject(h)
}

func (l layered) EncodedObjectSize(h plumbing.Hash) (int64, error) {
	if n, err := studiorepo.ObjectSize(l.incoming, h); err == nil {
		return n, nil
	}
	return studiorepo.ObjectSize(l.Storer, h)
}
