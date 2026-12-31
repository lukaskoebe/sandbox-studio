package gitreview

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// The copy of an environment's Studio repositories off this computer
// (docs/design/studio-repository.md#a-copy-off-this-computer): main of the environment's
// repository and of each teammate's, pushed to a branch each of one private repository on one of
// the environment's forges, with the credential Studio has for it. One way, and never by force:
// a branch that holds commits Studio doesn't have is left as it is, and the user is told.
//
// The copy holds what computers may not read, the environment's settings and the other teammates'
// memory, so no computer reaches it through Studio (isCopy).

const (
	copyEvery   = time.Minute     // how often Studio looks for changes to copy
	copyTimeout = 5 * time.Minute // one branch's push
	// After a failure Studio waits before it tries again, twice as long each time.
	copyRetryMin = 5 * time.Minute
	copyRetryMax = time.Hour
	// copyFailing is how long a copy fails before the doctor says so.
	copyFailing = time.Hour

	copyEnvBranch      = "environment"
	copyTeammatePrefix = "teammate/"

	copyRefusal = "This repository holds the user's copy of the Studio repositories, which computers don't reach."
)

// ErrCopyRefused is a repository Studio won't copy to as asked; the user can change that.
var ErrCopyRefused = errors.New("no copy goes there")

// errCopyMoved is a branch of the copy with commits Studio doesn't have.
var errCopyMoved = errors.New("holds commits this Studio doesn't have, such as another Studio's or an edit made there. " +
	"Studio never overwrites them: move or delete the branch there, or choose another repository")

// copyState is what the copies keep in memory.
type copyState struct {
	run   sync.Mutex // one round at a time
	mu    sync.Mutex
	retry map[string]copyRetry // environment/source
	kick  chan struct{}
}

type copyRetry struct {
	at    time.Time
	delay time.Duration
}

func (s *Service) copies() *copyState {
	s.copyOnce.Do(func() {
		s.httpClient()
		s.copy = &copyState{retry: map[string]copyRetry{}, kick: make(chan struct{}, 1)}
	})
	return s.copy
}

// CopyStatus is an environment's copy as the user sees it.
type CopyStatus struct {
	ForgeID      string       `json:"forgeId" doc:"The forge the copy is on; empty without a copy"`
	Forge        string       `json:"forge" doc:"Its name"`
	Repository   string       `json:"repository" doc:"The repository there"`
	Repositories []CopyBranch `json:"repositories" nullable:"false" doc:"What is copied: the environment's repository, if its settings live in one, and each teammate's"`
}

// CopyBranch is one repository's place in the copy.
type CopyBranch struct {
	TeammateID   string     `json:"teammateId,omitempty" doc:"Empty for the environment's own repository"`
	Name         string     `json:"name" doc:"The environment's or the teammate's name"`
	Setup        bool       `json:"setup,omitempty" doc:"What sets the environment up again: the teammates' names and agents, the providers, the names of the secrets"`
	Branch       string     `json:"branch,omitempty" doc:"The branch it is copied to, once it was"`
	Commit       string     `json:"commit,omitempty" doc:"The commit last copied"`
	PushedAt     *time.Time `json:"pushedAt,omitempty"`
	Pending      bool       `json:"pending" doc:"It changed since it was last copied"`
	Error        string     `json:"error,omitempty" doc:"Why the last try failed"`
	FailingSince *time.Time `json:"failingSince,omitempty"`
}

// copySource is a repository that belongs in the copy, and its main.
type copySource struct {
	id, name, dir string // id is the teammate's; empty for the environment's own
	main          plumbing.Hash
}

// copySources are the repositories of env that the copy holds: the environment's while its
// settings live there, and those of the teammates that have theirs on.
func (s *Service) copySources(ctx context.Context, env store.Environment) ([]copySource, error) {
	var out []copySource
	add := func(id, name, dir string) error {
		main, err := s.mainOf(dir)
		if errors.Is(err, git.ErrRepositoryNotExists) || errors.Is(err, plumbing.ErrReferenceNotFound) {
			return nil // not made yet
		}
		if err != nil {
			return err
		}
		out = append(out, copySource{id: id, name: name, dir: dir, main: main})
		return nil
	}
	if env.SettingsStorage == store.SettingsInRepository {
		if err := add("", env.Name, s.envRepoPath(env.ID)); err != nil {
			return nil, err
		}
	}
	tms, err := s.Store.Teammates(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	for _, tm := range tms {
		if !tm.StudioRepo {
			continue
		}
		if err := add(tm.ID, tm.Name, s.studioRepoPath(env.ID, tm.ID)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// mainOf is the commit main of the repository at dir is on.
func (s *Service) mainOf(dir string) (plumbing.Hash, error) {
	unlock := s.lock(dir)
	defer unlock()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	defer closeRepo(repo)
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return ref.Hash(), nil
}

// RepositoryCopy is the environment's copy and what of it is up to date.
func (s *Service) RepositoryCopy(ctx context.Context, envID string) (CopyStatus, error) {
	out := CopyStatus{Repositories: []CopyBranch{}}
	env, err := s.Store.Environment(ctx, envID)
	if err != nil || s.RepoDir == "" {
		return out, err
	}
	sources, err := s.copySources(ctx, env)
	if err != nil {
		return out, err
	}
	branches := map[string]store.RepoCopyBranch{}
	c, err := s.Store.RepoCopy(ctx, envID)
	switch {
	case err == nil:
		f, err := s.Store.Forge(ctx, envID, c.ForgeID)
		if err != nil {
			return out, err
		}
		out.ForgeID, out.Forge, out.Repository = f.ID, f.Name, c.Repository
		if branches, err = s.Store.RepoCopyBranches(ctx, envID); err != nil {
			return out, err
		}
	case !errors.Is(err, store.ErrNotFound):
		return out, err
	}
	for _, src := range sources {
		b := branches[src.id]
		out.Repositories = append(out.Repositories, CopyBranch{TeammateID: src.id, Name: src.name, Branch: b.Branch, Commit: b.Commit,
			PushedAt: b.PushedAt, Pending: b.Commit != src.main.String(), Error: b.Error, FailingSince: b.FailingSince})
	}
	if b, ok := branches[copySetupSource]; ok && s.CopySetup != nil {
		out.Repositories = append(out.Repositories, CopyBranch{Setup: true, Name: copySetupBranch, Branch: b.Branch, Commit: b.Commit,
			PushedAt: b.PushedAt, Error: b.Error, FailingSince: b.FailingSince})
	}
	return out, nil
}

// SetRepositoryCopy sends the environment's copy to repository on f, after a look at it: Studio's
// credential may push there, nobody else may read it as far as the forge says, and it isn't
// another Studio's copy. private is the user's word that it is private, for a forge that can't
// be asked. The first push follows in the background.
func (s *Service) SetRepositoryCopy(ctx context.Context, envID, forgeID, repository string, private bool) error {
	if s.RepoDir == "" {
		return fmt.Errorf("%w: this Studio keeps no repositories", ErrCopyRefused)
	}
	env, err := s.Store.Environment(ctx, envID)
	if err != nil {
		return err
	}
	f, err := s.Store.Forge(ctx, envID, forgeID)
	if err != nil {
		return err
	}
	t, err := s.copyTarget(f, repository)
	if err != nil {
		return err
	}
	st := s.copies()
	st.run.Lock()
	defer st.run.Unlock()
	known, err := s.checkCopyPrivate(ctx, t)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCopyRefused, err)
	}
	if !known && !private {
		return fmt.Errorf("%w: %s can't be asked whether %s is private; confirm that nobody else reads it", ErrCopyRefused, f.Name, t.path())
	}
	if err := s.checkCopyRemote(ctx, t, env); err != nil {
		return fmt.Errorf("%w: %w", ErrCopyRefused, err)
	}
	if err := s.Store.SetRepoCopy(ctx, store.RepoCopy{EnvironmentID: envID, ForgeID: f.ID, Repository: t.path()}); err != nil {
		return err
	}
	st.forget(envID)
	select {
	case st.kick <- struct{}{}:
	default:
	}
	return nil
}

func (s *Service) copyTarget(f store.Forge, repository string) (target, error) {
	owner, repo, ok := splitPath(strings.Trim(repository, "/"))
	if !ok || badOwner(f.Kind, owner) {
		return target{}, fmt.Errorf("%w: %q is not a repository path on %s", ErrCopyRefused, repository, f.Name)
	}
	return target{forge: f, owner: owner, repo: repo, deny: s.protected()}, nil
}

// checkCopyRemote asks for the refs of t as a push does: a credential that may only read is
// refused there, and an environment branch with commits this Studio doesn't have is another
// environment's copy.
func (s *Service) checkCopyRemote(ctx context.Context, t target, env store.Environment) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	token, err := s.token(ctx, t.forge)
	if err != nil {
		return fmt.Errorf("the forge's credential: %w", err)
	}
	rm, err := s.remote(t, token)
	if err != nil {
		return err
	}
	sess, err := rm.tr.NewReceivePackSession(rm.ep, rm.auth)
	if err != nil {
		return copyError(rm, t, err)
	}
	defer sess.Close()
	ar, err := sess.AdvertisedReferencesContext(ctx)
	if err != nil {
		return copyError(rm, t, err)
	}
	there := ar.References[plumbing.NewBranchReferenceName(copyEnvBranch).String()]
	if there.IsZero() || env.SettingsStorage != store.SettingsInRepository {
		return nil
	}
	return s.ReadEnvRepo(env.ID, func(repo *git.Repository) error {
		if repo.Storer.HasEncodedObject(there) != nil {
			return fmt.Errorf("the branch %s of %s %w", copyEnvBranch, t.path(), errCopyMoved)
		}
		return nil
	})
}

// copyError is err as the user reads it: without the credential, and with what to do about a
// refusal.
func copyError(rm *remote, t target, err error) error {
	return errors.New(strings.ReplaceAll(rm.hide(pushRefusal(err, t.path()).Error()), ", then push again", ""))
}

// checkCopyPrivate asks the forge who may read t: known is false when it can't be asked, and a
// repository others may read is an error. A folder on this computer is as private as it is.
func (s *Service) checkCopyPrivate(ctx context.Context, t target) (known bool, err error) {
	if t.forge.Kind == KindLocal {
		return true, nil
	}
	api, ok := apiForge(t.forge)
	if !ok {
		return false, nil
	}
	ad, err := adapter(api, s.httpClient())
	if err != nil {
		return false, err
	}
	v, ok := ad.(interface {
		Private(ctx context.Context, token, owner, repo string) (bool, error)
	})
	if !ok {
		return false, nil
	}
	token, err := s.token(ctx, api)
	if err != nil {
		return false, fmt.Errorf("the forge's token: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	private, err := v.Private(ctx, token, t.owner, t.repo)
	if err != nil {
		return false, fmt.Errorf("asking %s who may read %s: %s", t.forge.Name, t.path(), mask(err.Error(), token))
	}
	if !private {
		return true, fmt.Errorf("%s isn't private on %s, and the copy holds your hosts, the teammates' memory and their work; make it private, or choose another", t.path(), t.forge.Name)
	}
	return true, nil
}

// Private reports whether only people given access read the repository.
func (f *Forgejo) Private(ctx context.Context, token, owner, repo string) (bool, error) {
	var r struct {
		Private bool `json:"private"`
	}
	err := f.call(ctx, token, http.MethodGet, "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(repo), nil, &r)
	return r.Private, err
}

// Private reports whether only people given access read the repository: one that is internal, to
// a company's members, isn't.
func (g *GitHub) Private(ctx context.Context, token, owner, repo string) (bool, error) {
	var r struct {
		Private    bool   `json:"private"`
		Visibility string `json:"visibility"`
	}
	_, err := g.call(ctx, token, http.MethodGet, "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(repo), nil, &r)
	return r.Private && (r.Visibility == "" || r.Visibility == "private"), err
}

// Private reports whether only people given access read the project.
func (g *GitLab) Private(ctx context.Context, token, owner, repo string) (bool, error) {
	var p struct {
		Visibility string `json:"visibility"`
	}
	err := g.call(ctx, token, http.MethodGet, "/projects/"+gitlabProject(owner, repo), nil, &p)
	return p.Visibility == "private", err
}

// StopRepositoryCopy ends the environment's copy; what is there stays.
func (s *Service) StopRepositoryCopy(ctx context.Context, envID string) error {
	st := s.copies()
	st.run.Lock() // a push under way ends first
	defer st.run.Unlock()
	st.forget(envID)
	return s.Store.DeleteRepoCopy(ctx, envID)
}

// CopyRepositoriesNow copies what changed at once, also what failed a moment ago, and looks at
// the forge for the others too: a branch deleted there comes back.
func (s *Service) CopyRepositoriesNow(ctx context.Context, envID string) error {
	c, err := s.Store.RepoCopy(ctx, envID)
	if err != nil {
		return err
	}
	s.copies().forget(envID)
	return s.copyEnvironment(ctx, c, true)
}

// RunRepositoryCopies copies what changed, within a minute or so, until ctx ends.
func (s *Service) RunRepositoryCopies(ctx context.Context) {
	if s.RepoDir == "" {
		return
	}
	st := s.copies()
	tick := time.NewTicker(copyEvery)
	defer tick.Stop()
	for {
		cs, err := s.Store.RepoCopies(ctx)
		if err != nil && ctx.Err() == nil {
			s.Log.Warn("copy of the Studio repositories", "err", err)
		}
		for _, c := range cs {
			if err := s.copyEnvironment(ctx, c, false); err != nil && ctx.Err() == nil {
				s.Log.Warn("copy of the Studio repositories", "environment", c.EnvironmentID, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-st.kick:
		}
	}
}

func (st *copyState) forget(envID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for k := range st.retry {
		if strings.HasPrefix(k, envID+"/") {
			delete(st.retry, k)
		}
	}
}

func (st *copyState) waits(key string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return time.Now().Before(st.retry[key].at)
}

func (st *copyState) done(key string, failed bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !failed {
		delete(st.retry, key)
		return
	}
	d := min(max(2*st.retry[key].delay, copyRetryMin), copyRetryMax)
	st.retry[key] = copyRetry{at: time.Now().Add(d), delay: d}
}

// copyEnvironment pushes the repositories of c's environment that changed since they were last
// copied, or with all every one that isn't there as it is here. What fails is recorded on its branch; only what Studio itself couldn't do is returned.
func (s *Service) copyEnvironment(ctx context.Context, c store.RepoCopy, all bool) error {
	st := s.copies()
	st.run.Lock()
	defer st.run.Unlock()
	// The copy may have ended or moved while another round ran.
	if now, err := s.Store.RepoCopy(ctx, c.EnvironmentID); errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	} else if now.ForgeID != c.ForgeID || now.Repository != c.Repository {
		c = now
	}
	env, err := s.Store.Environment(ctx, c.EnvironmentID)
	if err != nil {
		return err
	}
	sources, err := s.copySources(ctx, env)
	if err != nil {
		return err
	}
	branches, err := s.Store.RepoCopyBranches(ctx, c.EnvironmentID)
	if err != nil {
		return err
	}
	var t target
	var ready bool  // t was looked at in this round
	var unfit error // why nothing goes to t
	if s.CopySetup != nil && len(sources) > 0 {
		sources = append(sources, copySource{id: copySetupSource}) // last: it names the others' branches
	}
	for _, src := range sources {
		key := c.EnvironmentID + "/" + src.id
		b, known := branches[src.id]
		var broken error // why it can't be copied, whatever the forge says
		if src.id == copySetupSource {
			src, broken = s.setupSource(ctx, c.EnvironmentID, branches)
		}
		if !all && b.Commit == src.main.String() && b.Error == "" || st.waits(key) {
			continue
		}
		if !ready {
			ready = true
			f, err := s.Store.Forge(ctx, c.EnvironmentID, c.ForgeID)
			if err != nil {
				return err
			}
			if t, unfit = s.copyTarget(f, c.Repository); unfit == nil {
				_, unfit = s.checkCopyPrivate(ctx, t)
			}
		}
		if !known {
			b = store.RepoCopyBranch{Source: src.id, Branch: copyBranchName(src, branches, 1)}
		}
		err := broken
		if err == nil {
			err = unfit
		}
		if err == nil {
			err = s.pushCopy(ctx, t, src, b.Branch)
			// A new teammate whose name one before it had: the branch is that one's.
			for n := 2; errors.Is(err, errCopyMoved) && b.Commit == "" && src.id != "" && src.id != copySetupSource && n < 10; n++ {
				b.Branch = copyBranchName(src, branches, n)
				err = s.pushCopy(ctx, t, src, b.Branch)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err() // Studio stops: no failure of the forge's
		}
		if err != nil {
			s.Log.Warn("copy of a Studio repository", "environment", c.EnvironmentID, "branch", b.Branch, "err", err)
			st.done(key, true)
			if err := s.Store.RepoCopyFailed(ctx, c, b, err.Error()); err != nil {
				return err
			}
		} else {
			st.done(key, false)
			b.Commit = src.main.String()
			if err := s.Store.RepoCopyPushed(ctx, c, b); err != nil {
				return err
			}
		}
		branches[src.id] = b
	}
	return nil
}

// copyBranchName is the branch a repository goes to, a teammate's after its name when it is
// first copied: it stays when the teammate is renamed. from is the number to start at when
// another took the name.
func copyBranchName(src copySource, taken map[string]store.RepoCopyBranch, from int) string {
	if src.id == "" {
		return copyEnvBranch
	}
	if src.id == copySetupSource {
		return copySetupBranch
	}
	base := copyTeammatePrefix + teammates.Slug(src.name)
	if base == copyTeammatePrefix {
		base += "unnamed"
	}
	for n := from; ; n++ {
		name := base
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		free := true
		for id, b := range taken {
			free = free && (id == src.id || b.Branch != name)
		}
		if free {
			return name
		}
	}
}

// pushCopy moves branch of t to src's main, if it is behind it.
func (s *Service) pushCopy(ctx context.Context, t target, src copySource, branch string) error {
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	token, err := s.token(ctx, t.forge)
	if err != nil {
		return fmt.Errorf("the forge's credential: %w", err)
	}
	rm, err := s.remote(t, token)
	if err != nil {
		return err
	}
	// Without the repository's lock: main's commit was read under it, and objects only come.
	repo, err := git.PlainOpen(src.dir)
	if err != nil {
		return err
	}
	defer closeRepo(repo)
	sess, err := rm.tr.NewReceivePackSession(rm.ep, rm.auth)
	if err != nil {
		return copyError(rm, t, err)
	}
	defer sess.Close()
	ar, err := sess.AdvertisedReferencesContext(ctx)
	if err != nil {
		return copyError(rm, t, err)
	}
	name := plumbing.NewBranchReferenceName(branch)
	there := ar.References[name.String()]
	if there == src.main {
		return nil
	}
	if !there.IsZero() {
		ok := false
		if old, err := repo.CommitObject(there); err == nil {
			main, err := repo.CommitObject(src.main)
			if err != nil {
				return err
			}
			if ok, err = old.IsAncestor(main); err != nil {
				return err
			}
		}
		if !ok {
			return fmt.Errorf("the branch %s %w", branch, errCopyMoved)
		}
	}
	var ignore []plumbing.Hash
	for _, h := range ar.References {
		if repo.Storer.HasEncodedObject(h) == nil {
			ignore = append(ignore, h)
		}
	}
	if _, err := send(ctx, sess, ar, repo, name, there, src.main, ignore); err != nil {
		return copyError(rm, t, err)
	}
	return nil
}

// isCopy reports whether path on f is a copy of Studio repositories, of any environment and
// through any forge that leads there. When Studio can't tell, it is.
func (s *Service) isCopy(ctx context.Context, f store.Forge, path string) bool {
	cs, err := s.Store.RepoCopies(ctx)
	if err != nil {
		s.Log.Error("git remote: copies", "err", err)
		return true
	}
	if len(cs) == 0 {
		return false
	}
	asked := map[string]bool{}
	for _, p := range s.places(f, path) {
		asked[p] = true
	}
	for _, c := range cs {
		cf, err := s.Store.Forge(ctx, c.EnvironmentID, c.ForgeID)
		if err != nil {
			s.Log.Error("git remote: a copy's forge", "err", err)
			return true
		}
		for _, p := range s.places(cf, c.Repository) {
			if asked[p] {
				return true
			}
		}
	}
	return false
}

// places are where path on f is, comparable between forges: a folder, or a host and a path,
// whether over SSH, HTTPS or the API.
func (s *Service) places(f store.Forge, path string) []string {
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if f.Kind == KindLocal {
		dir := filepath.Join(f.BaseURL, filepath.FromSlash(path))
		if owner, repo, ok := splitPath(path); ok {
			if d, err := localRepo(target{forge: f, owner: owner, repo: repo, deny: s.protected()}); err == nil {
				dir = d
			}
		}
		return []string{"file:" + strings.TrimSuffix(strings.ToLower(dir), ".git")}
	}
	var out []string
	for _, raw := range []string{f.BaseURL, f.APIURL} {
		u, err := url.Parse(raw)
		if raw == "" || err != nil {
			continue
		}
		host := strings.ToLower(u.Hostname())
		switch host { // the forges' names for SSH over port 443
		case "ssh.github.com":
			host = "github.com"
		case "altssh.gitlab.com":
			host = "gitlab.com"
		}
		out = append(out, host+strings.ToLower(strings.TrimSuffix(u.Path, "/")+"/"+path))
	}
	return out
}

// CopyChecks are the doctor's: a copy that has failed for a while.
func (s *Service) CopyChecks(ctx context.Context) []doctor.Check {
	cs, err := s.Store.RepoCopies(ctx)
	if err != nil || len(cs) == 0 {
		return nil
	}
	c := doctor.Check{ID: "repository-copies", Name: "Copy of the Studio repositories", Status: doctor.OK, Message: "Up to date, or on its way."}
	for _, rc := range cs {
		bs, err := s.Store.RepoCopyBranches(ctx, rc.EnvironmentID)
		if err != nil {
			continue
		}
		for _, b := range bs {
			if b.FailingSince != nil && time.Since(*b.FailingSince) > copyFailing {
				c.Status = doctor.Warn
				c.Message = fmt.Sprintf("%s hasn't been copied to %s since %s: %s", b.Branch, rc.Repository, b.FailingSince.Format("2006-01-02 15:04"), b.Error)
				c.Fix = "Settings → Name and file → A copy elsewhere says what each one waits for."
				return []doctor.Check{c}
			}
		}
	}
	return []doctor.Check{c}
}
