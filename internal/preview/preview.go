// Package preview serves http://<port>-<sandbox-id>.localhost:<studio-port>/ by proxying to
// that port inside the sandbox over the guest-agent channel. Each preview is its own
// origin, so a page in one sandbox can't read another's or Studio's.
package preview

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// DialFunc connects to a loopback port inside a sandbox.
type DialFunc func(ctx context.Context, sandboxID string, port int) (net.Conn, error)

// Parse extracts the sandbox ID and port from a preview Host header:
// <port>-<sandbox-id>.localhost, or <port>-<sandbox-id>-<key>.localhost for a preview whose
// host carries its key (webauth.Auth.KeyedHost).
func Parse(hostport string) (id string, port int, ok bool) {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	label, ok := strings.CutSuffix(strings.ToLower(host), ".localhost")
	if !ok || strings.Contains(label, ".") {
		return "", 0, false
	}
	p, id, ok := strings.Cut(label, "-")
	if !ok || id == "" {
		return "", 0, false
	}
	if i, key, keyed := strings.Cut(id, "-"); keyed {
		if i == "" || key == "" || strings.Contains(key, "-") {
			return "", 0, false
		}
		id = i
	}
	port, err := strconv.Atoi(p)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, false
	}
	return id, port, true
}

// keyed reports whether a preview host carries its key.
func keyed(hostport string) bool {
	host, _, _ := strings.Cut(hostport, ".")
	return strings.Count(host, "-") == 2
}

// CountFunc is told of each request a preview answered, with the status it answered; 0 is a
// connection taken over, such as a WebSocket.
type CountFunc func(sandboxID string, port, status int)

// Route sends preview hosts to a proxy and everything else to next. count, if set, is told
// of each request a preview answered. logins are the basic auth sign-ins given in Studio.
// redirects point the addresses of the computer an app sends at its previews (redirect.go).
func Route(dial DialFunc, count CountFunc, logins *Logins, redirects *Redirects, next http.Handler) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			id, port, _ := Parse(pr.In.Host)
			// The upstream "host" is only a key for dialing and connection pooling.
			pr.SetURL(&url.URL{Scheme: "http", Host: net.JoinHostPort(id, strconv.Itoa(port))})
			pr.Out.Host = pr.In.Host
			if isWorkerScript(pr.In) || webauth.WorkerToken(pr.In.Context()) != "" || isNavigation(pr.In) {
				// Without the browser's Accept-Encoding the transport asks for gzip itself and
				// hands back the decoded body, which guardWorker, withWorkerToken and patchPage
				// can change.
				pr.Out.Header.Del("Accept-Encoding")
			}
			stripStudioCookies(pr.Out.Header)
			pr.Out.Header.Del(webauth.ShownAtHeader)
			if c, ok := logins.get(id, port); ok && pr.Out.Header.Get("Authorization") == "" {
				pr.Out.SetBasicAuth(c.user, c.pass)
			}
			pr.SetXForwarded()
		},
		ModifyResponse: func(resp *http.Response) error {
			o, _ := redirects.originOf(resp.Request)
			filterGuestCookies(resp.Header, o.ownDomain)
			if resp.StatusCode == http.StatusUnauthorized {
				// The sign-in given in Studio was refused: Studio asks again.
				id, port, _ := Parse(resp.Request.Host)
				c, ok := logins.get(id, port)
				user, pass, sent := resp.Request.BasicAuth()
				refused := ok && sent && (login{user, pass}) == c
				if refused {
					logins.forgetIf(id, port, c)
				}
				if askInStudio(resp, refused) {
					return nil
				}
			}
			if keyed(resp.Request.Host) && resp.Header.Get("Referrer-Policy") == "" {
				// The host is the preview's key: it goes to no other site in a Referer.
				resp.Header.Set("Referrer-Policy", "same-origin")
			}
			if redirects.redirect(resp) {
				return nil
			}
			token := webauth.WorkerToken(resp.Request.Context())
			if isWorkerScript(resp.Request) || token != "" {
				return guardWorker(resp, isWorkerScript(resp.Request), token)
			}
			if isNavigation(resp.Request) {
				patchPage(resp)
			}
			return nil
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				id, p, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				port, _ := strconv.Atoi(p)
				return dial(ctx, id, port)
			},
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     30 * time.Second,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			_, port, _ := Parse(r.Host)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>Preview unavailable</title>
<body style="font:15px system-ui;margin:3rem;color:#444"><h1 style="font-size:1.2rem">Nothing answered on port %d</h1>
<p>Start a server in the sandbox that listens on port %d, then reload.</p><p style="color:#999">%s</p>`,
				port, port, html.EscapeString(err.Error()))
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, port, ok := Parse(r.Host); ok {
			if at := webauth.ShownAt(r); at != "" {
				r = r.WithContext(webauth.WithShownAt(r.Context(), at))
			}
			if count == nil {
				proxy.ServeHTTP(w, r)
				return
			}
			rec := &statusRecorder{ResponseWriter: w}
			proxy.ServeHTTP(rec, r)
			count(id, port, rec.status)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// statusRecorder keeps the status a preview answered. Unwrap lets http.ResponseController
// reach the connection, for flushing and for upgrades.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 || r.status < 200 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// stripStudioCookies keeps preview authentication credentials away from the guest while
// leaving the preview application's own cookies intact.
func stripStudioCookies(header http.Header) {
	values := header.Values("Cookie")
	if len(values) == 0 {
		return
	}
	header.Del("Cookie")
	for _, value := range values {
		parts := strings.Split(value, ";")
		kept := parts[:0]
		for _, part := range parts {
			cookieName, _, ok := strings.Cut(strings.TrimSpace(part), "=")
			cookieName = strings.TrimSpace(cookieName)
			if ok && cookieName != webauth.SessionCookie && cookieName != webauth.PreviewCookie && cookieName != webauth.PreviewFrameCookie {
				kept = append(kept, part)
			}
		}
		if len(kept) > 0 {
			header.Add("Cookie", strings.Join(kept, ";"))
		}
	}
}

// filterGuestCookies prevents guest responses from setting Studio's authentication cookies
// or cookies scoped to sibling preview/Studio hosts. Host-only application cookies pass
// through unchanged. A cookie whose Domain is the computer's, such as Domain=localhost, or the
// preview's own host (own reports which), becomes host-only on the preview: in the computer it
// would reach every port of localhost, here it reaches this preview.
func filterGuestCookies(header http.Header, own func(domain string) bool) {
	values := header.Values("Set-Cookie")
	if len(values) == 0 {
		return
	}
	header.Del("Set-Cookie")
	for _, value := range values {
		if kept, ok := guestCookie(value, own); ok {
			header.Add("Set-Cookie", kept)
		}
	}
}

// guestCookie is a Set-Cookie value as the browser may get it, and false if it may not.
func guestCookie(value string, own func(domain string) bool) (string, bool) {
	parts := strings.Split(value, ";")
	name, _, hasValue := strings.Cut(strings.TrimSpace(parts[0]), "=")
	name = strings.TrimSpace(name)
	if hasValue && (name == webauth.SessionCookie || name == webauth.PreviewCookie || name == webauth.PreviewFrameCookie) {
		return "", false
	}
	kept := parts[:1]
	for _, part := range parts[1:] {
		attribute, domain, _ := strings.Cut(strings.TrimSpace(part), "=")
		if strings.EqualFold(strings.TrimSpace(attribute), "domain") {
			if own == nil || !own(domain) {
				return "", false
			}
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, ";"), true
}

// workerGuard runs before a preview's service worker's own fetch handlers: Studio's paths, such
// as the preview login, always go to the network. A worker that answered navigations from its
// cache would otherwise keep the login from reaching Studio, and the preview from signing in
// again once its cookie expires.
const workerGuard = `self.addEventListener("fetch",function(e){if(new URL(e.request.url).pathname.indexOf("/__studio/")===0)e.stopImmediatePropagation()});`

// maxWorkerScript bounds the service worker scripts Studio reads to guard; larger ones pass
// through unchanged.
const maxWorkerScript = 16 << 20

// isWorkerScript reports a browser's fetch of a service worker's main script, for
// registration or an update check.
func isWorkerScript(r *http.Request) bool {
	return r != nil && r.Header.Get("Service-Worker") == "script"
}

// guardWorker puts workerGuard in front of a service worker's main script, after a "use
// strict" directive so that the script stays strict. It goes on the script's first line, so
// that only that line's columns move in a source map. A module worker's scripts that came in
// by its capability pass it on to their static imports.
func guardWorker(resp *http.Response, main bool, token string) error {
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWorkerScript+1))
	resp.Body.Close()
	if err != nil {
		return err
	}
	if len(body) <= maxWorkerScript {
		if token != "" {
			body = withWorkerToken(body, token)
		}
		if main {
			body = guardScript(body)
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", fmt.Sprint(len(body)))
	return nil
}

func guardScript(script []byte) []byte {
	at := 0
	trimmed := bytes.TrimLeft(script, " \t\r\n\ufeff")
	for _, d := range []string{`"use strict"`, `'use strict'`} {
		if rest, ok := bytes.CutPrefix(trimmed, []byte(d)); ok {
			at = len(script) - len(rest)
			if len(rest) > 0 && rest[0] == ';' {
				at++
			}
			break
		}
	}
	out := make([]byte, 0, len(script)+len(workerGuard)+1)
	out = append(out, script[:at]...)
	if at > 0 {
		out = append(out, ';')
	}
	out = append(out, workerGuard...)
	return append(out, script[at:]...)
}
