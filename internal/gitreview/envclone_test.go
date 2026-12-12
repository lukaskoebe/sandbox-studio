package gitreview

import (
	"bytes"
	"strings"
	"testing"
)

// studio git-credential answers git with the clone's password for an environment repository's
// loopback address, from the data folder, and with nothing for any other address; a new
// password replaces the old one.
func TestGitCredential(t *testing.T) {
	s := &Service{RepoDir: t.TempDir()}
	pw, err := s.EnvClonePassword("env1")
	if err != nil || len(pw) < 40 {
		t.Fatalf("password %q: %v", pw, err)
	}
	if again, _ := s.EnvClonePassword("env1"); again != pw {
		t.Fatal("the password changed by itself")
	}
	if _, err := s.EnvClonePassword("../env1"); err == nil {
		t.Fatal("a password for a path that isn't an environment")
	}
	ask := func(op, in string) string {
		t.Helper()
		var out bytes.Buffer
		if err := GitCredential(s.RepoDir, op, strings.NewReader(in), &out); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		return out.String()
	}
	repo := "protocol=http\nhost=127.0.0.1:7878\npath=git/environments/env1/environment.git\n\n"
	if got := ask("get", repo); got != "username=studio\npassword="+pw+"\n" {
		t.Fatalf("get: %q", got)
	}
	for _, in := range []string{
		"protocol=https\nhost=git.example.com\npath=git/environments/env1/environment.git\n",
		"protocol=http\nhost=nas.example.local:7878\npath=git/environments/env1/environment.git\n",
		"protocol=http\nhost=127.0.0.1:7878\npath=git/environments/env1/other.git\n",
	} {
		if got := ask("get", in); got != "" {
			t.Errorf("%q: answered %q", in, got)
		}
	}
	if got := ask("store", repo+"username=studio\npassword=x\n"); got != "" {
		t.Errorf("store: %q", got)
	}
	if !s.CheckEnvClonePassword("env1", pw) || s.CheckEnvClonePassword("env1", "") || s.CheckEnvClonePassword("env2", pw) {
		t.Fatal("check")
	}
	next, err := s.RotateEnvClonePassword("env1")
	if err != nil || next == pw || s.CheckEnvClonePassword("env1", pw) || !s.CheckEnvClonePassword("env1", next) {
		t.Fatalf("rotate: %v", err)
	}
	if got := ask("get", repo); !strings.Contains(got, next) {
		t.Fatalf("get after a new password: %q", got)
	}
}
