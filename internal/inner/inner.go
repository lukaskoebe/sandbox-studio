// Package inner lets a Studio that runs in a computer of another Studio be used through a
// preview of the outer one (CONTRIBUTING.md#studio-in-studio). The outer preview keeps the
// browser's Host, <port>-<computer>.localhost, which the inner Studio would take for a preview of
// its own, and drops every cookie with a name of Studio's, both ways. So the inner Studio takes
// such a request as one to its own address, and gives its login a second cookie by another name.
// The outer Studio needs no exception for it.
package inner

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/preview"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

const (
	// Env turns this on with 1 and off with 0, whatever Detect finds.
	Env = "STUDIO_IN_STUDIO"
	// configDir is what the guest agent writes in every computer (internal/guest).
	configDir = "/etc/sandbox-studio"

	sessionCookie = "inner_" + webauth.SessionCookie
	// frameCookie is the login in the outer Studio's preview panel, whose frames are cross-site.
	frameCookie = sessionCookie + "_frame"
)

// Detect reports whether this Studio runs in a computer of another one.
func Detect() bool {
	if v := os.Getenv(Env); v != "" {
		return v == "1"
	}
	_, err := os.Stat(configDir)
	return err == nil
}

type originKey struct{}

// Origin is where the browser sees Studio when r came through the outer Studio's preview, and
// empty otherwise.
func Origin(r *http.Request) string {
	o, _ := r.Context().Value(originKey{}).(string)
	return o
}

// Around are the addresses of the outer Studio's own pages when r came through its preview: its
// preview panel shows this Studio in a frame, and so whatever this one shows in a frame.
func Around(r *http.Request) []string {
	u, err := url.Parse(Origin(r))
	if err != nil || u.Host == "" {
		return nil
	}
	port := ""
	if p := u.Port(); p != "" {
		port = ":" + p
	}
	return []string{"http://127.0.0.1" + port, "http://localhost" + port}
}

// Through reports whether a request came through the outer Studio's preview.
func Through(ctx context.Context) bool {
	o, _ := ctx.Value(originKey{}).(string)
	return o != ""
}

// Handler goes before Studio's own chain. addr is Studio's address, and own reports whether a
// computer is one of its own: a preview of that one stays a preview.
func Handler(addr string, own func(ctx context.Context, computer string) bool, next http.Handler) http.Handler {
	_, listen, _ := net.SplitHostPort(addr)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, port, ok := preview.Parse(r.Host); ok && strconv.Itoa(port) == listen && !own(r.Context(), id) {
			origin := "http://" + r.Host
			r = r.Clone(context.WithValue(r.Context(), originKey{}, origin))
			r.Host = addr
			// Any other Origin stays, for Studio to refuse.
			if strings.EqualFold(r.Header.Get("Origin"), origin) {
				r.Header.Set("Origin", "http://"+addr)
			}
		}
		takeLogin(r)
		if r.URL.Path == "/api/auth/exchange" || r.URL.Path == "/api/auth/logout" {
			w = &loginWriter{ResponseWriter: w}
		}
		next.ServeHTTP(w, r)
	})
}

// takeLogin gives r its login under the name Studio reads, unless it has one. The dev server
// (web/vite.config.ts) sends Studio's own Host, so this doesn't depend on it.
func takeLogin(r *http.Request) {
	if _, err := r.Cookie(webauth.SessionCookie); err == nil {
		return
	}
	for _, name := range []string{sessionCookie, frameCookie} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			r.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: c.Value})
			return
		}
	}
}

// loginWriter sets Studio's login cookie under the other names too.
type loginWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *loginWriter) WriteHeader(code int) {
	if !w.wrote {
		w.wrote = true
		for _, c := range (&http.Response{Header: w.Header()}).Cookies() {
			if c.Name != webauth.SessionCookie {
				continue
			}
			c.Name = sessionCookie
			http.SetCookie(w.ResponseWriter, c)
			// As the outer Studio's own cookie for a framed preview (webauth.servePreviewLogin):
			// browsers take Secure on *.localhost.
			c.Name, c.SameSite, c.Secure, c.Partitioned = frameCookie, http.SameSiteNoneMode, true, true
			http.SetCookie(w.ResponseWriter, c)
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *loginWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *loginWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
