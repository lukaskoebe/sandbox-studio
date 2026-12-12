package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/envrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

const testWebSpec = "# Web app\nresources:\n  cpus: 2\n  memory: 4GiB\ntools:\n  node: \"22\"\n"

// TestTemplateSourcesAndPrices: a template source and the model prices are settings like the
// others: kept in the database and checked, moved into the environment's repository as
// templates/<name>/ and pricing.yaml, a page's change the user's commit, a file's edit applied
// as far as it changed (a row the file never had stays), a change that needs a build marked so
// and nothing built, a setup script in two places refused, and the way back.
func TestTemplateSourcesAndPrices(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.EnvRepo = &envrepo.Service{Store: s.Store, Repos: s.Git, Files: EnvFiles{S: s}, Log: s.Log}
	s.Git.EnvLanded, s.Git.EnvProposal = s.EnvRepo.Landed, s.EnvRepo.Proposal
	env := newEnvironment(t, s, "work")
	if _, err := s.Store.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: "api", Kind: "anthropic_api"}, nil); err != nil {
		t.Fatal(err)
	}
	base := testOrigin + "/api/environments/" + env.ID
	repo := base + "/settings/repository"
	jsonBody := func(v any) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	want := func(rec interface{ Result() *http.Response }, what string, code int) {
		t.Helper()
		if c := rec.Result().StatusCode; c != code {
			t.Fatalf("%s: %d", what, c)
		}
	}
	sources := func() map[string]TemplateSourceView {
		t.Helper()
		out := map[string]TemplateSourceView{}
		for _, v := range decode[[]TemplateSourceView](t, do(h, "GET", base+"/template-sources", "")) {
			out[v.Name] = v
		}
		return out
	}
	prices := func() map[string]store.ModelPrice {
		t.Helper()
		out := map[string]store.ModelPrice{}
		for _, p := range decode[ModelPricesView](t, do(h, "GET", base+"/model-prices", "")).Prices {
			out[p.Model] = p
		}
		return out
	}
	file := func(p string) RepoFile {
		t.Helper()
		rec := do(h, "GET", repo+"/file?path="+p, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("read %s: %d %s", p, rec.Code, rec.Body)
		}
		return decode[RepoFile](t, rec)
	}

	// In the database: checked, kept as written, and needing a build.
	want(do(h, "PUT", base+"/template-sources/web", jsonBody(map[string]string{"spec": testWebSpec})), "a source", http.StatusOK)
	if v := sources()["web"]; v.Status != SourceNeedsBuild || v.Stack != "node-22" || v.Spec != testWebSpec {
		t.Fatalf("web: %+v", v)
	}
	for what, c := range map[string]struct{ name, spec string }{
		"a name with capitals": {"Web", testWebSpec}, "a name with a dot": {"web.1", testWebSpec}, "an unknown key": {"web", testWebSpec + "nested: true\n"},
	} {
		rec := do(h, "PUT", base+"/template-sources/"+c.name, jsonBody(map[string]string{"spec": c.spec}))
		if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Body)
		}
	}
	want(do(h, "PUT", base+"/model-prices", `{"prices":[{"model":"claude-haiku-4-5","input":0.8,"output":4}]}`), "prices", http.StatusOK)
	for what, body := range map[string]string{
		"a free model": `{"prices":[{"model":"m","input":0,"output":4}]}`, "a dear model": `{"prices":[{"model":"m","input":1,"output":1001}]}`,
		"two prices":           `{"prices":[{"model":"m","input":1,"output":1},{"model":"m","input":2,"output":2}]}`,
		"a model with a space": `{"prices":[{"model":"a b","input":1,"output":1}]}`,
	} {
		if rec := do(h, "PUT", base+"/model-prices", body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Body)
		}
	}
	if p := prices(); len(p) != 1 || p["claude-haiku-4-5"].Input != 0.8 {
		t.Fatalf("prices after the refusals: %+v", p)
	}

	// The move: the source as written, and the prices.
	want(do(h, "PUT", base+"/settings/storage", `{"storage":"repository"}`), "move", http.StatusOK)
	if got := file("templates/web/template.yaml").Text; got != testWebSpec {
		t.Fatalf("template.yaml:\n%s", got)
	}
	if got := file(studiorepo.EnvPricingFile).Text; !strings.Contains(got, "currency: USD") || !strings.Contains(got, "claude-haiku-4-5:\n    input-per-million: 0.8\n    output-per-million: 4") {
		t.Fatalf("pricing.yaml:\n%s", got)
	}

	// A page's change is the user's commit of the files it changed.
	want(do(h, "PUT", base+"/template-sources/api", jsonBody(map[string]string{"spec": "resources:\n  cpus: 1\n"})), "another source", http.StatusOK)
	if got := file("templates/api/template.yaml").Text; got != "resources:\n  cpus: 1\n" {
		t.Fatalf("api's template.yaml: %q", got)
	}
	log := decode[RepoLog](t, do(h, "GET", repo+"/log", ""))
	if log.Commits[0].By != "you" || !strings.Contains(log.Commits[0].Subject, "templates/api/template.yaml") {
		t.Fatalf("log: %+v", log.Commits[0])
	}
	want(do(h, "PUT", base+"/model-prices", `{"prices":[{"model":"claude-haiku-4-5","input":0.8,"output":4},{"model":"example/model-7b","input":0.1,"output":0.2}]}`), "prices", http.StatusOK)
	if got := file(studiorepo.EnvPricingFile).Text; !strings.Contains(got, "example/model-7b") {
		t.Fatalf("pricing.yaml after a page's change:\n%s", got)
	}

	// Rows the files never had: written past the repository, as an older Studio might have.
	if err := s.Store.SetModelPrices(ctx, env.ID, []store.ModelPrice{{Model: "kept-model", Input: 3, Output: 3}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetTemplateSpec(ctx, env.ID, "kept", "resources:\n  cpus: 1\n"); err != nil {
		t.Fatal(err)
	}

	// An edit of template.yaml: its plan marks more CPUs and says it needs a build; the commit
	// changes that source alone, and builds nothing.
	f := file("templates/web/template.yaml")
	text := strings.Replace(f.Text, "cpus: 2", "cpus: 4", 1)
	plan := decode[EnvPlan](t, do(h, "POST", repo+"/plan", jsonBody(map[string]string{"path": "templates/web/template.yaml", "text": text})))
	var lines []string
	for _, it := range plan.Items {
		lines = append(lines, it.Text)
	}
	if !plan.Relaxes || !strings.Contains(strings.Join(lines, "\n"), "web: cpus: 2 → 4") || !strings.Contains(strings.Join(lines, "\n"), "needs a build") {
		t.Fatalf("plan: %+v", plan)
	}
	rec := do(h, "PUT", repo+"/file", jsonBody(map[string]string{"path": "templates/web/template.yaml", "text": text, "base": f.Blob}))
	if rec.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body)
	}
	all := sources()
	if v := all["web"]; v.Spec != text || v.Status != SourceNeedsBuild {
		t.Fatalf("web after the edit: %+v", v)
	}
	if _, ok := all["kept"]; !ok {
		t.Fatal("a source the files never had went")
	}
	if jobs, _ := s.Store.BuildJobs(ctx, env.ID, 10); len(jobs) != 0 {
		t.Fatalf("an edit started a build: %+v", jobs)
	}

	// setup.sh beside it, a new file: the build source takes it as its setup.
	rec = do(h, "PUT", repo+"/file", jsonBody(map[string]string{"path": "templates/web/setup.sh", "text": "corepack enable\n", "base": ""}))
	if rec.Code != http.StatusOK {
		t.Fatalf("setup.sh: %d %s", rec.Code, rec.Body)
	}
	if v := sources()["web"]; v.Setup != "corepack enable\n" || !strings.Contains(v.Source, "setup: |\n  corepack enable") {
		t.Fatalf("web with setup.sh: %+v", v)
	}
	// A setup under setup: as well is refused, and nothing changes.
	f = file("templates/web/template.yaml")
	rec = do(h, "PUT", repo+"/file", jsonBody(map[string]string{"path": "templates/web/template.yaml", "text": f.Text + "setup: make\n", "base": f.Blob}))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "both") {
		t.Fatalf("setup twice: %d %s", rec.Code, rec.Body)
	}
	if v := sources()["web"]; strings.Contains(v.Spec, "setup: make") {
		t.Fatal("a refused edit reached the source")
	}
	// So is it from the page, which keeps setup.sh.
	if rec := do(h, "PUT", base+"/template-sources/web", jsonBody(map[string]string{"spec": testWebSpec + "setup: make\n"})); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("setup twice from the page: %d %s", rec.Code, rec.Body)
	}

	// An edit of pricing.yaml: what it changes, and a price it never had stays.
	f = file(studiorepo.EnvPricingFile)
	text = strings.Replace(f.Text, "input-per-million: 0.8", "input-per-million: 0.5", 1)
	text = text[:strings.Index(text, "  example/model-7b:")]
	plan = decode[EnvPlan](t, do(h, "POST", repo+"/plan", jsonBody(map[string]string{"path": studiorepo.EnvPricingFile, "text": text})))
	if !plan.Relaxes || len(plan.Items) != 2 {
		t.Fatalf("pricing plan: %+v", plan)
	}
	rec = do(h, "PUT", repo+"/file", jsonBody(map[string]string{"path": studiorepo.EnvPricingFile, "text": text, "base": f.Blob}))
	if rec.Code != http.StatusOK {
		t.Fatalf("pricing edit: %d %s", rec.Code, rec.Body)
	}
	if p := prices(); p["claude-haiku-4-5"].Input != 0.5 || p["kept-model"].Input != 3 || p["example/model-7b"].Model != "" {
		t.Fatalf("prices after the edit: %+v", p)
	}
	bad := strings.Replace(text, "input-per-million: 0.5", "input-per-million: -1", 1)
	f = file(studiorepo.EnvPricingFile)
	if rec := do(h, "PUT", repo+"/file", jsonBody(map[string]string{"path": studiorepo.EnvPricingFile, "text": bad, "base": f.Blob})); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a negative price: %d %s", rec.Code, rec.Body)
	}

	// Deleting a source from the page commits its folder away, setup.sh too.
	want(do(h, "DELETE", base+"/template-sources/web", ""), "delete", http.StatusNoContent)
	tree := decode[RepoTree](t, do(h, "GET", repo+"/tree", ""))
	if slices.ContainsFunc(tree.Files, func(e studiorepo.RepoFileEntry) bool { return strings.HasPrefix(e.Path, "templates/web/") }) {
		t.Fatalf("templates/web/ after its delete: %+v", tree.Files)
	}
	if _, ok := sources()["web"]; ok {
		t.Fatal("the source stayed")
	}

	// The way back: the rows are what the files said, and a page commits nothing.
	want(do(h, "PUT", base+"/settings/storage", `{"storage":"database"}`), "move back", http.StatusOK)
	before := decode[RepoLog](t, do(h, "GET", repo+"/log", "")).Commits[0].Hash
	want(do(h, "PUT", base+"/template-sources/api", jsonBody(map[string]string{"spec": "resources:\n  cpus: 2\n"})), "a page after moving back", http.StatusOK)
	if after := decode[RepoLog](t, do(h, "GET", repo+"/log", "")).Commits[0].Hash; after != before {
		t.Fatal("a page committed after moving back")
	}
	if v := sources()["api"]; v.Spec != "resources:\n  cpus: 2\n" {
		t.Fatalf("api after moving back: %+v", v)
	}
}

// TestTemplateSourcesGuards: credential-shaped text is refused on save in either storage, and a
// source the database has from before names its file when it stops the move; the template
// limit counts specs alone, and holds; a new template doesn't replace one of its name; a price
// for a model no provider calls is marked, and kept; a template whose file didn't apply on main
// isn't built.
func TestTemplateSourcesGuards(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.EnvRepo = &envrepo.Service{Store: s.Store, Repos: s.Git, Files: EnvFiles{S: s}, Log: s.Log}
	s.Git.EnvLanded, s.Git.EnvProposal = s.EnvRepo.Landed, s.EnvRepo.Proposal
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID
	repo := base + "/settings/repository"
	spec := func(text string) string {
		b, _ := json.Marshal(map[string]string{"spec": text})
		return string(b)
	}
	key := "sk-ant-api03-" + strings.Repeat("A", 40)
	secret := "resources:\n  cpus: 1\nsetup: |\n  export TOKEN=" + key + "\n"

	// A credential in a spec: refused with its line, in the database as in the repository.
	rec := do(h, "PUT", base+"/template-sources/web", spec(secret))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "templates/web/template.yaml:4") {
		t.Fatalf("a credential in the database: %d %s", rec.Code, rec.Body)
	}
	// One from before, written past the check: the move names its file.
	if err := s.Store.SetTemplateSpec(ctx, env.ID, "old", secret); err != nil {
		t.Fatal(err)
	}
	rec = do(h, "PUT", base+"/settings/storage", `{"storage":"repository"}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "templates/old/template.yaml") {
		t.Fatalf("the move with a credential: %d %s", rec.Code, rec.Body)
	}
	if err := s.Store.DeleteTemplateSource(ctx, env.ID, "old"); err != nil {
		t.Fatal(err)
	}

	// The limit counts templates with a spec; a setup script alone isn't one.
	if err := s.Store.SetTemplateSetup(ctx, env.ID, "setup-only", "make\n"); err != nil {
		t.Fatal(err)
	}
	for i := range store.MaxTemplateSources - 1 {
		if err := s.Store.SetTemplateSpec(ctx, env.ID, fmt.Sprintf("t%d", i), "resources:\n  cpus: 1\n"); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan int, 2)
	for _, name := range []string{"a", "b"} {
		go func() { results <- do(h, "PUT", base+"/template-sources/"+name, spec("resources:\n  cpus: 1\n")).Code }()
	}
	if a, b := <-results, <-results; a+b != http.StatusOK+http.StatusUnprocessableEntity {
		t.Fatalf("two saves at the limit: %d and %d", a, b)
	}
	n := 0
	for _, v := range decode[[]TemplateSourceView](t, do(h, "GET", base+"/template-sources", "")) {
		if v.Spec != "" {
			n++
		}
	}
	if n != store.MaxTemplateSources {
		t.Fatalf("%d templates", n)
	}
	// Changing one at the limit is fine.
	if rec := do(h, "PUT", base+"/template-sources/t0", spec("resources:\n  cpus: 2\n")); rec.Code != http.StatusOK {
		t.Fatalf("a change at the limit: %d %s", rec.Code, rec.Body)
	}

	// A new template of a name that has one: 409, and the one there stays.
	if rec := do(h, "PUT", base+"/template-sources/t1?new=true", spec("resources:\n  cpus: 8\n")); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "t1") {
		t.Fatalf("a new template over one: %d %s", rec.Code, rec.Body)
	}
	if src, _ := s.Store.TemplateSource(ctx, env.ID, "t1"); src.Spec != "resources:\n  cpus: 1\n" {
		t.Fatalf("t1 was replaced: %+v", src)
	}

	// Prices: one for a model a provider calls, one for none.
	if _, err := s.Store.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: "api", Kind: "anthropic_api"}, nil); err != nil {
		t.Fatal(err)
	}
	if rec := do(h, "PUT", base+"/model-prices", `{"prices":[{"model":"claude-haiku-4-5","input":1,"output":5},{"model":"no-such-model","input":1,"output":1}]}`); rec.Code != http.StatusOK {
		t.Fatalf("prices: %d %s", rec.Code, rec.Body)
	}
	if v := decode[ModelPricesView](t, do(h, "GET", base+"/model-prices", "")); len(v.Prices) != 2 || !slices.Equal(v.Models, []string{"claude-haiku-4-5"}) {
		t.Fatalf("prices view: %+v", v)
	}

	// Into the repository: the pricing plan marks the price no provider's model takes.
	for i := range store.MaxTemplateSources {
		_ = s.Store.DeleteTemplateSource(ctx, env.ID, fmt.Sprintf("t%d", i))
	}
	_ = s.Store.DeleteTemplateSource(ctx, env.ID, "setup-only")
	if rec := do(h, "PUT", base+"/settings/storage", `{"storage":"repository"}`); rec.Code != http.StatusOK {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	text := "currency: USD\nmodels:\n  claude-haiku-4-5:\n    input-per-million: 0.5\n    output-per-million: 5\n  no-such-model:\n    input-per-million: 0.5\n    output-per-million: 1\n"
	plan := decode[EnvPlan](t, do(h, "POST", repo+"/plan", `{"path":"pricing.yaml","text":`+strconvQuote(text)+`}`))
	var marked, plain int
	for _, it := range plan.Items {
		switch {
		case strings.HasPrefix(it.Text, "no-such-model:") && strings.Contains(it.Text, "matches no model of a provider") && !it.Relaxes:
			marked++
		case strings.HasPrefix(it.Text, "claude-haiku-4-5:") && it.Relaxes && !strings.Contains(it.Text, "matches no"):
			plain++
		}
	}
	if marked != 1 || plain != 1 {
		t.Fatalf("pricing plan: %+v", plan.Items)
	}

	// A template whose file on main didn't apply isn't built.
	if rec := do(h, "PUT", base+"/template-sources/a", spec("resources:\n  cpus: 1\n")); rec.Code != http.StatusOK {
		t.Fatalf("a: %d %s", rec.Code, rec.Body)
	}
	applied, err := s.Store.SettingsAppliedOf(ctx, env.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	applied.Pending, applied.Problem = []string{"templates/a/template.yaml"}, "the database was busy"
	if err := s.Store.SetSettingsApplied(ctx, env.ID, "", applied); err != nil {
		t.Fatal(err)
	}
	rec = do(h, "POST", base+"/template-sources/a/build", "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "templates/a/template.yaml") {
		t.Fatalf("a build of a template that didn't apply: %d %s", rec.Code, rec.Body)
	}
	if jobs, _ := s.Store.BuildJobs(ctx, env.ID, 10); len(jobs) != 0 {
		t.Fatalf("a build started: %+v", jobs)
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
