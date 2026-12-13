package agentcall

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// The Studio repository's clone at ~/studio, as the hooks keep it (docs/design/studio-repository.md#the-clone):
//
//   - At session start, a clean clone on main is fast-forwarded to origin/main, so the agent
//     starts from what Studio and its other computers committed; a clone with changes is left
//     alone, and the agent is told what waits.
//   - At the end of each turn, what the turn left uncommitted or unpushed is pushed to the branch
//     wip/<chat> (wip/session-<id> for a session started by hand), never to main, without touching
//     the working tree, the index or HEAD. Each such commit has the branch's last one as a second
//     parent, so the push is a fast-forward.

// studioGitTimeout bounds one quick git command of a hook, one that reads the clone; the
// hook's deadline bounds them all. git add, fetch and push (studioGitSlow) have what is left
// of the deadline.
const studioGitTimeout = 3 * time.Second

// studioGit runs a quick git command in dir with env added, and returns its trimmed output.
func studioGit(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, studioGitTimeout)
	defer cancel()
	return runStudioGit(ctx, dir, env, args...)
}

// studioGitSlow runs a git command that reads every file or talks to Studio: it has what is
// left of the hook's deadline.
func studioGitSlow(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	return runStudioGit(ctx, dir, env, args...)
}

func runStudioGit(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// studioClone is ~/studio, when it is a clone of the Studio repository.
func studioClone(ctx context.Context, o HookOptions) (string, bool) {
	dir := filepath.Join(o.Home, agentproto.StudioDir)
	if fi, err := os.Stat(filepath.Join(dir, ".git")); err != nil || !fi.IsDir() {
		return "", false
	}
	// The URL as configured: insteadOf rewrites are git's business.
	url, err := studioGit(ctx, dir, nil, "config", "--get", "remote.origin.url")
	return dir, err == nil && url == agentproto.StudioRemote
}

// studioReadme points the agent at its repository's README at every session start: agents with
// a repository otherwise put everything in /workspace and never read it.
const studioReadme = "~/studio is your Studio repository, for your own work: read ~/studio/README.md before you start new work there; it says what goes where."

// studioSessionStart pulls a clean ~/studio and says what the agent should know of it: where
// its README is, and that the last turn's rescue failed.
func studioSessionStart(ctx context.Context, o HookOptions) string {
	dir, ok := studioClone(ctx, o)
	if !ok {
		return ""
	}
	failed := rescueFailed(ctx, dir)
	note := studioPull(ctx, dir)
	return strings.TrimSpace(studioReadme + "\n\n" + strings.TrimSpace(failed+"\n\n"+note))
}

// studioPull is studioSessionStart's pull, and what the agent should know of the clone.
func studioPull(ctx context.Context, dir string) string {
	status, err := studioGit(ctx, dir, nil, "status", "--porcelain")
	if err != nil {
		return ""
	}
	branch, _ := studioGit(ctx, dir, nil, "symbolic-ref", "--short", "-q", "HEAD")
	if status != "" {
		n := len(strings.Split(status, "\n"))
		return fmt.Sprintf("~/studio (your Studio repository) has %d changed %s you haven't committed. "+
			"Commit and push what you mean to keep; at the end of each turn Studio saves what isn't pushed to the branch wip/<chat>, not to main.",
			n, plural(n, "file", "files"))
	}
	if branch != "main" {
		return ""
	}
	if _, err := studioGitSlow(ctx, dir, nil, "fetch", "-q", "origin"); err != nil {
		return ""
	}
	counts, err := studioGit(ctx, dir, nil, "rev-list", "--left-right", "--count", "HEAD...@{upstream}")
	if err != nil {
		return ""
	}
	f := strings.Fields(counts)
	if len(f) != 2 {
		return ""
	}
	ahead, _ := strconv.Atoi(f[0])
	behind, _ := strconv.Atoi(f[1])
	switch {
	case ahead == 0 && behind > 0:
		if _, err := studioGit(ctx, dir, nil, "merge", "--ff-only", "-q", "@{upstream}"); err != nil {
			return ""
		}
		return ""
	case ahead > 0 && behind > 0:
		return fmt.Sprintf("~/studio has %s you haven't pushed, and main has %s since: `git pull --rebase && git push`.",
			countOf(ahead, "commit", "commits"), countOf(behind, "new commit", "new commits"))
	case ahead > 0:
		return fmt.Sprintf("~/studio has %s you haven't pushed: `git push`.", countOf(ahead, "commit", "commits"))
	}
	return ""
}

func countOf(n int, one, many string) string { return strconv.Itoa(n) + " " + plural(n, one, many) }

// wipName is the chat or session a wip/ branch is named by: a plain name only.
var wipName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// studioRescue pushes what the turn left uncommitted or unpushed in ~/studio to wip/<chat>.
func studioRescue(ctx context.Context, o HookOptions, session string) error {
	dir, ok := studioClone(ctx, o)
	if !ok {
		return nil
	}
	name := o.Chat
	if name == "" && session != "" {
		// Studio takes lower-case branch names only.
		name = "session-" + strings.ToLower(session)
	}
	if !wipName.MatchString(name) || strings.Contains(name, "..") || strings.HasSuffix(name, ".lock") {
		return nil
	}
	status, err := studioGit(ctx, dir, nil, "status", "--porcelain")
	if err != nil {
		return err
	}
	head, err := studioGit(ctx, dir, nil, "rev-parse", "--verify", "-q", "HEAD^{commit}")
	if err != nil {
		return err
	}
	unpushed, _ := studioGit(ctx, dir, nil, "rev-list", "-1", head, "--not", "--remotes=origin")
	if status == "" && unpushed == "" {
		return nil
	}
	// Until it is done, the rescue counts as failed: a hook cut short by its deadline leaves
	// the note for the next session start, as a refused push does.
	branch := "wip/" + name
	noteRescue(ctx, dir, branch, "it didn't finish in time")
	err = rescue(ctx, o, dir, branch, head)
	if err != nil {
		noteRescue(ctx, dir, branch, err.Error())
	} else {
		noteRescue(ctx, dir, branch, "")
	}
	return err
}

// rescue commits the working tree on head and pushes it to branch.
func rescue(ctx context.Context, o HookOptions, dir, branch, head string) error {
	tree, err := worktreeTree(ctx, dir)
	if err != nil {
		return err
	}
	tracking := "refs/remotes/origin/" + branch
	push := func() (string, error) {
		prev, _ := studioGit(ctx, dir, nil, "rev-parse", "--verify", "-q", tracking+"^{commit}")
		if prev != "" {
			// Nothing since the last rescue: the same tree on the same HEAD.
			if same, _ := studioGit(ctx, dir, nil, "rev-parse", prev+"^{tree}", prev+"^1"); same == tree+"\n"+head {
				return "", nil
			}
		}
		args := []string{"commit-tree", tree, "-p", head}
		if prev != "" && prev != head {
			args = append(args, "-p", prev)
		}
		args = append(args, "-m", "Work in progress at the end of a turn",
			"-m", "Saved by Studio: what the turn left uncommitted or unpushed in ~/studio. It never goes to main by itself.")
		if o.Chat != "" {
			args = append(args, "-m", "Chat: "+o.Chat)
		}
		commit, err := studioGit(ctx, dir, nil, args...)
		if err != nil {
			return "", err
		}
		return studioGitSlow(ctx, dir, nil, "push", "-q", "--no-verify", "origin", commit+":refs/heads/"+branch)
	}
	_, perr := push()
	if perr == nil {
		return nil
	}
	// The branch moved where this clone didn't see it: fetch it, and push on top once more.
	// When there is nothing to fetch, the push's own answer says what went wrong.
	if _, err := studioGitSlow(ctx, dir, nil, "fetch", "-q", "origin", "+refs/heads/"+branch+":"+tracking); err != nil {
		return perr
	}
	_, err = push()
	return err
}

// rescueNote is the file in the clone's git folder that says the last rescue failed, and why.
const rescueNote = "studio-rescue-failed"

// noteRescue writes why the rescue to branch failed, or with why "" removes the note.
func noteRescue(ctx context.Context, dir, branch, why string) {
	gitDir, err := studioGit(ctx, dir, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return
	}
	p := filepath.Join(gitDir, rescueNote)
	if why == "" {
		_ = os.Remove(p)
		return
	}
	if len(why) > 1500 {
		why = why[:1500] + "…"
	}
	_ = os.WriteFile(p, []byte(branch+"\n"+why+"\n"), 0o600)
}

// rescueFailed is the note of a failed rescue, for the agent, and removes it.
func rescueFailed(ctx context.Context, dir string) string {
	gitDir, err := studioGit(ctx, dir, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return ""
	}
	p := filepath.Join(gitDir, rescueNote)
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	_ = os.Remove(p)
	branch, why, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return fmt.Sprintf("At the end of the last turn Studio couldn't save ~/studio's unpushed work to %s: %s\n"+
		"It is still in ~/studio: commit and push what you mean to keep.", branch, strings.TrimSpace(why))
}

// worktreeTree writes the working tree, untracked files too and ignored ones not, as a tree,
// through an index of its own: the clone's index stays as the agent left it.
func worktreeTree(ctx context.Context, dir string) (string, error) {
	gitDir, err := studioGit(ctx, dir, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(gitDir, "studio-wip-index-")
	if err != nil {
		return "", err
	}
	index := f.Name()
	_ = f.Close()
	defer os.Remove(index)
	// Starting from the clone's index keeps git from reading every file again.
	if b, err := os.ReadFile(filepath.Join(gitDir, "index")); err == nil {
		if err := os.WriteFile(index, b, 0o600); err != nil {
			return "", err
		}
	} else if errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(index)
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err := studioGitSlow(ctx, dir, env, "add", "-A"); err != nil {
		return "", err
	}
	return studioGit(ctx, dir, env, "write-tree")
}
