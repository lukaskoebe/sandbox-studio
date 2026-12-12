package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// The Studio repository (docs/design/studio-repository.md): a teammate whose switch is on has a
// bare repository in Studio's data directory, served to its computers at
// https://git.studio.internal/studio/teammate.git. Unlike a forge's, a push to it is not staged
// for review: it is received into the repository itself and checked before the branch moves
// (studiorepo.Check), and the checker's answer is the push's remote: lines. Every branch takes
// only fast-forward pushes, and none is deleted. Fetches are the host's git upload-pack, as for
// a local forge.

// StudioGuest is what setting up ~/studio needs of the sandbox runtime (agentchan.Hub).
type StudioGuest interface {
	Connected(id string) (agentproto.Hello, bool)
	Run(ctx context.Context, id string, req agentproto.RunRequest) (agentproto.RunResult, error)
	WriteHomeFiles(ctx context.Context, id string, files []agentproto.HomeFile) error
}

const (
	studioCloneTimeout = 5 * 60 // seconds
	// StudioHook is the clone's pre-push hook: one call, which never needs a guest's update.
	StudioHook = "#!/bin/sh\nexec studio lint --pre-push \"$@\"\n"
	// StudioCommitHook is the clone's prepare-commit-msg hook: a commit made in a chat names it
	// in a Chat: trailer, also one made with -m, which a commit template would miss.
	StudioCommitHook = "#!/bin/sh\n# Written by Studio: a commit made in a chat names it (Chat: <id>).\n" +
		"[ -n \"$" + agentproto.ChatEnv + "\" ] || exit 0\n" +
		"exec git interpret-trailers --in-place --if-exists addIfDifferent --trailer \"Chat: $" + agentproto.ChatEnv + "\" \"$1\"\n"
)

// studioRepoPath is the bare repository of a teammate.
func (s *Service) studioRepoPath(envID, teammateID string) string {
	return filepath.Join(s.RepoDir, envID, teammateID+".git")
}

// studioTeammate is the teammate of sb, if its Studio repository is on.
func (s *Service) studioTeammate(ctx context.Context, sb store.Sandbox) (store.Teammate, bool) {
	// Agent computers only: a teammate's browser or a build has no business there.
	if sb.TeammateID == "" || s.RepoDir == "" || sb.Kind != "" || sb.BuildJobID != "" {
		return store.Teammate{}, false
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	return tm, err == nil && tm.StudioRepo
}

// EnsureStudioRepo creates the teammate's repository with Studio's first commit, unless it has
// one, and brings the files Studio generates up to this version (studiorepo.Upgrade). It also
// clears what an interrupted push left behind.
func (s *Service) EnsureStudioRepo(tm store.Teammate) (*git.Repository, error) {
	if s.RepoDir == "" {
		return nil, errors.New("this Studio keeps no Studio repositories")
	}
	dir := s.studioRepoPath(tm.EnvironmentID, tm.ID)
	unlock := s.lock(dir)
	defer unlock()
	repo, err := studiorepo.Init(dir, tm.Name, time.Now())
	if err != nil {
		return nil, err
	}
	if h, err := studiorepo.Upgrade(repo, tm.Name, time.Now()); err != nil {
		s.Log.Warn("studio repository: upgrade", "teammate", tm.ID, "err", err)
	} else if !h.IsZero() {
		s.Log.Info("studio repository: upgraded", "teammate", tm.ID, "commit", h.String()[:10])
	}
	clearQuarantines(dir, time.Now())
	closeRepo(repo)
	return repo, nil
}

// closeRepo lets go of what a repository's storage holds open, such as a pack's file: on
// Windows an open file keeps the repository from being removed. The storage stays usable.
func closeRepo(r *git.Repository) {
	if c, ok := r.Storer.(io.Closer); ok {
		_ = c.Close()
	}
}

// ErrNoStudioRepo is a teammate without a Studio repository.
var ErrNoStudioRepo = errors.New("the teammate has no Studio repository; turn it on in the teammate's settings")

// ReadStudioRepo runs read on the teammate's repository, under its lock: one that was turned
// off is still read, one that never was is ErrNoStudioRepo.
func (s *Service) ReadStudioRepo(tm store.Teammate, read func(*git.Repository) error) error {
	if s.RepoDir == "" {
		return ErrNoStudioRepo
	}
	if tm.StudioRepo {
		if _, err := s.EnsureStudioRepo(tm); err != nil {
			return err
		}
	}
	dir := s.studioRepoPath(tm.EnvironmentID, tm.ID)
	unlock := s.lock(dir)
	defer unlock()
	repo, err := git.PlainOpen(dir)
	if errors.Is(err, git.ErrRepositoryNotExists) {
		return ErrNoStudioRepo
	}
	if err != nil {
		return err
	}
	defer closeRepo(repo)
	return read(repo)
}

// WriteStudioRepo runs write on the teammate's repository under its lock, with commit, which
// makes Studio's commits on main through the checks (studiorepo.CommitChecked) and moves main
// as a push does. The repository is created first if the teammate has it on.
func (s *Service) WriteStudioRepo(tm store.Teammate, write func(*git.Repository, studiorepo.CommitFunc) error) error {
	if s.RepoDir == "" || !tm.StudioRepo {
		return ErrNoStudioRepo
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
	main := plumbing.NewBranchReferenceName(studiorepo.Branch)
	return write(repo, func(req studiorepo.CommitRequest) (plumbing.Hash, error) {
		return studiorepo.CommitChecked(repo, req, func(new, old plumbing.Hash) error { return setStudioRef(dir, repo, main, new, old) })
	})
}

// RemoveStudioRepo removes a deleted teammate's repository; the computers' clones go with them.
func (s *Service) RemoveStudioRepo(envID, teammateID string) error {
	if s.RepoDir == "" {
		return nil
	}
	dir := s.studioRepoPath(envID, teammateID)
	unlock := s.lock(dir)
	defer unlock()
	return removeAll(dir)
}

// removeAll removes dir. On Windows a file another process has open, such as a git
// upload-pack still sending a fetch, can't be removed for a moment: it tries again for a
// few seconds.
func removeAll(dir string) error {
	err := os.RemoveAll(dir)
	for i := 0; err != nil && runtime.GOOS == "windows" && i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		err = os.RemoveAll(dir)
	}
	return err
}

// RemoveStudioRepos removes the repositories of a deleted environment's teammates.
func (s *Service) RemoveStudioRepos(envID string) error {
	if s.RepoDir == "" || envID == "" || filepath.Base(envID) != envID {
		return nil
	}
	return removeAll(filepath.Join(s.RepoDir, envID))
}

// serveStudio serves a request to the Studio repository of t's teammate.
func (s *Service) serveStudio(w http.ResponseWriter, r *http.Request, t target) {
	if _, err := s.EnsureStudioRepo(*t.studio); err != nil {
		s.Log.Error("studio repository", "teammate", t.studio.ID, "err", err)
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not open the Studio repository.")
		return
	}
	dir := s.studioRepoPath(t.sb.EnvironmentID, t.studio.ID)
	if t.service == "git-upload-pack" {
		s.uploadPackDir(w, r, t, dir)
		return
	}
	unlock := s.lock(dir)
	defer unlock()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		s.Log.Error("studio repository", "teammate", t.studio.ID, "err", err)
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not open the Studio repository.")
		return
	}
	defer closeRepo(repo)
	if t.op == "info/refs" {
		s.advertiseStudio(w, repo)
		return
	}
	// ingestPack copies the pack to a scratch file in Dir first.
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not take the push.")
		return
	}
	s.receiveStudio(w, r, t, dir, repo)
}

// StudioConnected sets up ~/studio in a computer that just connected, if its teammate's
// Studio repository is on. It returns at once; the clone runs in the background.
func (s *Service) StudioConnected(id string) {
	if s.Studio == nil || s.RepoDir == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), (studioCloneTimeout+30)*time.Second)
		defer cancel()
		sb, err := s.Store.LookupSandbox(ctx, id)
		if err != nil || sb.Kind != "" || sb.BuildJobID != "" {
			return
		}
		if err := s.CloneStudioRepo(ctx, sb); err != nil {
			s.Log.Info("studio repository: clone into a computer", "sandbox", id, "err", err)
		}
	}()
}

// StudioTurnedOn creates the teammate's repository and clones it into its running computers.
func (s *Service) StudioTurnedOn(ctx context.Context, tm store.Teammate) error {
	if _, err := s.EnsureStudioRepo(tm); err != nil {
		return err
	}
	if s.Studio == nil {
		return nil
	}
	all, err := s.Store.Sandboxes(ctx, tm.EnvironmentID)
	if err != nil {
		return err
	}
	for _, sb := range all {
		if sb.TeammateID != tm.ID || sb.Kind != "" || sb.BuildJobID != "" {
			continue
		}
		if _, ok := s.Studio.Connected(sb.ID); ok {
			s.StudioConnected(sb.ID)
		}
	}
	return nil
}

// CloneStudioRepo clones the teammate's repository at ~/studio in sb, as the agent user,
// through the guest's run stream, with the clone's config; a computer that has ~/studio keeps
// it. A guest of Studio's own version, which has `studio lint` and names a chat's agent its
// chat, gets the pre-push and prepare-commit-msg hooks.
func (s *Service) CloneStudioRepo(ctx context.Context, sb store.Sandbox) error {
	tm, ok := s.studioTeammate(ctx, sb)
	if !ok {
		return nil
	}
	if _, err := s.EnsureStudioRepo(tm); err != nil {
		return err
	}
	res, err := s.Studio.Run(ctx, sb.ID, agentproto.RunRequest{
		Args: []string{"git", "clone", "-c", "pull.rebase=true", "-c", "rebase.autoStash=true",
			"--", agentproto.StudioRemote, agentproto.StudioDir},
		Env:        map[string]string{"GIT_TERMINAL_PROMPT": "0"},
		TimeoutSec: studioCloneTimeout,
	})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 && !strings.Contains(res.Stderr, "already exists") {
		return fmt.Errorf("git clone: %s", lastLine(res.Stderr))
	}
	// The clone is there: live/approvals can go in it (studio_live.go).
	defer s.liveCloned(ctx, sb)
	if tm.MemoryStorage == store.MemoryInRepository {
		if err := s.LinkStudioMemory(ctx, sb.ID); err != nil {
			s.Log.Info("studio repository: link ~/memory", "sandbox", sb.ID, "err", err)
		}
	}
	if hello, _ := s.Studio.Connected(sb.ID); hello.Version != version.Version {
		return nil
	}
	return s.Studio.WriteHomeFiles(ctx, sb.ID, []agentproto.HomeFile{
		{Path: agentproto.StudioDir + "/.git/hooks/pre-push", Content: StudioHook, Mode: 0o755},
		{Path: agentproto.StudioDir + "/.git/hooks/prepare-commit-msg", Content: StudioCommitHook, Mode: 0o755},
	})
}

// linkMemory makes ~/memory a link to ~/studio/memory, where the teammate's memory lives once
// it moved into the repository; the read-only copy that was there goes. Moving back needs
// nothing of the computer: the next copy of memory replaces the link (agentmem's browse loop).
const linkMemory = `cd "$HOME" && [ -d studio/memory ] && { [ -L memory ] || { rm -rf memory && ln -s studio/memory memory; }; }`

// LinkStudioMemory points ~/memory of a computer at ~/studio/memory.
func (s *Service) LinkStudioMemory(ctx context.Context, id string) error {
	if s.Studio == nil {
		return nil
	}
	res, err := s.Studio.Run(ctx, id, agentproto.RunRequest{Args: []string{"sh", "-c", linkMemory}, TimeoutSec: 30})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("link ~/memory: %s", lastLine(res.Stderr))
	}
	return nil
}

// StudioMemoryMoved links ~/memory in the teammate's connected computers after its memory
// moved into the repository. They pull first, so ~/studio/memory has the files.
func (s *Service) StudioMemoryMoved(ctx context.Context, tm store.Teammate) {
	if s.Studio == nil {
		return
	}
	all, err := s.Store.Sandboxes(ctx, tm.EnvironmentID)
	if err != nil {
		return
	}
	for _, sb := range all {
		if sb.TeammateID != tm.ID || sb.Kind != "" || sb.BuildJobID != "" {
			continue
		}
		if _, ok := s.Studio.Connected(sb.ID); !ok {
			continue
		}
		res, err := s.Studio.Run(ctx, sb.ID, agentproto.RunRequest{Args: []string{"sh", "-c", `cd "$HOME/studio" && git pull -q --rebase`},
			Env: map[string]string{"GIT_TERMINAL_PROMPT": "0"}, TimeoutSec: 60})
		if err == nil && res.ExitCode != 0 {
			s.Log.Info("studio repository: pull before linking ~/memory", "sandbox", sb.ID, "err", lastLine(res.Stderr))
		}
		if err := s.LinkStudioMemory(ctx, sb.ID); err != nil {
			s.Log.Info("studio repository: link ~/memory", "sandbox", sb.ID, "err", err)
		}
	}
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return truncate(lines[len(lines)-1], 300)
}

// studioLint is `studio lint`: the checks of a push, on the changes the guest sent.
func (s *Service) studioLint(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var req agentproto.LintRequest
	if err := decodeArgs(params, &req); err != nil {
		return nil, err
	}
	tm, ok := s.studioTeammate(ctx, sb)
	if !ok {
		return nil, integrations.ToolError("this computer's teammate has no Studio repository; the user turns it on in the teammate's settings")
	}
	if _, err := s.EnsureStudioRepo(tm); err != nil {
		return nil, err
	}
	dir := s.studioRepoPath(tm.EnvironmentID, tm.ID)
	unlock := s.lock(dir)
	defer unlock()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		return nil, err
	}
	defer closeRepo(repo)
	in, err := studiorepo.LintInput(repo, req)
	if errors.Is(err, studiorepo.ErrBadLint) {
		return nil, integrations.ToolError("%s", strings.TrimPrefix(err.Error(), studiorepo.ErrBadLint.Error()+": "))
	}
	if err != nil {
		return nil, err
	}
	in.Author = tm.Name
	// As a push checks it: settings files as settings, where they live in the repository.
	in.Settings = settingsInRepository(tm)
	in.EnvCopies = s.envRepoOn(ctx, tm.EnvironmentID)
	in.Facts = studiorepo.Facts{Models: offeredModels(tm), Now: time.Now()}
	ds := studiorepo.Check(in)
	out := agentproto.LintReply{Lines: []string{}, Files: len(in.Final)}
	for _, d := range ds {
		out.Lines = append(out.Lines, d.String())
		if d.Severity == studiorepo.Error {
			out.Errors++
		} else {
			out.Warnings++
		}
	}
	return out, nil
}
