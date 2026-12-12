package gitreview

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The user's clone of an environment's repository signs in with a password Studio keeps for
// the environment in its data folder (docs/design/studio-repository.md#phase-5): random, one
// per environment, readable by the host's user alone, and changed with Rotate. The clone
// never holds it: git asks `studio git-credential`, which reads it from the data folder, so a
// clone in a folder a computer can read gives that computer nothing to sign in with.

const clonePasswordName = "clone-password"

// envIDPattern is what an environment's ID looks like (store.NewID): nothing else names a
// folder of RepoDir.
var envIDPattern = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

func clonePasswordPath(repoDir, env string) string {
	return filepath.Join(repoDir, env, clonePasswordName)
}

// EnvClonePassword is the password of the user's clone of env's repository, made the first
// time it is asked for.
func (s *Service) EnvClonePassword(env string) (string, error) {
	if s.RepoDir == "" || !envIDPattern.MatchString(env) {
		return "", ErrNoEnvRepo
	}
	if b, err := os.ReadFile(clonePasswordPath(s.RepoDir, env)); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b)), nil
	}
	return s.RotateEnvClonePassword(env)
}

// RotateEnvClonePassword gives env's clone a new password: one that copied the old one, a
// pasted address or a computer that read it, signs in no more.
func (s *Service) RotateEnvClonePassword(env string) (string, error) {
	if s.RepoDir == "" || !envIDPattern.MatchString(env) {
		return "", ErrNoEnvRepo
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	pw := base64.RawURLEncoding.EncodeToString(b)
	p := clonePasswordPath(s.RepoDir, env)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	tmp := p + ".new"
	if err := os.WriteFile(tmp, []byte(pw+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return pw, nil
}

// CheckEnvClonePassword reports whether password is env's clone's. An environment that has
// none yet has no password that works.
func (s *Service) CheckEnvClonePassword(env, password string) bool {
	if s.RepoDir == "" || !envIDPattern.MatchString(env) || password == "" {
		return false
	}
	b, err := os.ReadFile(clonePasswordPath(s.RepoDir, env))
	want := strings.TrimSpace(string(b))
	return err == nil && want != "" && subtle.ConstantTimeCompare([]byte(password), []byte(want)) == 1
}

// envCredentialPath is the path of an environment repository's address, as git hands it to a
// credential helper with credential.useHttpPath.
var envCredentialPath = regexp.MustCompile(`^git/environments/([a-z0-9]{1,32})/environment\.git$`)

// GitCredential answers git's credential helper protocol for the user's clone of an
// environment's repository (`studio git-credential get`), from repoDir, Studio's folder of
// repositories: for a loopback http address of an environment's repository, its password.
// Anything else gets no answer, and git asks the next helper or the user.
func GitCredential(repoDir, op string, in io.Reader, out io.Writer) error {
	attrs := map[string]string{}
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			attrs[k] = v
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if op != "get" {
		return nil // store and erase: the password lives in Studio's data folder alone
	}
	if attrs["protocol"] != "http" || !loopbackHost(attrs["host"]) {
		return nil
	}
	m := envCredentialPath.FindStringSubmatch(strings.Trim(attrs["path"], "/"))
	if m == nil {
		if attrs["path"] == "" {
			return errors.New("studio git-credential needs the repository's path: set credential.useHttpPath to true in the clone")
		}
		return nil
	}
	b, err := os.ReadFile(clonePasswordPath(repoDir, m[1]))
	if err != nil {
		return fmt.Errorf("studio git-credential: no password for this environment's repository here; copy the clone command from Studio's Settings → Environment: %w", err)
	}
	_, err = fmt.Fprintf(out, "username=studio\npassword=%s\n", strings.TrimSpace(string(b)))
	return err
}

// loopbackHost reports whether host, with its port, is this computer.
func loopbackHost(host string) bool {
	h := host
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.HasSuffix(host, "]") {
		h = host[:i]
	}
	h = strings.Trim(h, "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}
