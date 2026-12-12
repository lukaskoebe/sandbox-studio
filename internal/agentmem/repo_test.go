package agentmem

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// TestToolsAndExtractionCommit: for a teammate whose memory lives in its repository, a memory
// tool is a commit by the teammate naming its session, and an extraction run one commit by
// Studio Memory, however many facts it learned.
func TestToolsAndExtractionCommit(t *testing.T) {
	f := newFixture(t)
	repos := t.TempDir()
	gr := &gitreview.Service{Store: f.st, Dir: t.TempDir(), RepoDir: repos}
	f.svc.Repo = &memrepo.Service{Store: f.st, Mem: f.mem, Repos: gr}
	f.mem.SetRepoHook(f.svc.Repo)
	ada, err := f.st.SetTeammateStudioRepo(f.ctx, f.env, f.ada.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Repo.Move(f.ctx, ada); err != nil {
		t.Fatal(err)
	}
	head := func() *object.Commit {
		t.Helper()
		r, err := openRepo(filepath.Join(repos, f.env, f.ada.ID+".git"))
		if err != nil {
			t.Fatal(err)
		}
		ref, err := r.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
		if err != nil {
			t.Fatal(err)
		}
		c, err := r.CommitObject(ref.Hash())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	f.hook(f.sbAda.ID, map[string]any{"event": agenthook.SessionStart, "sessionId": "s1"})
	var out struct {
		Fact      memory.Fact
		File      string
		Committed string
	}
	raw := f.mustCall(f.sbAda.ID, agentproto.MethodRemember, map[string]any{"text": "The office closes at six", "kind": "fact"})
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.File != "~/studio/memory/inbox.md" || out.Committed == "" {
		t.Fatalf("remember: %s", raw)
	}
	if c := head(); c.Author.Email != "ada@agents.invalid" || c.Message != "Remember\n\nSession: s1\n" {
		t.Fatalf("tool commit by %s: %q", c.Author.Email, c.Message)
	}

	before := head().Hash
	f.llm.reply = `{"facts": [
		{"text": "Run golangci-lint before committing", "kind": "preference", "tier": "user", "entities": [], "attribute": "", "evidence": "always run the linter with golangci-lint"},
		{"text": "The project uses Go 1.26", "kind": "fact", "tier": "inferred", "entities": [], "attribute": "", "evidence": "The project uses Go 1.26."}
	]}`
	f.stop(f.sbAda.ID, "s1", transcript)
	c := head()
	if c.Author.Email != studiorepo.Memory.Email || c.Message != "Remember what a session taught\n\nSession: s1\nSource: inferred\n" {
		t.Fatalf("extraction commit by %s: %q", c.Author.Email, c.Message)
	}
	if p, _ := c.Parent(0); p == nil || p.Hash != before {
		t.Fatal("extraction made more than one commit")
	}
	file, err := c.File("memory/inbox.md")
	if err != nil {
		t.Fatal(err)
	}
	text, _ := file.Contents()
	if !strings.Contains(text, "- Run golangci-lint before committing <!-- kind=preference source=user") {
		t.Fatalf("inbox:\n%s", text)
	}
}

func openRepo(dir string) (*git.Repository, error) { return git.PlainOpen(dir) }
