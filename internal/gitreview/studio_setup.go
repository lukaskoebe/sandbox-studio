package gitreview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/revlist"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Setting an environment up again from its copy (docs/design/studio-repository.md#start-from-the-copy).
// The repositories don't say everything: a teammate's name, picture and agent, the providers and
// the rules no file keeps are Studio's own. The copy has them on a branch of its own, setup, as
// one file that internal/api writes and reads (CopySetup). A Studio reads the whole copy into a
// folder first (FetchCopy) and then makes each repository from its branch (CopyFetch.Place).

const (
	copySetupBranch = "setup"
	// copySetupSource is the branch's source in repo_copy_branches, where the others have a
	// teammate's ID or nothing.
	copySetupSource = "setup"
	copySetupRepo   = "setup.git"
	copySetupFile   = "studio.json"
	maxCopySetup    = 8 << 20
	copyFetchDir    = ".setup-"
)

const copySetupReadme = `# What sets the environment up again

studio.json is Studio's: the teammates' names and agents, the providers, the network rules that
have no file, the names of the secrets, and which branch is whose. No key and no secret's value.
A Studio reads it under Settings → Name and file → Set up from a copy. Studio writes this branch;
an edit here stops the copy.
`

// setupSource brings the setup branch's repository up to date and is its source. branches are
// the branches the others went to, by source.
func (s *Service) setupSource(ctx context.Context, envID string, branches map[string]store.RepoCopyBranch) (copySource, error) {
	src := copySource{id: copySetupSource, name: copySetupBranch, dir: filepath.Join(s.RepoDir, envID, copySetupRepo)}
	by := map[string]string{}
	for id, b := range branches {
		if id != copySetupSource && b.Commit != "" {
			by[id] = b.Branch
		}
	}
	content, err := s.CopySetup(ctx, envID, by)
	if err != nil {
		return src, err
	}
	if ds := studiorepo.CheckSecretText(copySetupFile, content); len(ds) > 0 {
		return src, fmt.Errorf("a proxy rule, a template or a teammate's instructions hold what looks like a credential (%s). Use a secret there instead: a copy never holds one", ds[0].Message)
	}
	unlock := s.lock(src.dir)
	defer unlock()
	repo, err := git.PlainOpen(src.dir)
	if errors.Is(err, git.ErrRepositoryNotExists) {
		repo, err = newBare(src.dir)
	}
	if err != nil {
		return src, err
	}
	defer closeRepo(repo)
	name := plumbing.NewBranchReferenceName(studiorepo.Branch)
	var parent plumbing.Hash
	if ref, err := repo.Reference(name, true); err == nil {
		parent = ref.Hash()
		c, err := repo.CommitObject(parent)
		if err != nil {
			return src, err
		}
		if f, err := c.File(copySetupFile); err == nil && f.Hash == plumbing.ComputeHash(plumbing.BlobObject, content) {
			src.main = parent
			return src, nil
		}
	} else if !errors.Is(err, plumbing.ErrReferenceNotFound) {
		return src, err
	}
	sig := studiorepo.Studio
	sig.When = time.Now()
	h, err := studiorepo.CommitFiles(repo.Storer, parent, map[string][]byte{copySetupFile: content, "README.md": []byte(copySetupReadme)}, sig, "What sets the environment up again")
	if err != nil {
		return src, err
	}
	src.main = h
	return src, repo.Storer.SetReference(plumbing.NewHashReference(name, h))
}

// newBare makes an empty bare repository on Studio's branch.
func newBare(dir string) (*git.Repository, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	repo, err := git.PlainInit(dir, true)
	if err != nil {
		return nil, err
	}
	return repo, repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName(studiorepo.Branch)))
}

// CopyFetch is a copy read from a forge, in a folder until Close.
type CopyFetch struct {
	s    *Service
	dir  string
	repo *git.Repository
	// Where is the repository's path there, At when its newest commit was made.
	Where string
	At    time.Time
	// Environment is whether it holds the environment's repository; Teammates are the branches
	// of the teammates'.
	Environment bool
	Teammates   []string
	// Setup is the setup branch's file; nil in a copy an older Studio made.
	Setup []byte
}

// The branches of the environment's repository and of what sets it up, as CopyFetch takes them.
const (
	CopyEnvironmentBranch = copyEnvBranch
	CopySetupBranch       = copySetupBranch
)

// FetchCopy reads the copy in repository on one of envID's forges. It changes nothing there.
func (s *Service) FetchCopy(ctx context.Context, envID, forgeID, repository string) (*CopyFetch, error) {
	if s.RepoDir == "" {
		return nil, fmt.Errorf("%w: this Studio keeps no repositories", ErrCopyRefused)
	}
	f, err := s.Store.Forge(ctx, envID, forgeID)
	if err != nil {
		return nil, err
	}
	t, err := s.copyTarget(f, repository)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*copyTimeout)
	defer cancel()
	token, err := s.token(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("%w: the forge's credential: %w", ErrCopyRefused, err)
	}
	rm, err := s.remote(t, token)
	if err != nil {
		return nil, err
	}
	rm.whole = true
	s.clearFetches()
	if err := os.MkdirAll(s.RepoDir, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(s.RepoDir, copyFetchDir+"*")
	if err != nil {
		return nil, err
	}
	c := &CopyFetch{s: s, dir: dir, Where: t.path()}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()
	if c.repo, err = newBare(filepath.Join(dir, "copy.git")); err != nil {
		return nil, err
	}
	if err := s.fetchMirror(ctx, rm, c.repo); err != nil {
		return nil, fmt.Errorf("%w: reading %s: %s", ErrCopyRefused, t.path(), rm.hide(err.Error()))
	}
	refs, err := mirrorRefs(c.repo)
	if err != nil {
		return nil, err
	}
	for name, h := range refs {
		branch := name.Short()
		switch {
		case !name.IsBranch():
			continue
		case branch == copyEnvBranch:
			c.Environment = true
		case strings.HasPrefix(branch, copyTeammatePrefix):
			c.Teammates = append(c.Teammates, branch)
		case branch != copySetupBranch:
			continue
		}
		commit, err := c.repo.CommitObject(h)
		if err != nil {
			return nil, err
		}
		if commit.Committer.When.After(c.At) {
			c.At = commit.Committer.When
		}
		if branch == copySetupBranch {
			if c.Setup, err = c.File(branch, copySetupFile); err != nil {
				return nil, err
			}
			continue
		}
		tree, err := commit.Tree()
		if err != nil {
			return nil, err
		}
		known := studiorepo.SchemaVersion
		if branch == copyEnvBranch {
			known = studiorepo.EnvSchemaVersion
		}
		if v := studiorepo.LayoutOf(tree); v > known {
			return nil, fmt.Errorf("%w: a newer Studio made this copy; update this one first", ErrCopyRefused)
		}
	}
	slices.Sort(c.Teammates)
	if !c.Environment && len(c.Teammates) == 0 {
		return nil, fmt.Errorf("%w: %s holds no copy of Studio's repositories", ErrCopyRefused, t.path())
	}
	ok = true
	return c, nil
}

// clearFetches removes what a Studio that stopped half way left behind.
func (s *Service) clearFetches() {
	es, _ := os.ReadDir(s.RepoDir)
	for _, e := range es {
		if info, err := e.Info(); err == nil && strings.HasPrefix(e.Name(), copyFetchDir) && time.Since(info.ModTime()) > 24*time.Hour {
			_ = removeAll(filepath.Join(s.RepoDir, e.Name()))
		}
	}
}

// Close removes the folder; the repositories made from it stay.
func (c *CopyFetch) Close() {
	if c.repo != nil {
		closeRepo(c.repo)
	}
	if err := removeAll(c.dir); err != nil {
		c.s.Log.Warn("a copy's folder", "err", err)
	}
}

// Tree is the files of branch.
func (c *CopyFetch) Tree(branch string) (*object.Tree, error) {
	ref, err := c.repo.Reference(plumbing.NewBranchReferenceName(branch), true)
	if err != nil {
		return nil, err
	}
	commit, err := c.repo.CommitObject(ref.Hash())
	if err != nil {
		return nil, err
	}
	return commit.Tree()
}

// File is a file of branch; nil when it has none.
func (c *CopyFetch) File(branch, p string) ([]byte, error) {
	t, err := c.Tree(branch)
	if err != nil {
		return nil, err
	}
	f, err := t.File(p)
	if errors.Is(err, object.ErrFileNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if f.Size > maxCopySetup {
		return nil, fmt.Errorf("%w: %s of the branch %s is too large", ErrCopyRefused, p, branch)
	}
	s, err := f.Contents()
	return []byte(s), err
}

// Place makes the repository of envID, or of its teammate, from branch, with files changed in a
// commit of Studio's on top. Neither is in the database yet; RemoveStudioRepos undoes it.
func (c *CopyFetch) Place(envID, teammateID, branch string, files map[string][]byte, message string) (retErr error) {
	dir := c.s.envRepoPath(envID)
	switch {
	case teammateID != "":
		dir = c.s.studioRepoPath(envID, teammateID)
	case branch == copySetupBranch:
		dir = filepath.Join(c.s.RepoDir, envID, copySetupRepo)
	}
	unlock := c.s.lock(dir)
	defer unlock()
	ref, err := c.repo.Reference(plumbing.NewBranchReferenceName(branch), true)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("%s is there already", dir)
	}
	repo, err := newBare(dir)
	if err != nil {
		return err
	}
	defer closeRepo(repo)
	objs, err := revlist.Objects(c.repo.Storer, []plumbing.Hash{ref.Hash()}, nil)
	if err != nil {
		return err
	}
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := packfile.NewEncoder(pw, c.repo.Storer, false).Encode(objs, 10)
		_ = pw.CloseWithError(err)
	}()
	err = c.s.ingestPack(repo.Storer, pr)
	_ = pr.CloseWithError(errors.New("done"))
	<-done
	if err != nil {
		return err
	}
	tip := ref.Hash()
	if len(files) > 0 {
		sig := studiorepo.Studio
		sig.When = time.Now()
		if tip, err = studiorepo.CommitFiles(repo.Storer, tip, files, sig, message); err != nil {
			return err
		}
	}
	return repo.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(studiorepo.Branch), tip))
}
