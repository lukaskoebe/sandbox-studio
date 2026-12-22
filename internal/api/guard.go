package api

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/inner"
)

// Guard rejects requests that could come from a web page instead of the local user:
//
//   - a Host other than a loopback name, which is how DNS-rebinding attacks arrive;
//   - unsafe methods whose Origin is a different site, e.g. a form on a preview page.
//
// It also keeps other sites from framing Studio's own pages to steer a click, as the remote
// listener's guard does: Studio's UI frames only previews and DevTools, on hosts of their own
// under .localhost that keep their own framing rules, and artifacts, which it serves from its
// own origin. A handler's own Content-Security-Policy replaces this one; X-Frame-Options stays.
func Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localHost(r.Host) {
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		// Through the preview of an outer Studio, its preview panel may frame this one.
		if mainHost(r.Host) && inner.Origin(r) == "" {
			h := w.Header()
			h.Set("Content-Security-Policy", "frame-ancestors 'self'")
			h.Set("X-Frame-Options", "SAMEORIGIN")
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if o := r.Header.Get("Origin"); o != "" && !sameOrigin(o, r) {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func localHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// mainHost reports whether a loopback hostport is Studio's own, rather than a preview's or
// DevTools', which are names under .localhost.
func mainHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return !strings.HasSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".localhost")
}

func sameOrigin(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return err == nil && u.Scheme == scheme && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" && strings.EqualFold(u.Host, r.Host)
}

// socketOrigin refuses a WebSocket upgrade whose Origin isn't this very origin, scheme
// included. coder/websocket's own check compares only the Origin's host with Host, so an
// https page would pass for http and the other way round. A request without Origin isn't from
// a browser page, and loopback lets it through; the remote listener's guard needs one.
func socketOrigin(w http.ResponseWriter, r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" && !sameOrigin(o, r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return false
	}
	return true
}
