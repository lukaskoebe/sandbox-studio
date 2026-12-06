package remote

import (
	"net/http"
	"strings"
)

// Guard is the remote listener's first check, before any cookie is read:
//
//   - the Host must be one of the certificate's names with the listener's port, else 421. A
//     DNS-rebinding name fails here, and so do localhost and the preview and DevTools hosts:
//     nothing on this listener is routed by Host;
//   - unsafe methods and WebSocket upgrades need an Origin of exactly https://<host>, else 403;
//   - API requests a browser marks as coming from another site (Sec-Fetch-Site) get 403. Pages
//     aren't checked, so a link from elsewhere still opens Studio.
//
// hosts returns the Host values allowed now, lowercase, as the listener's certificate names
// them.
func Guard(hosts func() []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(r.Host)
		if !allowedHost(hosts(), host) {
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		origin := r.Header.Get("Origin")
		if Upgrade(r) || !safeMethod(r.Method) {
			if !strings.EqualFold(origin, "https://"+host) {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		if isAPIPath(r.URL.Path) {
			switch r.Header.Get("Sec-Fetch-Site") {
			case "", "same-origin", "none":
			default:
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
		}
		// Another site can't frame Studio to steer a tap, nor see where the phone came from.
		h := w.Header()
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func allowedHost(allowed []string, host string) bool {
	for _, h := range allowed {
		if host == h {
			return true
		}
	}
	return false
}

func isAPIPath(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// Upgrade reports whether r asks to become a WebSocket.
func Upgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		headerHasToken(r.Header.Values("Connection"), "upgrade")
}

func headerHasToken(values []string, token string) bool {
	for _, v := range values {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}
