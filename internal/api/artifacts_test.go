package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

func TestTurnAt(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	turns := []store.ChatTurn{{ID: "a", StartedAt: t0}, {ID: "b", StartedAt: t0.Add(time.Hour)}}
	for when, want := range map[time.Duration]string{-time.Minute: "a", 0: "a", 30 * time.Minute: "a", time.Hour: "b", 5 * time.Hour: "b"} {
		if got := turnAt(turns, t0.Add(when)); got != want {
			t.Errorf("at %v: %q, want %q", when, got, want)
		}
	}
	// A commit's time has whole seconds; one in the second b started is b's.
	turns[1].StartedAt = t0.Add(time.Hour + 300*time.Millisecond)
	if got := turnAt(turns, t0.Add(time.Hour)); got != "b" {
		t.Errorf("in the second b started: %q", got)
	}
	if turnAt(nil, t0) != "" {
		t.Error("a turn without turns")
	}
}

// artifactsFixture is a Studio with sessions, a teammate whose Studio repository has an HTML
// artifact with a picture, a data file and a broken link, and a chat that made it.
type artifactsFixture struct {
	h       http.Handler
	s       *Server
	repo    *git.Repository
	env, tm string
	chat    store.Chat
	first   plumbing.Hash
	session *http.Cookie
}

const artifactsOrigin = "http://localhost:7878"

func newArtifactsFixture(t *testing.T) *artifactsFixture {
	t.Helper()
	_, s := newTestServer(t)
	mux := http.NewServeMux()
	s.Register(mux)
	s.Auth = previewTestAuth(t, func(string) bool { return false })
	h := Guard(s.Auth.Middleware(mux))
	repos := t.TempDir()
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: repos, Log: s.Log}
	f := &artifactsFixture{h: h, s: s}
	env := newEnvironment(t, s, "work")
	f.env = env.ID
	ctx := context.Background()
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	f.tm = tm.ID

	// A session, as a login link gives the browser.
	token := s.Auth.IssueLogin()
	rec := f.do("POST", "/api/auth/exchange", `{"token":"`+token+`"}`, "Origin", artifactsOrigin)
	if rec.Code != http.StatusNoContent || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	f.session = rec.Result().Cookies()[0]
	if f.session.SameSite != http.SameSiteStrictMode || !f.session.HttpOnly {
		t.Fatalf("the session cookie isn't Strict and HttpOnly: %+v", f.session)
	}
	if rec := f.do("PUT", f.base()+"/repository", `{"on":true}`, "Origin", artifactsOrigin); rec.Code != http.StatusOK {
		t.Fatalf("on: %d %s", rec.Code, rec.Body)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	if f.chat, err = s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: tm.ID, Harness: "claude", Title: "Disk"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.StartChatTurn(ctx, f.chat.ID, "chat", ""); err != nil {
		t.Fatal(err)
	}
	if f.repo, err = git.PlainOpen(filepath.Join(repos, env.ID, tm.ID+".git")); err != nil {
		t.Fatal(err)
	}
	main, _ := f.repo.Reference(plumbing.NewBranchReferenceName("main"), false)
	f.first = f.commit(main.Hash(), "Disk report\n\nChat: "+f.chat.ID, map[string]string{
		"one-time/2026-12-12/disk.html": `<!doctype html><html><head><title>Disk use</title>` +
			`<link rel="stylesheet" href="/_studio/theme.v1.css"></head><body><h1>Disk</h1>` +
			`<img src="pic.png"><a href="missing.html">older</a><script>fetch("data.csv")</script></body></html>`,
		"one-time/2026-12-12/pic.png":  "\x89PNG\r\n\x1a\n",
		"one-time/2026-12-12/data.csv": "day,gb\n1,31\n",
		"soul.md":                      "Be brief.\n",
	})
	f.land(f.first)
	return f
}

func (f *artifactsFixture) base() string {
	return "/api/environments/" + f.env + "/teammates/" + f.tm
}

func (f *artifactsFixture) do(method, path, body string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, artifactsOrigin+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	if f.session != nil && r.Header.Get("X-No-Cookie") == "" {
		r.AddCookie(f.session)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

// anon is a request without the session cookie, as an artifact's own page makes them.
func (f *artifactsFixture) anon(method, path string, header ...string) *httptest.ResponseRecorder {
	return f.do(method, path, "", append(header, "X-No-Cookie", "1")...)
}

func (f *artifactsFixture) commit(parent plumbing.Hash, msg string, files map[string]string) plumbing.Hash {
	content := map[string][]byte{}
	for p, c := range files {
		content[p] = []byte(c)
	}
	h, err := studiorepo.CommitFiles(f.repo.Storer, parent, content, object.Signature{Name: "Iris", Email: "iris@example.com", When: time.Now()}, msg)
	if err != nil {
		panic(err)
	}
	return h
}

func (f *artifactsFixture) land(h plumbing.Hash) {
	if err := f.repo.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName("main"), h)); err != nil {
		panic(err)
	}
}

func (f *artifactsFixture) open(t *testing.T, query string) ArtifactFile {
	t.Helper()
	rec := f.do("GET", f.base()+"/artifact?"+query, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("open %s: %d %s", query, rec.Code, rec.Body)
	}
	return decode[ArtifactFile](t, rec)
}

func TestArtifactsListAndOpen(t *testing.T) {
	f := newArtifactsFixture(t)
	var list struct {
		Artifacts []Artifact
		Truncated bool
	}
	rec := f.do("GET", f.base()+"/artifacts?chat="+f.chat.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Artifacts) != 3 {
		t.Fatalf("want the page, the picture and the table: %+v", list.Artifacts)
	}
	var page Artifact
	for _, a := range list.Artifacts {
		if a.Path == "one-time/2026-12-12/disk.html" {
			page = a
		}
	}
	turns, _ := f.s.Store.ChatTurns(context.Background(), f.chat.ID)
	if page.Kind != "html" || page.Title != "Disk use" || len(page.Versions) != 1 || page.Versions[0].By != "teammate" ||
		page.Versions[0].Turn != turns[0].ID || !page.Versions[0].New || page.Versions[0].N != 1 {
		t.Fatalf("the page: %+v", page)
	}
	if rec := f.do("GET", f.base()+"/artifacts?chat=nope", ""); rec.Code != http.StatusNotFound {
		t.Errorf("another chat: %d", rec.Code)
	}

	a := f.open(t, "path=one-time/2026-12-12/disk.html")
	if a.Commit != f.first.String() || a.Title != "Disk use" || !strings.HasPrefix(a.Base, "/a/") || a.Src != a.Base+"one-time/2026-12-12/disk.html" {
		t.Fatalf("open: %+v", a)
	}
	if len(a.Links) != 1 || !strings.Contains(a.Links[0].Message, "missing.html does not exist") {
		t.Errorf("links: %+v", a.Links)
	}
	if again := f.open(t, "path=one-time/2026-12-12/disk.html&ref="+f.first.String()); again.Base != a.Base {
		t.Errorf("the same session and commit get a new token: %s, %s", again.Base, a.Base)
	}
	if rec := f.do("GET", f.base()+"/artifact?path=one-time/2026-12-12/run.py", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a file Studio doesn't render: %d", rec.Code)
	}
	if rec := f.do("GET", f.base()+"/artifact?path=one-time/2026-12-12/nope.html", ""); rec.Code != http.StatusNotFound {
		t.Errorf("a missing file: %d", rec.Code)
	}
	if rec := f.anon("GET", f.base()+"/artifacts"); rec.Code != http.StatusUnauthorized {
		t.Errorf("the list without a session: %d", rec.Code)
	}
}

func TestArtifactAddress(t *testing.T) {
	f := newArtifactsFixture(t)
	a := f.open(t, "path=one-time/2026-12-12/disk.html")

	// The page loads without a cookie, under the policy, with Studio's frame script.
	rec := f.anon("GET", a.Src+"?theme=dark&style=quiet&x=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("page: %d %s", rec.Code, rec.Body)
	}
	h := rec.Header()
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"sandbox allow-scripts;", "default-src 'none'", "webrtc 'block'",
		"connect-src " + artifactsOrigin + a.Base + ";", "frame-ancestors " + artifactsOrigin, "form-action 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("want %q in the policy %q", want, csp)
		}
	}
	if h.Get("Content-Type") != "text/html; charset=utf-8" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Access-Control-Allow-Origin") != "*" || h.Get("Referrer-Policy") != "no-referrer" || h.Get("Set-Cookie") != "" ||
		h.Get("Allow-CSP-From") != artifactsOrigin {
		t.Errorf("headers: %v", h)
	}
	// Checked again on every use, so an address that ended isn't served from the browser's cache;
	// the version doesn't change, so the check is a 304.
	tag := h.Get("ETag")
	if h.Get("Cache-Control") != "private, no-cache" || tag == "" {
		t.Errorf("caching: %q %q", h.Get("Cache-Control"), tag)
	}
	if rec := f.anon("GET", a.Src+"?theme=dark&style=quiet&x=1", "If-None-Match", tag); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Errorf("a page the browser has: %d", rec.Code)
	}
	if rec := f.anon("GET", a.Src+"?theme=light", "If-None-Match", tag); rec.Code != http.StatusOK {
		t.Errorf("the page in another look: %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<head><script src="/_studio/frame.v1.js" data-base="`+a.Base+`" data-theme="dark" data-style="quiet"></script><title>`) {
		t.Errorf("no frame script: %s", body)
	}
	if b := f.anon("GET", a.Src+"?theme=<x>").Body.String(); strings.Contains(b, "data-theme") {
		t.Errorf("a theme Studio doesn't know: %s", b)
	}
	// Its files beside it, and the rest of its version.
	if rec := f.anon("GET", a.Base+"one-time/2026-12-12/data.csv"); rec.Code != http.StatusOK || rec.Body.String() != "day,gb\n1,31\n" ||
		rec.Header().Get("Content-Type") != "text/csv; charset=utf-8" || rec.Header().Get("Content-Security-Policy") != csp {
		t.Errorf("data: %d %v", rec.Code, rec.Header())
	}
	if rec := f.anon("GET", a.Base+"one-time/2026-12-12/pic.png"); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("picture: %d %v", rec.Code, rec.Header())
	}
	// Studio's files, under the token and on their own.
	if rec := f.anon("GET", a.Base+"_studio/theme.v1.css"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "--chart-1") {
		t.Errorf("theme under the token: %d", rec.Code)
	}
	rec = f.anon("GET", "/_studio/lib/chart-4.6.3.min.js", "Accept-Encoding", "gzip, br")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" ||
		rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Errorf("a library: %d %v", rec.Code, rec.Header())
	}
	if rec := f.anon("GET", "/_studio/frame.v1.js"); rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "" {
		t.Errorf("the frame script: %d %v", rec.Code, rec.Header())
	}
	if rec := f.anon("GET", "/_studio/nope.js"); rec.Code != http.StatusNotFound {
		t.Errorf("a file Studio doesn't have: %d", rec.Code)
	}

	// Paths out of the repository, or of the version.
	for _, p := range []string{"../../api/environments", "one-time/../../x", "%2e%2e/%2e%2e/etc/passwd", "one-time/2026-12-12/nope.html", "one-time/2026-12-12", ""} {
		rec := f.anon("GET", a.Base+p)
		if rec.Code == http.StatusOK {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
		if rec.Code == http.StatusNotFound && !strings.Contains(rec.Body.String(), "Not in this version") && !strings.Contains(rec.Body.String(), "404") {
			t.Errorf("%s: %s", p, rec.Body)
		}
	}
	if rec := f.anon("GET", "/a/nosuchtoken/one-time/2026-12-12/disk.html"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "expired") {
		t.Errorf("an unknown token: %d %s", rec.Code, rec.Body)
	}

	// Pinned to its commit: a newer version on main changes nothing under the old address.
	second := f.commit(f.first, "Day by day", map[string]string{"one-time/2026-12-12/data.csv": "day,gb\n1,31\n2,32\n"})
	f.land(second)
	if rec := f.anon("GET", a.Base+"one-time/2026-12-12/data.csv"); rec.Body.String() != "day,gb\n1,31\n" {
		t.Errorf("the old address moved: %q", rec.Body)
	}
	b := f.open(t, "path=one-time/2026-12-12/data.csv")
	if b.Base == a.Base || b.Commit != second.String() || f.anon("GET", b.Src).Body.String() != "day,gb\n1,31\n2,32\n" {
		t.Errorf("the new version: %+v", b)
	}

	// The address ends with the session.
	if rec := f.do("POST", "/api/auth/logout", "", "Origin", artifactsOrigin); rec.Code >= 300 {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body)
	}
	if rec := f.anon("GET", a.Src); rec.Code != http.StatusNotFound {
		t.Errorf("after logout: %d", rec.Code)
	}
	if rec := f.anon("GET", a.Src+"?theme=dark&style=quiet&x=1", "If-None-Match", tag); rec.Code != http.StatusNotFound {
		t.Errorf("a cached page after logout: %d", rec.Code)
	}
}

// An artifact's page has an opaque origin: the browser sends no SameSite=Strict cookie for its
// requests, and gives them Origin: null. Studio's API answers neither.
func TestArtifactPageCantCallTheAPI(t *testing.T) {
	f := newArtifactsFixture(t)
	a := f.open(t, "path=one-time/2026-12-12/disk.html")
	envs := "/api/environments"
	if rec := f.anon("GET", envs, "Origin", "null", "Sec-Fetch-Site", "cross-site"); rec.Code != http.StatusUnauthorized {
		t.Errorf("a read without the cookie: %d", rec.Code)
	}
	// Even were the cookie sent, a write from Origin: null is refused.
	if rec := f.do("POST", envs, `{"name":"x"}`, "Origin", "null"); rec.Code != http.StatusForbidden {
		t.Errorf("a write from an opaque origin: %d %s", rec.Code, rec.Body)
	}
	if rec := f.do("DELETE", f.base(), "", "Origin", "null"); rec.Code != http.StatusForbidden {
		t.Errorf("a delete from an opaque origin: %d", rec.Code)
	}
	// The token opens the artifact's version, never the API.
	if rec := f.anon("GET", envs+"?t="+strings.Trim(a.Base, "/")); rec.Code != http.StatusUnauthorized {
		t.Errorf("the token as a credential: %d", rec.Code)
	}
	if rec := f.anon("GET", a.Base+"api/environments"); rec.Code != http.StatusNotFound {
		t.Errorf("the API under the token: %d", rec.Code)
	}
	if !strings.Contains(f.anon("GET", a.Src).Header().Get("Content-Security-Policy"), "connect-src "+artifactsOrigin+a.Base+";") {
		t.Error("the page may connect past its version")
	}
}

func TestArtifactDownload(t *testing.T) {
	f := newArtifactsFixture(t)
	rec := f.do("GET", f.base()+"/artifact/download?path=one-time/2026-12-12/disk.html", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Disposition") != "attachment; filename=disk.html" {
		t.Fatalf("download: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{"downloaded from Sandbox Studio", "--chart-1", `<img src="data:image/png;base64,`, `"one-time/2026-12-12/data.csv":{`} {
		if !strings.Contains(body, want) {
			t.Errorf("want %q in the download", want)
		}
	}
	if strings.Contains(body, "frame.v1.js") {
		t.Error("the download has Studio's frame script")
	}
	if rec := f.do("GET", f.base()+"/artifact/download?path=one-time/2026-12-12/data.csv", ""); rec.Body.String() != "day,gb\n1,31\n" {
		t.Errorf("a table downloads as it is: %q", rec.Body)
	}
	if rec := f.anon("GET", f.base()+"/artifact/download?path=one-time/2026-12-12/disk.html"); rec.Code != http.StatusUnauthorized {
		t.Errorf("download without a session: %d", rec.Code)
	}
}

func TestArtifactGrantsAreBounded(t *testing.T) {
	var gs artifactGrants
	ctx := context.Background()
	first, _ := gs.grant(ctx, "e", "t", "c0")
	for i := range maxArtifactGrants + 10 {
		if _, err := gs.grant(ctx, "e", "t", "c"+string(rune('a'+i%26))+time.Duration(i).String()); err != nil {
			t.Fatal(err)
		}
	}
	if len(gs.byToken) > maxArtifactGrants || len(gs.byKey) != len(gs.byToken) {
		t.Errorf("%d grants, %d keys", len(gs.byToken), len(gs.byKey))
	}
	if _, ok := gs.lookup(first, func(*artifactGrant) bool { return true }); ok {
		t.Error("the oldest grant stays")
	}
	tok, _ := gs.grant(ctx, "e", "t", "x")
	if _, ok := gs.lookup(tok, func(*artifactGrant) bool { return false }); ok {
		t.Error("a grant whose session ended works")
	}
	if _, ok := gs.byToken[tok]; ok {
		t.Error("a dead grant is kept")
	}
}
