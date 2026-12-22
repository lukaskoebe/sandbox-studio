package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestMemoryStorageMove(t *testing.T) {
	h, s := newTestServer(t)
	s.Memory = memory.New(s.Store.DB(), nil, s.Log)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.MemRepo = &memrepo.Service{Store: s.Store, Mem: s.Memory, Repos: s.Git, Log: s.Log}
	s.Memory.SetRepoHook(s.MemRepo)
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(context.Background(), store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude",
		GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	teammate := testOrigin + "/api/environments/" + env.ID + "/teammates/" + tm.ID
	storage := teammate + "/memory/storage"
	facts := testOrigin + "/api/environments/" + env.ID + "/memory/facts"
	scope := memory.TeammateScope(tm.ID)
	if rec := do(h, "POST", facts, `{"scope":"`+scope+`","kind":"preference","text":"Answers stay short and plain"}`); rec.Code != http.StatusCreated {
		t.Fatalf("fact: %d %s", rec.Code, rec.Body)
	}

	// Without the Studio repository, nothing moves.
	if rec := do(h, "POST", storage+"/check", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("check without a repository: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", teammate+"/repository", `{"on":true}`); rec.Code != http.StatusOK {
		t.Fatalf("repository on: %d %s", rec.Code, rec.Body)
	}
	got := decode[MemoryStorage](t, do(h, "GET", storage, ""))
	if got.Storage != store.MemoryInDatabase || !got.StudioRepo || got.LastCheck != nil {
		t.Fatalf("storage: %+v", got)
	}
	rec := do(h, "POST", storage+"/check", "")
	check := decode[memrepo.CheckResult](t, rec)
	if rec.Code != http.StatusOK || !check.Holds || check.Queries != 1 || check.Facts != 1 {
		t.Fatalf("check: %d %+v", rec.Code, check)
	}
	if got := decode[MemoryStorage](t, do(h, "GET", storage, "")); got.LastCheck == nil || !got.LastCheck.Holds {
		t.Fatalf("last check: %+v", got)
	}
	// A check past its time says so.
	limit := memrepo.CheckTimeout
	memrepo.CheckTimeout = time.Nanosecond
	rec = do(h, "POST", storage+"/check", "")
	memrepo.CheckTimeout = limit
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "try again later") {
		t.Fatalf("check past its time: %d %s", rec.Code, rec.Body)
	}

	// The move.
	rec = do(h, "PUT", storage, `{"storage":"repository"}`)
	if rec.Code != http.StatusOK || decode[MemoryStorage](t, rec).Storage != store.MemoryInRepository {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	// Moving again changes nothing: another request may have moved it meanwhile.
	if rec := do(h, "PUT", storage, `{"storage":"repository"}`); rec.Code != http.StatusOK || decode[MemoryStorage](t, rec).Storage != store.MemoryInRepository {
		t.Fatalf("moving twice: %d %s", rec.Code, rec.Body)
	}
	// A fact the user adds is a commit by the user.
	if rec := do(h, "POST", facts, `{"scope":"`+scope+`","kind":"fact","text":"The office closes at six"}`); rec.Code != http.StatusCreated {
		t.Fatalf("fact after the move: %d %s", rec.Code, rec.Body)
	}
	log := decode[RepoLog](t, do(h, "GET", teammate+"/repository/log?path=memory", ""))
	if len(log.Commits) < 2 || log.Commits[0].By != "you" || log.Commits[1].By != "studio" {
		t.Fatalf("log: %+v", log.Commits)
	}
	// Editing the inbox in the UI.
	file := decode[RepoFile](t, do(h, "GET", teammate+"/repository/file?path=memory/inbox.md", ""))
	if !strings.Contains(file.Text, "The office closes at six") || file.Blob == "" {
		t.Fatalf("inbox: %+v", file)
	}
	edit := func(text, base string) int {
		body := `{"path":"memory/inbox.md","text":` + quote(text) + `,"base":"` + base + `"}`
		rec := do(h, "PUT", teammate+"/repository/file", body)
		if rec.Code != http.StatusOK {
			t.Logf("edit: %d %s", rec.Code, rec.Body)
		}
		return rec.Code
	}
	if code := edit(file.Text+"- Lunch is at noon\n", file.Blob); code != http.StatusOK {
		t.Fatal("edit refused")
	}
	list := decode[[]memory.Fact](t, do(h, "GET", facts+"?scope="+scope+"&status=active", ""))
	tiers := map[string]string{}
	for _, f := range list {
		tiers[f.Text] = f.Tier
	}
	if tiers["Lunch is at noon"] != memory.TierUser {
		t.Fatalf("facts after the edit: %v", tiers)
	}
	if code := edit("# Inbox\n", file.Blob); code != http.StatusConflict {
		t.Fatalf("a stale edit: %d", code)
	}
	file = decode[RepoFile](t, do(h, "GET", teammate+"/repository/file?path=memory/inbox.md", ""))
	if code := edit("# Inbox\n\nloose words\n", file.Blob); code != http.StatusUnprocessableEntity {
		t.Fatalf("an edit the checks refuse: %d", code)
	}

	// A file Studio writes is never edited, nor a path outside the layout's clean form.
	for _, p := range []string{"README.md", "memory/README.md", "memory/shared/inbox.md", ".studio/schema.yaml", "memory/../soul.md", "./soul.md"} {
		rec := do(h, "PUT", teammate+"/repository/file", `{"path":"`+p+`","text":"mine\n","base":""}`)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("editing %s: %d %s", p, rec.Code, rec.Body)
		}
	}
	// On the host a gated file reaches the checks, which keep main's soul.md to approvals.
	if rec := do(h, "PUT", teammate+"/repository/file", `{"path":"soul.md","text":"Be brief.\n","base":""}`); rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), "gated") {
		t.Errorf("editing soul.md: %d %s", rec.Code, rec.Body)
	}

	// The way back.
	rec = do(h, "PUT", storage, `{"storage":"database"}`)
	if rec.Code != http.StatusOK || decode[MemoryStorage](t, rec).Storage != store.MemoryInDatabase {
		t.Fatalf("back: %d %s", rec.Code, rec.Body)
	}
	list = decode[[]memory.Fact](t, do(h, "GET", facts+"?scope="+scope+"&status=active", ""))
	if len(list) != 1 || list[0].Text != "Answers stay short and plain" {
		t.Fatalf("facts after the way back: %+v", list)
	}
}

func quote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

// TestEditRepoFileTiers: the file edit is a Steer route for memory and notes, but a gated file
// or one only comments may change in is a setting: a paired device edits it only after a
// passkey check, as the setting's own route needs. A file Studio writes is never edited.
func TestEditRepoFileTiers(t *testing.T) {
	until := time.Now().Add(time.Minute)
	passkey := []remote.Passkey{{ID: "k"}}
	contexts := []struct {
		name  string
		ctx   context.Context
		check bool
	}{
		{"the host", context.Background(), true},
		{"a device without a passkey", remote.WithDevice(context.Background(), remote.Device{}), false},
		{"a device without a recent check", remote.WithDevice(context.Background(), remote.Device{Passkeys: passkey}), false},
		{"a device after a check", remote.WithDevice(context.Background(), remote.Device{Passkeys: passkey, StepUpUntil: &until}), true},
	}
	for _, c := range []struct {
		path   string
		stepUp bool // needs a passkey check on a device
		never  bool // refused for everyone
	}{
		{path: "memory/inbox.md"},
		{path: "memory/project/webshop.md"},
		{path: "one-time/2026-12-12/report.md"},
		{path: "not/in/the/layout.txt"}, // the checks refuse it, with the layout's hint
		{path: "soul.md", stepUp: true},
		{path: "teammate.yaml", stepUp: true},
		{path: "network/rules.yaml", stepUp: true},
		{path: "tasks/backup/schedule", stepUp: true},
		{path: "tools/mcp/files.yaml", stepUp: true},
		{path: "README.md", never: true},
		{path: "memory/README.md", never: true},
		{path: "memory/shared/project/webshop.md", never: true},
		{path: "activity/2026-12.csv", never: true},
		{path: "live/approvals.md", never: true},
		{path: "memory/../soul.md", never: true},
		{path: "../outside.md", never: true},
		{path: "", never: true},
	} {
		for _, cx := range contexts {
			err := mayEditRepoFile(cx.ctx, c.path)
			want := !c.never && (!c.stepUp || cx.check)
			if (err == nil) != want {
				t.Errorf("%s by %s: err = %v, want ok %v", c.path, cx.name, err, want)
				continue
			}
			var em *huma.ErrorModel
			if err != nil && c.stepUp && (!errors.As(err, &em) || em.Status != http.StatusForbidden) {
				t.Errorf("%s by %s: err = %#v, want a 403", c.path, cx.name, err)
			}
		}
	}
}
