package gitreview

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/file"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Local forges: kind local is a folder of repositories on this computer, such as ~/git.
// https://git.studio.internal/<forge>/<path>.git is the repository at <folder>/<path>: a
// working copy, or a bare repository <path>.git or <path>. Studio runs the host's git as a
// push to the folder or a fetch from it would: git upload-pack for the sandboxes' fetches
// and the staging mirror, git receive-pack for an approved push. receive-pack follows the
// repository's own config and runs its hooks, so a push to the branch a working copy has
// checked out is refused unless receive.denyCurrentBranch is updateInstead.

// CheckLocalPath normalizes the folder of a local forge: an absolute path, or one under
// the home directory as ~/path, of an existing folder other than the file system's root.
func CheckLocalPath(raw string) (ForgeURL, error) {
	raw = strings.TrimSpace(raw)
	bad := func(why string) (ForgeURL, error) {
		return ForgeURL{}, fmt.Errorf("%w: %s", ErrInvalid, why)
	}
	if len(raw) > 4096 {
		return bad("the path is too long")
	}
	raw = strings.TrimPrefix(raw, "file://")
	if rest, ok := strings.CutPrefix(raw, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == filepath.Separator) {
		home, err := os.UserHomeDir()
		if err != nil {
			return bad("this computer has no home directory to resolve ~ in")
		}
		raw = home + rest
	}
	if !filepath.IsAbs(raw) {
		return bad("give the folder's full path, such as /home/me/git or ~/git")
	}
	dir := filepath.Clean(raw)
	if filepath.Dir(dir) == dir {
		return bad("pick a folder of repositories, not the whole file system")
	}
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return bad(dir + " does not exist on this computer")
	case err != nil:
		return bad(fmt.Sprintf("Studio cannot read %s: %v", dir, err))
	case !info.IsDir():
		return bad(dir + " is not a folder")
	}
	return ForgeURL{Base: dir}, nil
}

// localRepo finds the repository a local forge's target names: <folder>/<path>.git, a bare
// repository, or <folder>/<path>, a working copy or a bare repository. splitPath already
// refused ".." and segments starting with a dot, so the path stays in the folder.
//
// The repository is the folder a symlink leads to: that folder, never one of Studio's own
// (t.deny), is what is opened. A computer that can write into a forge's folder through a host
// folder mount could otherwise link a repository name to Studio's repositories.
func localRepo(t target) (string, error) {
	if len(t.deny) == 0 {
		return "", fmt.Errorf("%w: Studio doesn't know its own folders, so it serves no local forge", transport.ErrRepositoryNotFound)
	}
	p := filepath.Join(t.forge.BaseURL, filepath.FromSlash(t.path()))
	for _, dir := range []string{p + ".git", p} {
		if !IsRepository(dir) {
			continue
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", fmt.Errorf("%w: %s has no repository %s", transport.ErrRepositoryNotFound, t.forge.BaseURL, t.path())
		}
		if overlaps(real, t.deny) {
			return "", fmt.Errorf("%w: %s is one of Studio's own folders, never a forge's", transport.ErrRepositoryNotFound, t.path())
		}
		return real, nil
	}
	return "", fmt.Errorf("%w: %s has no repository %s", transport.ErrRepositoryNotFound, t.forge.BaseURL, t.path())
}

// IsRepository reports whether dir is a git repository the way a local forge finds one: a
// working copy with .git, or a bare repository with HEAD and objects.
func IsRepository(dir string) bool {
	return isFile(filepath.Join(dir, ".git")) || isFile(filepath.Join(dir, "HEAD")) && isDir(filepath.Join(dir, "objects"))
}

// holdsRepositories reports whether dir, not a repository itself, has one in it.
func holdsRepositories(dir string) bool {
	if IsRepository(dir) {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && IsRepository(filepath.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}

func isFile(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// localRemote is the go-git transport to a local forge's repository: the host's
// git-upload-pack and git-receive-pack, as git push and fetch to a path run them.
func (s *Service) localRemote(t target) (*remote, error) {
	dir, err := localRepo(t)
	if err != nil {
		return nil, err
	}
	ep, err := transport.NewEndpoint(dir)
	if err != nil {
		return nil, err
	}
	// The repository is on this computer, and git pushes from the mirror itself
	// (pushUpdatingCheckedOut), so the mirror is whole.
	return &remote{ep: ep, tr: file.DefaultClient, whole: true}, nil
}

// gitEnv is the environment for the host's git: Studio's own without git's variables, so
// that no GIT_DIR or GIT_CONFIG_* of Studio's steers it, and GIT_PROTOCOL if asked for.
func gitEnv(protocol string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	if protocol != "" {
		env = append(env, "GIT_PROTOCOL="+protocol)
	}
	return env
}

// localUploadPack serves one smart HTTP request of a fetch from a local forge with the
// host's git upload-pack, as git http-backend does.
func (s *Service) localUploadPack(w http.ResponseWriter, r *http.Request, t target) {
	dir, err := localRepo(t)
	if err != nil {
		refuse(w, http.StatusNotFound, fmt.Sprintf("There is no repository %s in %s on this computer.", t.path(), t.forge.BaseURL))
		return
	}
	s.uploadPackDir(w, r, t, dir)
}

// uploadPackDir serves one smart HTTP request of a fetch from the repository at dir on the
// host with the host's git upload-pack: a local forge's, or a Studio repository (studio.go).
func (s *Service) uploadPackDir(w http.ResponseWriter, r *http.Request, t target, dir string) {
	protocol := ""
	if strings.Contains(r.Header.Get("Git-Protocol"), "version=2") {
		protocol = "version=2"
	}
	args := []string{"upload-pack", "--stateless-rpc"}
	if t.op == "info/refs" {
		args = append(args, "--advertise-refs")
	}
	cmd := exec.CommandContext(r.Context(), "git", append(args, dir)...)
	cmd.Env = gitEnv(protocol)
	stderr := &tail{}
	cmd.Stderr = stderr
	failed := func(why string) string {
		if msg := stderr.String(); msg != "" {
			return why + ": " + msg
		}
		return why
	}
	if t.op == "info/refs" {
		out, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			refuse(w, http.StatusBadGateway, "Sandbox Studio could not run git on this computer: "+err.Error())
			return
		}
		adv, v2, err := readAdvertisement(out)
		if err != nil {
			_ = cmd.Wait()
			refuse(w, http.StatusBadGateway, failed("git on this computer could not read "+t.path()))
			return
		}
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if !v2 {
			e := pktline.NewEncoder(w)
			_ = e.EncodeString("# service=git-upload-pack\n")
			e.Flush()
		}
		_, _ = w.Write(adv)
		_, _ = io.Copy(io.Discard, out)
		_ = cmd.Wait()
		return
	}
	var body io.Reader = http.MaxBytesReader(w, r.Body, s.Limits.MaxRequest)
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(body)
		if err != nil {
			refuse(w, http.StatusBadRequest, "The fetch request is not valid gzip.")
			return
		}
		body = io.LimitReader(zr, s.Limits.MaxRequest)
	}
	in := &readErr{r: body}
	cmd.Stdin = in
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		refuse(w, http.StatusBadGateway, "Sandbox Studio could not run git on this computer: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	wrote := false
	for {
		n, err := out.Read(buf)
		if n > 0 {
			if !wrote {
				w.WriteHeader(http.StatusOK)
				wrote = true
			}
			if _, werr := w.Write(buf[:n]); werr != nil {
				break
			}
			rc.Flush()
		}
		if err != nil {
			break
		}
	}
	_ = cmd.Wait()
	if wrote {
		return
	}
	var tooBig *http.MaxBytesError
	if errors.As(in.err, &tooBig) {
		refuse(w, http.StatusRequestEntityTooLarge, "The fetch request is too large.")
		return
	}
	refuse(w, http.StatusBadGateway, failed("git on this computer ended the fetch"))
}

// readErr keeps the error its reader ended with other than io.EOF.
type readErr struct {
	r   io.Reader
	err error
}

func (e *readErr) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF {
		e.err = err
	}
	return n, err
}

// checkedOut reports whether the local forge's repository of t is a working copy that has ref
// checked out, which git refuses to push to unless it updates the copy's files too.
func checkedOut(ctx context.Context, t target, ref string) bool {
	dir, err := localRepo(t)
	if err != nil || !isFile(filepath.Join(dir, ".git")) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "symbolic-ref", "-q", "HEAD")
	cmd.Env = gitEnv("")
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == ref
}

// pushUpdatingCheckedOut pushes p from the staging repository at staging to its local forge
// with the host's git, whose receive-pack updates the files of a working copy that has the
// branch checked out (receive.denyCurrentBranch=updateInstead). git refuses it when the copy
// has changes of its own. The lease keeps the push from replacing a branch that moved since
// the sandbox pushed.
func pushUpdatingCheckedOut(ctx context.Context, t target, staging string, r *git.Repository, p store.GitPush) (string, error) {
	dir, err := localRepo(t)
	if err != nil {
		return "", err
	}
	name := plumbing.ReferenceName(p.Ref)
	cmd := exec.CommandContext(ctx, "git", "--git-dir", staging, "push", "--porcelain",
		"--receive-pack=git -c receive.denyCurrentBranch=updateInstead receive-pack",
		"--force-with-lease="+p.Ref+":"+p.OldSHA, dir, p.NewSHA+":"+p.Ref)
	cmd.Env = gitEnv("")
	stderr := &tail{}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		why := strings.TrimSpace(stderr.String())
		for line := range strings.Lines(string(out)) {
			// Porcelain: "!<tab>src:dst<tab>[rejected] (reason)".
			if strings.HasPrefix(line, "!") {
				why = strings.TrimSpace(line[strings.LastIndex(line, "\t")+1:])
			}
		}
		if strings.Contains(why, "stale info") {
			return "", fmt.Errorf("%s moved in %s since the sandbox pushed; the agent has to fetch, rebase and push again", name.Short(), dir)
		}
		return "", fmt.Errorf("git on this computer refused to push to %s, which has %s checked out: %s", dir, name.Short(), why)
	}
	if err := r.Storer.SetReference(plumbing.NewHashReference(name, plumbing.NewHash(p.NewSHA))); err != nil {
		return "", err
	}
	return fmt.Sprintf("pushed %s to %s and updated the files checked out in %s", short(p.NewSHA), name.Short(), dir), nil
}

// overlaps reports whether dir, a path without symlinks, is in, holds or is one of roots.
func overlaps(dir string, roots []string) bool {
	for _, root := range roots {
		if root == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(root); err == nil {
			root = r
		}
		if within(dir, root) || within(root, dir) {
			return true
		}
	}
	return false
}

// within reports whether p is dir or inside it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
