package gitreview

import (
	"errors"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// copied is the copy's state by name.
func copied(t *testing.T, h *harness) map[string]CopyBranch {
	t.Helper()
	st, err := h.svc.RepositoryCopy(h.ctx, h.env.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]CopyBranch{}
	for _, b := range st.Repositories {
		out[b.Name] = b
	}
	return out
}

func remember(t *testing.T, h *harness, tm store.Teammate, text string) {
	t.Helper()
	err := h.svc.WriteStudioRepo(tm, func(_ *git.Repository, commit studiorepo.CommitFunc) error {
		_, err := commit(studiorepo.CommitRequest{Files: map[string][]byte{"memory/inbox.md": []byte(text)}, Message: "Note", Author: studiorepo.Studio})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// ask gets url, and answers with the status and the body.
func ask(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

// commitOn commits a file on branch of repo, which it may start.
func commitOn(t *testing.T, repo *git.Repository, branch, name, content string) {
	t.Helper()
	ref := plumbing.NewBranchReferenceName(branch)
	var parent plumbing.Hash
	if r, err := repo.Storer.Reference(ref); err == nil {
		parent = r.Hash()
	}
	h, err := studiorepo.CommitFiles(repo.Storer, parent, map[string][]byte{name: []byte(content)}, object.Signature{Name: "Ada", Email: "ada@example.com"}, "Edit")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Storer.SetReference(plumbing.NewHashReference(ref, h)); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeForge) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func TestRepositoryCopy(t *testing.T) {
	h := newHarness(t)
	g, tm := studioGuest(t, h, true)
	remember(t, h, tm, "- The staging port is 8080\n")

	set := func(private bool) error {
		return h.svc.SetRepositoryCopy(h.ctx, h.env.ID, h.f.ID, "owner/repo", private)
	}
	// A repository others may read is refused, whatever the user says.
	if err := set(true); !errors.Is(err, ErrCopyRefused) || !strings.Contains(err.Error(), "isn't private") {
		t.Fatalf("a public repository: %v", err)
	}
	h.forge.set(func() { h.forge.private, h.forge.readOnly = true, true })
	if err := set(false); !errors.Is(err, ErrCopyRefused) || !strings.Contains(err.Error(), "write access") {
		t.Fatalf("a credential that may only read: %v", err)
	}
	h.forge.set(func() { h.forge.readOnly = false })
	if code, _ := ask(t, g.url()+"/info/refs?service=git-upload-pack"); code != 200 {
		t.Fatalf("before it is the copy, a computer reads it: %d", code)
	}
	if err := set(false); err != nil {
		t.Fatal(err)
	}
	if b := copied(t, h)[tm.Name]; !b.Pending || b.Commit != "" {
		t.Fatalf("before the first push: %+v", b)
	}
	now := func() {
		t.Helper()
		if err := h.svc.CopyRepositoriesNow(h.ctx, h.env.ID); err != nil {
			t.Fatal(err)
		}
	}
	now()
	branch := "teammate/" + strings.ToLower(tm.Name)
	b := copied(t, h)[tm.Name]
	if b.Pending || b.Error != "" || b.Branch != branch || h.forge.head(t, branch).String() != b.Commit {
		t.Fatalf("after the first push: %+v, the forge has %s", b, h.forge.head(t, branch))
	}

	// No computer reaches it: not over git, nor through another forge that leads there.
	h.addForge(t, h.env.ID, "again", h.svc.Secrets.(fakeSecrets))
	for _, u := range []string{g.url(), strings.Replace(g.url(), "owner/repo", "Owner/Repo", 1), strings.Replace(g.url(), "/forge/", "/again/", 1)} {
		for _, service := range []string{"git-upload-pack", "git-receive-pack"} {
			if code, body := ask(t, u+"/info/refs?service="+service); code != 403 || !strings.Contains(body, "copy of the Studio repositories") {
				t.Errorf("%s of the copy at %s: %d %s", service, u, code, body)
			}
		}
	}
	if _, _, err := h.svc.splitRepository(h.ctx, h.f, "owner/repo"); err == nil {
		t.Error("the pull request tools take the copy")
	}

	// A change follows; a repository made public since gets nothing, and it says why.
	remember(t, h, tm, "- The staging port is 9090\n")
	h.forge.set(func() { h.forge.private = false })
	now()
	if b := copied(t, h)[tm.Name]; !b.Pending || !strings.Contains(b.Error, "isn't private") || b.FailingSince == nil || h.forge.head(t, branch).String() != b.Commit {
		t.Fatalf("made public: %+v", b)
	}
	h.forge.set(func() { h.forge.private = true })
	c, err := h.st.RepoCopy(h.ctx, h.env.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The next round waits a while after a failure; the user's click doesn't.
	if err := h.svc.copyEnvironment(h.ctx, c, false); err != nil {
		t.Fatal(err)
	}
	if b := copied(t, h)[tm.Name]; !b.Pending {
		t.Fatalf("tried again at once: %+v", b)
	}
	now()
	if b := copied(t, h)[tm.Name]; b.Pending || b.Error != "" || b.FailingSince != nil {
		t.Fatalf("private again: %+v", b)
	}

	// An edit made there is never overwritten.
	commitOn(t, h.forge.repo, branch, "edited.md", "mine\n")
	theirs := h.forge.head(t, branch)
	remember(t, h, tm, "- The staging port is 7070\n")
	now()
	if b := copied(t, h)[tm.Name]; !strings.Contains(b.Error, "never overwrites") || h.forge.head(t, branch) != theirs {
		t.Fatalf("edited there: %+v", b)
	}

	// The forge stays while the copy goes there.
	if err := h.st.DeleteForge(h.ctx, h.env.ID, h.f.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("removing its forge: %v", err)
	}
	if err := h.svc.StopRepositoryCopy(h.ctx, h.env.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.st.DeleteForge(h.ctx, h.env.ID, h.f.ID); err != nil {
		t.Fatal(err)
	}
	if h.forge.head(t, branch) != theirs {
		t.Error("stopping the copy changed what is there")
	}
}

// Another repository's history under the name a teammate's would take, such as a deleted
// teammate's, is left alone: the new one goes beside it.
func TestRepositoryCopyTakenName(t *testing.T) {
	h := newHarness(t)
	_, tm := studioGuest(t, h, true)
	remember(t, h, tm, "- A fact\n")
	h.forge.set(func() { h.forge.private = true })
	branch := "teammate/" + strings.ToLower(tm.Name)
	commitOn(t, h.forge.repo, branch, "old.md", "before\n")
	theirs := h.forge.head(t, branch)
	if err := h.svc.SetRepositoryCopy(h.ctx, h.env.ID, h.f.ID, "owner/repo", false); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.CopyRepositoriesNow(h.ctx, h.env.ID); err != nil {
		t.Fatal(err)
	}
	if b := copied(t, h)[tm.Name]; b.Branch != branch+"-2" || b.Error != "" || h.forge.head(t, branch) != theirs {
		t.Fatalf("a taken name: %+v", b)
	}
}

// A real git repository, empty at first, takes the copy, and git finds every object in it. A
// computer reaches it through no name of its folder.
func TestRepositoryCopyRealGit(t *testing.T) {
	h := newHarness(t)
	_, tm := studioGuest(t, h, true)
	remember(t, h, tm, "- A fact\n")
	folder := t.TempDir()
	bare := filepath.Join(folder, "backup.git")
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "--bare", "-b", "main", bare)
	f, err := h.st.CreateForge(h.ctx, store.Forge{ID: store.NewID(), EnvironmentID: h.env.ID, Name: "here", Kind: KindLocal, BaseURL: folder, Auth: store.ForgeAuthNone}, store.Secret{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetRepositoryCopy(h.ctx, h.env.ID, f.ID, "backup", false); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"- A fact\n", "- A fact\n- Another\n"} {
		remember(t, h, tm, text)
		if err := h.svc.CopyRepositoriesNow(h.ctx, h.env.ID); err != nil {
			t.Fatal(err)
		}
		if b := copied(t, h)[tm.Name]; b.Pending || b.Error != "" || run("-C", bare, "rev-parse", b.Branch) != b.Commit {
			t.Fatalf("copied: %+v", b)
		}
		if got := run("-C", bare, "show", "teammate/iris:memory/inbox.md"); got != strings.TrimSpace(text) {
			t.Fatalf("the inbox there: %q", got)
		}
	}
	// A branch deleted there comes back with the user's click, though nothing changed here.
	run("-C", bare, "branch", "-D", "teammate/iris")
	if err := h.svc.CopyRepositoriesNow(h.ctx, h.env.ID); err != nil {
		t.Fatal(err)
	}
	run("-C", bare, "rev-parse", "--verify", "teammate/iris")
	run("-C", bare, "fsck", "--full")
	for _, p := range []string{"backup", "backup.git", "Backup"} {
		if !h.svc.isCopy(h.ctx, f, p) {
			t.Errorf("%s isn't seen as the copy", p)
		}
	}
	if h.svc.isCopy(h.ctx, f, "other") {
		t.Error("another repository of the folder is seen as the copy")
	}
}

func TestCopyPlaces(t *testing.T) {
	s := &Service{}
	same := []store.Forge{
		{Kind: KindGitHub, BaseURL: "https://github.com"},
		{Kind: KindSSH, BaseURL: "ssh://git@github.com"},
		{Kind: KindSSH, BaseURL: "ssh://git@ssh.github.com:443"},
		{Kind: KindSSH, BaseURL: "ssh://git@alias.example", APIURL: "https://github.com"},
	}
	for _, f := range same {
		found := false
		for _, p := range s.places(f, "/Me/Copy.git") {
			found = found || p == "github.com/me/copy"
		}
		if !found {
			t.Errorf("%s: %v", f.BaseURL, s.places(f, "/Me/Copy.git"))
		}
	}
	if p := s.places(store.Forge{Kind: KindHTTPS, BaseURL: "https://git.example/team"}, "copy"); p[0] != "git.example/team/copy" {
		t.Errorf("a forge under a path: %v", p)
	}
}
