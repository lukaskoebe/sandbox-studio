package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"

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
// one.
func (s *Service) EnsureStudioRepo(tm store.Teammate) (*git.Repository, error) {
	if s.RepoDir == "" {
		return nil, errors.New("this Studio keeps no Studio repositories")
	}
	dir := s.studioRepoPath(tm.EnvironmentID, tm.ID)
	unlock := s.lock(dir)
	defer unlock()
	return studiorepo.Init(dir, tm.Name, time.Now())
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
	if t.op == "info/refs" {
		s.advertise(w, repo)
		return
	}
	// ingestPack copies the pack to a scratch file in Dir first.
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not take the push.")
		return
	}
	req, ok := s.readPush(w, r, t, repo)
	if !ok {
		return
	}
	refs, err := mirrorRefs(repo)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the Studio repository.")
		return
	}
	statuses := make([]string, len(req.Commands))
	var messages []string
	for i, cmd := range req.Commands {
		start := time.Now()
		ds, files, err := s.studioCommand(t, repo, refs, cmd)
		took := time.Since(start)
		s.Log.Info("studio repository: push", "sandbox", t.sb.ID, "teammate", t.studio.Name, "ref", cmd.Name.Short(),
			"files", files, "problems", len(ds), "refused", err != nil, "took", took)
		messages = append(messages, studioAnswer(cmd, ds, files, err)...)
		if err != nil {
			statuses[i] = err.Error()
		}
	}
	s.reply(w, req, "ok", statuses, messages)
}

// studioAnswer is what a push of cmd is told: the checker's lines, or that the branch moved.
func studioAnswer(cmd *packp.Command, ds []studiorepo.Diagnostic, files int, err error) []string {
	branch := cmd.Name.Short()
	var out []string
	var checks refusal
	switch {
	case errors.As(err, &checks) && checks == refusedByChecks:
		n := studiorepo.Errors(ds)
		out = append(out, fmt.Sprintf("Sandbox Studio: push to %s refused, %d %s", branch, n, plural(n, "problem", "problems")))
	case err != nil:
		return []string{"Sandbox Studio: push to " + branch + " refused: " + err.Error()}
	case len(ds) > 0:
		out = append(out, fmt.Sprintf("Sandbox Studio: %s updated, with %d %s", branch, len(ds), plural(len(ds), "warning", "warnings")))
	default:
		return []string{fmt.Sprintf("Sandbox Studio: %s updated; %d %s checked", branch, files, plural(files, "file", "files"))}
	}
	for _, d := range ds {
		out = append(out, d.String())
	}
	if err != nil {
		out = append(out, "Fix these and push again. `studio lint` runs the same checks before you commit.")
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// refusedByChecks is the status of a ref the checker refused; the lines say why.
const refusedByChecks refusal = "refused by Studio's checks"

// studioCommand checks one ref update of a push to a Studio repository and, if it passes,
// moves the branch. It returns the checker's findings and how many files it looked at.
func (s *Service) studioCommand(t target, repo *git.Repository, refs map[plumbing.ReferenceName]plumbing.Hash, cmd *packp.Command) ([]studiorepo.Diagnostic, int, error) {
	if !cmd.Name.IsBranch() || cmd.Name.Validate() != nil {
		return nil, 0, refusal("only branches (refs/heads/...) can be pushed to the Studio repository")
	}
	if cmd.New.IsZero() {
		return nil, 0, refusal("a branch of the Studio repository is never deleted")
	}
	current := refs[cmd.Name]
	if cmd.Old != current {
		return nil, 0, refusal("stale info: the branch moved; git pull --rebase, then push again")
	}
	newCommit, err := repo.CommitObject(cmd.New)
	if err != nil {
		return nil, 0, refusal("missing objects: the pushed commit was not received")
	}
	if !current.IsZero() {
		oldCommit, err := repo.CommitObject(current)
		if err != nil {
			return nil, 0, refusal("internal error: the branch's commit is missing")
		}
		if ok, err := oldCommit.IsAncestor(newCommit); err != nil || !ok {
			return nil, 0, refusal("non-fast-forward: the Studio repository takes only fast-forward pushes; git pull --rebase, then push again")
		}
	}
	var known []plumbing.Hash
	for name, h := range refs {
		if name.IsBranch() {
			known = append(known, h)
		}
	}
	in, err := studiorepo.PushInput(repo, cmd.Name.Short(), current, cmd.New, known)
	if errors.Is(err, studiorepo.ErrTooManyCommits) || errors.Is(err, studiorepo.ErrTooMuchToRead) {
		return nil, 0, refusal(err.Error() + "; push them in parts")
	}
	if err != nil {
		s.Log.Warn("studio repository: read a push", "sandbox", t.sb.ID, "err", err)
		return nil, 0, refusal("missing objects: Studio could not read the push")
	}
	in.Author = t.studio.Name
	ds := studiorepo.Check(in)
	if studiorepo.Errors(ds) > 0 {
		return ds, len(in.Final), refusedByChecks
	}
	var old *plumbing.Reference
	if !current.IsZero() {
		old = plumbing.NewHashReference(cmd.Name, current)
	}
	if err := repo.Storer.CheckAndSetReference(plumbing.NewHashReference(cmd.Name, cmd.New), old); err != nil {
		return ds, len(in.Final), refusal("stale info: the branch moved; git pull --rebase, then push again")
	}
	return ds, len(in.Final), nil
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
// it. A guest of Studio's own version, which has `studio lint`, gets the pre-push hook.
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
	if hello, _ := s.Studio.Connected(sb.ID); hello.Version != version.Version {
		return nil
	}
	return s.Studio.WriteHomeFiles(ctx, sb.ID, []agentproto.HomeFile{
		{Path: agentproto.StudioDir + "/.git/hooks/pre-push", Content: StudioHook, Mode: 0o755},
	})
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
	in, err := studiorepo.LintInput(repo, req)
	if errors.Is(err, studiorepo.ErrBadLint) {
		return nil, integrations.ToolError("%s", strings.TrimPrefix(err.Error(), studiorepo.ErrBadLint.Error()+": "))
	}
	if err != nil {
		return nil, err
	}
	in.Author = tm.Name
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
