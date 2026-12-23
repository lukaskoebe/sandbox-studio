package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

func previewFixture(t *testing.T) (http.Handler, *Server, store.Environment, store.Sandbox) {
	t.Helper()
	h, s := newTestServer(t)
	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "preview-test")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	return h, s, env, sb
}

func previewTestAuth(t *testing.T, isPreview func(string) bool) *webauth.Auth {
	t.Helper()
	auth, err := webauth.New([]byte("0123456789abcdef0123456789abcdef"), isPreview)
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func TestOpenPreviewTicket(t *testing.T) {
	h, s, env, sb := previewFixture(t)
	var issuedHost string
	wantHost := "3000-" + sb.ID + ".localhost:7878"
	s.Auth = previewTestAuth(t, func(host string) bool {
		issuedHost = host
		return host == wantHost
	})

	path := "/api/environments/" + url.PathEscape(env.ID) + "/sandboxes/" + url.PathEscape(sb.ID) + "/previews/3000/open"
	rec := do(h, http.MethodPost, "http://localhost:7878"+path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("open preview: got %d, want %d (%s)", rec.Code, http.StatusOK, rec.Body)
	}
	var body previewOpenBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v (%s)", err, rec.Body)
	}
	u, err := url.Parse(body.URL)
	if err != nil {
		t.Fatalf("parse preview URL %q: %v", body.URL, err)
	}
	if u.Scheme != "http" || u.Host != wantHost || u.Path != "/__studio/preview-login" {
		t.Fatalf("preview URL: got %q, want http://%s/__studio/preview-login?token=...", body.URL, wantHost)
	}
	if u.Query().Get("token") == "" || issuedHost != wantHost || u.Query().Has("embed") {
		t.Fatalf("ticket: token present=%v, issued host=%q, want %q", u.Query().Get("token") != "", issuedHost, wantHost)
	}

	// The chat's preview panel asks for an embeddable login.
	rec = do(h, http.MethodPost, "http://localhost:7878"+path+"?embed=true", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("open embedded preview: %d %s", rec.Code, rec.Body)
	}
	if u, err := url.Parse(body.URL); err != nil || u.Query().Get("embed") != "1" || u.Query().Get("token") == "" {
		t.Fatalf("embedded preview URL %q", body.URL)
	}
}

// Another Studio that shows this one is told in its own port; nothing else can be named.
func TestOpenPreviewShownAtAnotherStudio(t *testing.T) {
	h, s, env, sb := previewFixture(t)
	s.Auth = previewTestAuth(t, func(string) bool { return true })
	for at, port := range map[string]string{
		"studio-nas.localhost:9000":  "9000",
		"evil.example:9000":          "7878",
		"studio-nas.localhost:9000/": "7878",
		"studio-nas.localhost":       "7878",
		"":                           "7878",
	} {
		req := httptest.NewRequest(http.MethodPost, "http://localhost:7878/api/environments/"+env.ID+"/sandboxes/"+sb.ID+"/previews/3000/open", nil)
		req.Header.Set(webauth.ShownAtHeader, at)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if want := `"url":"http://3000-` + sb.ID + ".localhost:" + port + "/"; rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("shown at %q: %d %s", at, rec.Code, rec.Body)
		}
	}
}

func TestOpenPreviewLandsOnAPath(t *testing.T) {
	h, s, env, sb := previewFixture(t)
	s.Auth = previewTestAuth(t, func(string) bool { return true })
	path := "http://localhost:7878/api/environments/" + url.PathEscape(env.ID) + "/sandboxes/" + url.PathEscape(sb.ID) + "/previews/5173/open"

	rec := do(h, http.MethodPost, path+"?path="+url.QueryEscape("/login?tab=2"), "")
	var body previewOpenBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("open preview with a path: %d %s", rec.Code, rec.Body)
	}
	if u, err := url.Parse(body.URL); err != nil || u.Query().Get("next") != "/login?tab=2" {
		t.Fatalf("preview URL %q, want next=/login?tab=2", body.URL)
	}

	// The root needs no next, and a path that leaves the host is refused.
	rec = do(h, http.MethodPost, path+"?path=%2F", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("open preview at the root: %d %s", rec.Code, rec.Body)
	}
	if u, _ := url.Parse(body.URL); u.Query().Has("next") {
		t.Fatalf("root preview URL %q has next", body.URL)
	}
	for _, bad := range []string{"//evil.example/", "https://evil.example/", "login"} {
		if rec := do(h, http.MethodPost, path+"?path="+url.QueryEscape(bad), ""); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("path %q: got %d, want 422", bad, rec.Code)
		}
	}
}

func TestOpenPreviewValidatesSandboxEnvironment(t *testing.T) {
	h, s, _, sb := previewFixture(t)
	other, err := s.Store.CreateEnvironment(context.Background(), "other-preview-test")
	if err != nil {
		t.Fatal(err)
	}
	s.Auth = previewTestAuth(t, func(string) bool { return true })

	path := "/api/environments/" + url.PathEscape(other.ID) + "/sandboxes/" + url.PathEscape(sb.ID) + "/previews/3000/open"
	rec := do(h, http.MethodPost, "http://localhost:7878"+path, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-environment sandbox: got %d, want %d (%s)", rec.Code, http.StatusNotFound, rec.Body)
	}
}

func TestOpenPreviewRejectsInvalidPort(t *testing.T) {
	h, s, env, sb := previewFixture(t)
	s.Auth = previewTestAuth(t, func(string) bool { return true })

	for _, port := range []string{"0", "65536"} {
		path := "/api/environments/" + url.PathEscape(env.ID) + "/sandboxes/" + url.PathEscape(sb.ID) + "/previews/" + port + "/open"
		rec := do(h, http.MethodPost, "http://localhost:7878"+path, "")
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("port %s: got %d, want %d (%s)", port, rec.Code, http.StatusUnprocessableEntity, rec.Body)
		}
	}
}

func TestOpenPreviewWithoutAuthIsUnavailable(t *testing.T) {
	h, _, env, sb := previewFixture(t)
	path := "/api/environments/" + url.PathEscape(env.ID) + "/sandboxes/" + url.PathEscape(sb.ID) + "/previews/3000/open"
	rec := do(h, http.MethodPost, "http://localhost:7878"+path, "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("open preview without auth: got %d, want %d (%s)", rec.Code, http.StatusServiceUnavailable, rec.Body)
	}
}
