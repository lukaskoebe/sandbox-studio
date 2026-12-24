package tui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	studios "github.com/lukaskoebe/sandbox-studio/internal/connected"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// The terminal reaches a Studio that this computer's connects to by its name there, signs in as a
// browser does, and its session ends with the one here.
func TestConnectThroughThisStudio(t *testing.T) {
	near := startStudio(t)
	var srv *httptest.Server
	signedOut := false
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		port := srv.URL[strings.LastIndexByte(srv.URL, ':')+1:]
		far := webauth.StudioHost("nas", port)
		answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case r.Host == far && r.URL.Path == webauth.StudioLoginPath:
			if r.URL.Query().Get("token") != "once" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: webauth.StudioCookie, Value: "there"})
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<!doctype html>"))
		case r.Host == far:
			if c, err := r.Cookie(webauth.StudioCookie); err != nil || c.Value != "there" || len(r.Cookies()) != 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			answer([]map[string]string{{"id": "main", "name": "Home lab"}})
		case r.URL.Path == "/api/studios":
			answer([]studios.Studio{{ID: "nas", Name: "Attic", Host: "me@nas.lan"}, {ID: "desk", Name: "Desk"}, {ID: "desk-2", Name: "desk"}})
		case r.URL.Path == "/api/studios/nas/open":
			answer(map[string]string{"url": "http://" + far + webauth.StudioLoginPath + "?token=once&next="})
		default:
			if r.URL.Path == "/api/auth/logout" {
				signedOut = true
			}
			// The rest is this computer's own Studio.
			r.Host = near.Addr
			httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: near.Addr}).ServeHTTP(w, r)
		}
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	ctx := context.Background()
	for _, name := range []string{"nas", "attic", "me@nas.lan"} {
		c, err := ConnectThrough(ctx, addr, near.Control, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		envs, err := c.Environments(ctx)
		if err != nil || len(envs) != 1 || envs[0].Name != "Home lab" {
			t.Errorf("%s: %+v, %v", name, envs, err)
		}
		if !strings.HasPrefix(c.URL(), "http://studio-nas.localhost:") {
			t.Errorf("URL = %s", c.URL())
		}
		signedOut = false
		if err := c.Close(ctx); err != nil || !signedOut {
			t.Errorf("Close = %v, signed out %v", err, signedOut)
		}
	}
	if _, err := ConnectThrough(ctx, addr, near.Control, "cellar"); !errors.Is(err, ErrNoStudio) || !strings.Contains(err.Error(), "nas, desk") {
		t.Errorf("an unknown name = %v", err)
	}
	if _, err := ConnectThrough(ctx, addr, near.Control, "Desk"); err == nil || !strings.Contains(err.Error(), "desk or desk-2") {
		t.Errorf("a name of two = %v", err)
	}
}
