package gitreview

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// The environment's repository (docs/design/studio-repository.md#phase-5): the environment's
// settings as files, in <RepoDir>/<environment>/environment.git beside its teammates'
// repositories. Computers never reach it: the virtual remote at git.studio.internal serves a
// computer only its own teammate's repository (parse), and this one is served to the user alone,
// on Studio's own address with a credential only the host can read (ServeEnvironmentGit, which
// internal/api guards). A push is checked as a teammate's is, answered with its plan, and
// applied once main moved (EnvLanded).

// envRepoName is the environment repository's folder in the environment's.
const envRepoName = "environment.git"

// envRepoPath is the environment's repository.
func (s *Service) envRepoPath(envID string) string {
	return filepath.Join(s.RepoDir, envID, envRepoName)
}

// ErrNoEnvRepo is an environment whose settings don't live in a repository.
var ErrNoEnvRepo = errors.New("the environment's settings don't live in a repository; turn it on under Settings → Environment")

// EnsureEnvRepo creates the environment's repository with Studio's first commit, unless it has
// one, and brings the files Studio generates up to this version.
func (s *Service) EnsureEnvRepo(env store.Environment) error {
	if s.RepoDir == "" || env.ID == "" || filepath.Base(env.ID) != env.ID {
		return ErrNoEnvRepo
	}
	dir := s.envRepoPath(env.ID)
	unlock := s.lock(dir)
	defer unlock()
	return s.ensureEnvRepoLocked(env, dir)
}

func (s *Service) ensureEnvRepoLocked(env store.Environment, dir string) error {
	repo, err := studiorepo.InitEnvironment(dir, env.Name, time.Now())
	if err != nil {
		return err
	}
	defer closeRepo(repo)
	if h, err := studiorepo.UpgradeEnvironment(repo, env.Name, time.Now()); err != nil {
		s.Log.Warn("environment repository: upgrade", "environment", env.ID, "err", err)
	} else if !h.IsZero() {
		s.Log.Info("environment repository: upgraded", "environment", env.ID, "commit", h.String()[:10])
	}
	clearQuarantines(dir, time.Now())
	return nil
}

// ReadEnvRepo runs read on the environment's repository under its lock; one that was never
// made is ErrNoEnvRepo.
func (s *Service) ReadEnvRepo(envID string, read func(*git.Repository) error) error {
	if s.RepoDir == "" || envID == "" || filepath.Base(envID) != envID {
		return ErrNoEnvRepo
	}
	dir := s.envRepoPath(envID)
	unlock := s.lock(dir)
	defer unlock()
	repo, err := git.PlainOpen(dir)
	if errors.Is(err, git.ErrRepositoryNotExists) {
		return ErrNoEnvRepo
	}
	if err != nil {
		return err
	}
	defer closeRepo(repo)
	return read(repo)
}

// WriteEnvRepo runs write on the environment's repository under its lock, with commit, which
// makes commits on main through the environment's checks and moves main. The repository is made
// first if it isn't there.
func (s *Service) WriteEnvRepo(env store.Environment, write func(*git.Repository, studiorepo.CommitFunc) error) error {
	if s.RepoDir == "" || env.ID == "" || filepath.Base(env.ID) != env.ID {
		return ErrNoEnvRepo
	}
	dir := s.envRepoPath(env.ID)
	unlock := s.lock(dir)
	defer unlock()
	if err := s.ensureEnvRepoLocked(env, dir); err != nil {
		return err
	}
	repo, err := git.PlainOpen(dir)
	if err != nil {
		return err
	}
	defer closeRepo(repo)
	main := plumbing.NewBranchReferenceName(studiorepo.Branch)
	return write(repo, func(req studiorepo.CommitRequest) (plumbing.Hash, error) {
		req.Environment = true
		return studiorepo.CommitChecked(repo, req, func(new, old plumbing.Hash) error { return setStudioRef(dir, repo, main, new, old) })
	})
}

// envRepoOn reports whether the environment's settings live in its repository.
func (s *Service) envRepoOn(ctx context.Context, envID string) bool {
	if s.RepoDir == "" {
		return false
	}
	env, err := s.Store.Environment(ctx, envID)
	return err == nil && env.SettingsStorage == store.SettingsInRepository
}

// ServeEnvironmentGit serves git's smart HTTP for the environment's repository to the user:
// rest is what follows the repository in the path (info/refs, git-upload-pack or
// git-receive-pack). The caller has checked that the request is the user's, on the host.
func (s *Service) ServeEnvironmentGit(w http.ResponseWriter, r *http.Request, envID, rest string) {
	env, err := s.Store.Environment(r.Context(), envID)
	if err != nil {
		refuse(w, http.StatusNotFound, "Sandbox Studio has no such environment.")
		return
	}
	if env.SettingsStorage != store.SettingsInRepository {
		refuse(w, http.StatusNotFound, "This environment's settings don't live in a repository: turn it on in Studio under Settings → Environment.")
		return
	}
	t := target{}
	switch {
	case rest == "info/refs" && r.Method == http.MethodGet:
		t.op, t.service = "info/refs", r.URL.Query().Get("service")
		if !services[t.service] {
			refuse(w, http.StatusForbidden, "Only smart HTTP is supported.")
			return
		}
	case services[rest] && r.Method == http.MethodPost:
		t.op, t.service = rest, rest
	default:
		refuse(w, http.StatusNotFound, "Not a git smart HTTP request.")
		return
	}
	if err := s.EnsureEnvRepo(env); err != nil {
		s.Log.Error("environment repository", "environment", env.ID, "err", err)
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not open the environment's repository.")
		return
	}
	dir := s.envRepoPath(env.ID)
	if t.service == "git-upload-pack" {
		s.uploadPackDir(w, r, t, dir)
		return
	}
	unlock := s.lock(dir)
	defer unlock()
	// Moved back to the database while the request waited for the lock: no push lands.
	if env, err = s.Store.Environment(r.Context(), envID); err != nil || env.SettingsStorage != store.SettingsInRepository {
		refuse(w, http.StatusNotFound, "This environment's settings moved back to the database.")
		return
	}
	repo, err := git.PlainOpen(dir)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not open the environment's repository.")
		return
	}
	defer closeRepo(repo)
	if t.op == "info/refs" {
		s.advertiseStudio(w, repo)
		return
	}
	s.receiveEnvironment(w, r, env, dir, repo)
}

// receiveEnvironment takes the user's push into the environment's repository, under its lock:
// main only, checked with the environment's checks, answered with its plan, and applied.
func (s *Service) receiveEnvironment(w http.ResponseWriter, r *http.Request, env store.Environment, dir string, repo *git.Repository) {
	q, err := newQuarantine(dir)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not take the push.")
		return
	}
	defer q.remove()
	req, opts, ok := s.readPush(w, r, target{}, q.incoming)
	if !ok {
		return
	}
	statuses := make([]string, len(req.Commands))
	if len(opts) > 0 {
		for i := range statuses {
			statuses[i] = "push option refused"
		}
		s.reply(w, req, "ok", statuses, []string{"Sandbox Studio: push refused: the environment's repository takes no push options"})
		return
	}
	work, err := git.Open(layered{Storer: repo.Storer, incoming: q.incoming}, nil)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the environment's repository.")
		return
	}
	refs, err := mirrorRefs(repo)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the environment's repository.")
		return
	}
	var messages []string
	var update *studioUpdate
	refused := false
	for i, cmd := range req.Commands {
		u, lines, err := s.envCommand(work, refs, cmd.Name, cmd.Old, cmd.New)
		messages = append(messages, lines...)
		if err != nil {
			statuses[i], refused = err.Error(), true
			continue
		}
		if u != nil {
			update = u
		}
	}
	if refused {
		for i := range statuses {
			if statuses[i] == "" {
				statuses[i] = "atomic push failed: another branch of the push was refused"
			}
		}
		s.reply(w, req, "ok", statuses, messages)
		return
	}
	if update == nil {
		s.reply(w, req, "ok", statuses, messages)
		return
	}
	if err := s.landStudio(q, dir, repo, []studioUpdate{*update}); err != nil {
		s.Log.Error("environment repository: land a push", "environment", env.ID, "err", err)
		for i := range statuses {
			statuses[i] = "internal error: Studio could not store the push"
		}
		s.reply(w, req, "ok", statuses, []string{"Sandbox Studio: the push passed its checks, but Studio could not store it; push again."})
		return
	}
	if s.EnvLanded != nil {
		fresh, err := git.PlainOpen(dir)
		if err == nil {
			ctx := studiorepo.WithLanding(context.WithoutCancel(r.Context()), studiorepo.Landing{By: studiorepo.ByUser, From: update.old})
			a, lerr := s.EnvLanded(ctx, env, fresh)
			closeRepo(fresh)
			switch {
			case lerr != nil && len(a.Pending) == 0:
				messages = append(messages, "Sandbox Studio: main moved, but Studio could not apply it yet: "+lerr.Error()+". It tries again with the next change and at start.")
			case len(a.Pending) > 0:
				messages = append(messages, fmt.Sprintf("Sandbox Studio: applied, but for %s: %s. Studio tries %s again with every change and at start.",
					strings.Join(a.Pending, ", "), a.Problem, map[bool]string{true: "it", false: "them"}[len(a.Pending) == 1]))
			default:
				messages = append(messages, "Sandbox Studio: applied.")
			}
		}
	}
	s.reply(w, req, "ok", statuses, messages)
}

// envCommand checks one ref update of a push to the environment's repository and returns where
// main goes, with the answer's lines: the problems, or the plan.
func (s *Service) envCommand(work *git.Repository, refs map[plumbing.ReferenceName]plumbing.Hash, name plumbing.ReferenceName, old, new plumbing.Hash) (*studioUpdate, []string, error) {
	fail := func(msg string) (*studioUpdate, []string, error) {
		return nil, []string{"Sandbox Studio: push refused: " + msg}, refusal(msg)
	}
	if name != plumbing.NewBranchReferenceName(studiorepo.Branch) {
		return fail("the environment's repository has main alone; push to main")
	}
	if new.IsZero() {
		return fail("main is never deleted")
	}
	current := refs[name]
	if !old.IsZero() && old != current {
		return fail("stale info: main moved; git pull --rebase, then push again")
	}
	pushed, err := work.CommitObject(new)
	if err != nil {
		return fail("missing objects: the pushed commit was not received")
	}
	var in studiorepo.Input
	tip := new
	switch {
	case current == new:
		return nil, []string{"Sandbox Studio: main has these commits already"}, nil
	case current.IsZero():
		return fail("Studio's repository has no main; open it in Studio first")
	default:
		cur, cerr := work.CommitObject(current)
		if cerr != nil {
			return fail("internal error: main's commit is missing")
		}
		if ok, _ := pushed.IsAncestor(cur); ok {
			return nil, []string{"Sandbox Studio: main has these commits already"}, nil
		}
		if ok, _ := cur.IsAncestor(pushed); ok {
			in, err = studiorepo.PushInput(work, studiorepo.Branch, current, new, nil)
			break
		}
		m, merr := studiorepo.MergeTrees(work, current, new)
		if merr != nil {
			return fail("main and the push share no single commit; git pull --rebase, then push again")
		}
		if len(m.Overlap) > 0 {
			return nil, []string{fmt.Sprintf("Sandbox Studio: push refused: main has %s by %s that change files you change too: %s",
				studiorepo.Plural(len(m.Since), "newer commit", "newer commits"), studiorepo.Who(m.Since), strings.Join(m.Overlap, ", ")),
				"git pull --rebase, then push again."}, refusal("fetch first")
		}
		if in, err = studiorepo.MergeInput(work, studiorepo.Branch, current, new, m.Tree, nil); err != nil {
			break
		}
		if tip, err = studiorepo.MergeCommit(work, current, new, m.Tree, studioSig(),
			"Merge the user's push into main\n\nmain had "+studiorepo.Plural(len(m.Since), "newer commit", "newer commits")+" by "+studiorepo.Who(m.Since)+" that change other files."); err != nil {
			return fail("internal error: Studio could not merge the push")
		}
	}
	if err != nil {
		return fail("Studio could not read the push: " + err.Error())
	}
	in.Environment, in.Gated = true, true
	// Only Studio commits as Studio, and Studio Memory never here.
	in.Reserved = []string{studiorepo.Studio.Email, studiorepo.Memory.Email}
	ds := studiorepo.Check(in)
	if studiorepo.Errors(ds) > 0 {
		lines := []string{fmt.Sprintf("Sandbox Studio: push to main refused, %s", studiorepo.Plural(studiorepo.Errors(ds), "problem", "problems"))}
		for _, d := range ds {
			lines = append(lines, d.String())
		}
		return nil, append(lines, "Fix these and push again."), refusal("refused by Studio's checks")
	}
	lines := []string{"Sandbox Studio: main updated; the plan:"}
	plan := EnvPlan(in.Final)
	if len(plan) == 0 {
		lines = append(lines, "  nothing changes in Studio")
	}
	for _, it := range plan {
		mark := ""
		if it.Relaxes {
			mark = studiorepo.RelaxedMark
		}
		lines = append(lines, "  "+it.Path+": "+it.Text+mark)
	}
	for _, d := range ds {
		lines = append(lines, d.String())
	}
	return &studioUpdate{name: name, old: current, new: tip, pushed: new}, lines, nil
}

// EnvPlan is what changes do in Studio, file by file.
func EnvPlan(changes []studiorepo.Change) []studiorepo.PlanItem {
	var out []studiorepo.PlanItem
	for _, ch := range changes {
		if !studiorepo.EnvLands(ch.Path) {
			continue
		}
		var new []byte
		if !ch.Deleted {
			new = ch.New
		}
		items, _ := studiorepo.PlanFile(ch.Path, ch.Old, new)
		out = append(out, items...)
	}
	return out
}

// --- copies in the teammates' repositories ----------------------------------------------

// WriteEnvCopies commits files, the copies of the environment's files tm may read by their path
// in its repository (nil removes one), as Studio, naming the environment's commit they came
// from. A copy keeps the comments the teammate signed in it. Nothing to change commits nothing.
func (s *Service) WriteEnvCopies(tm store.Teammate, files map[string][]byte, from string) (plumbing.Hash, error) {
	var out plumbing.Hash
	err := s.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		tree, err := mainTreeOf(repo)
		if err != nil {
			return err
		}
		write := map[string][]byte{}
		var paths []string
		for p, content := range files {
			if content != nil {
				if f, err := tree.File(p); err == nil {
					if old, err := f.Contents(); err == nil {
						content = studiorepo.CarryComments([]byte(old), content)
					}
				}
			}
			write[p] = content
			paths = append(paths, p)
		}
		slices.Sort(paths)
		sig := studioSig()
		short := from
		if len(short) > 10 {
			short = short[:10]
		}
		msg := "Copy the environment's files at " + short + "\n\n" + strings.Join(paths, ", ")
		h, err := commit(studiorepo.CommitRequest{Files: write, Author: sig, Message: msg, Generated: true,
			Trailers: [][2]string{{"From", from}}, Settings: settingsInRepository(tm), Gated: true})
		out = h
		return err
	})
	if errors.Is(err, ErrNoStudioRepo) {
		return plumbing.ZeroHash, nil
	}
	return out, err
}

// ReadStudioFiles reads the files of tm's main that match keep, by path.
func (s *Service) ReadStudioFiles(tm store.Teammate, keep func(string) bool) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := s.ReadStudioRepo(tm, func(repo *git.Repository) error {
		tree, err := mainTreeOf(repo)
		if err != nil {
			return err
		}
		return tree.Files().ForEach(func(f *object.File) error {
			if !keep(f.Name) {
				return nil
			}
			c, err := f.Contents()
			if err != nil {
				return err
			}
			out[f.Name] = []byte(c)
			return nil
		})
	})
	if errors.Is(err, ErrNoStudioRepo) {
		return out, nil
	}
	return out, err
}
