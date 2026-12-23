// Package webauth provides host-bound authentication for the Studio web UI and
// short-lived credentials for preview hosts.
package webauth

import (
	"container/list"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// SessionCookie holds a session's ID and secret, for one loopback host (sessions.go).
	SessionCookie = "studio_session"
	// PreviewCookie stores the host-bound preview authorization.
	PreviewCookie = "studio_preview"
	// PreviewFrameCookie is the preview authorization of the chat's preview panel for its
	// service worker, which Chromium sends no partitioned cookie; see servePreviewLogin.
	PreviewFrameCookie = "studio_preview_frame"
	// DeviceCookie holds a paired device's ID and secret, on the remote listener only
	// (internal/remote). The __Host- prefix keeps it to that exact host, over HTTPS, for every
	// path. Middleware refuses requests that carry it.
	DeviceCookie = "__Host-studio_device"
	// PreviewLoginPath is where a preview host takes its one-time ticket and sets its cookies.
	PreviewLoginPath = "/__studio/preview-login"

	loginTicketLifetime   = 10 * time.Minute
	sessionLifetime       = 30 * 24 * time.Hour
	previewSessionLife    = 8 * time.Hour
	maxOutstandingTickets = 1024
	maxExchangeBody       = 4096
	maxSignedCookieBytes  = 2048

	// maxRedirectTickets bounds the preview tickets that redirects of the computers' apps
	// hold, and maxRedirectTicketsPerGroup those of one computer: an app can have the browser
	// fetch as many as it likes, and its oldest go first, so the launch and preview tickets
	// Studio hands out itself keep their places (IssuePreviewRedirect).
	maxRedirectTickets         = 128
	maxRedirectTicketsPerGroup = 32
)

// PreviewTicketLifetime is how long a preview ticket can be redeemed.
const PreviewTicketLifetime = time.Minute

var errInvalidPreviewHost = errors.New("not a preview host")

type ticketKind uint8

const (
	loginTicket ticketKind = iota + 1
	previewTicket
	studioTicket // connected.go
)

type ticket struct {
	kind    ticketKind
	host    string
	expires time.Time
	// redirect marks a preview ticket a redirect asked for, of group's computer.
	redirect bool
	group    string
	// session is the login that a studio ticket was given to.
	session string
}

// Auth owns an install key and a bounded, in-memory registry of one-time
// launch and preview tickets.
type Auth struct {
	key       []byte
	isPreview func(string) bool
	now       func() time.Time
	// Quit shuts Studio down for POST /api/auth/quit, which the Windows tray's Quit sends
	// (cmd/studiow). Without it the endpoint answers 404.
	Quit func()

	mu      sync.Mutex
	tickets map[string]*list.Element
	order   list.List

	// The sessions (sessions.go), apart from the tickets: their store is written under smu.
	smu          sync.Mutex
	sessions     map[string]*session
	sessionStore SessionStore
}

type ticketEntry struct {
	token  string
	ticket ticket
}

// New creates an authenticator using a persistent 32-byte install key.
func New(key []byte, isPreview func(string) bool) (*Auth, error) {
	if len(key) != 32 {
		return nil, errors.New("install key must be 32 bytes")
	}
	return &Auth{
		key:       append([]byte(nil), key...),
		isPreview: isPreview,
		now:       time.Now,
		tickets:   make(map[string]*list.Element),
	}, nil
}

// IssueLogin creates a one-time login token that expires after ten minutes.
// It returns an empty token only if the operating system random source fails.
func (a *Auth) IssueLogin() string {
	token, err := a.issue(ticket{kind: loginTicket}, loginTicketLifetime)
	if err != nil {
		return ""
	}
	return token
}

// IssuePreview creates a one-time ticket for a preview host. The supplied host
// is stored in lowercase, including its port, and must pass isPreview.
func (a *Auth) IssuePreview(host string) (string, error) {
	if a.isPreview == nil || !a.isPreview(host) {
		return "", errInvalidPreviewHost
	}
	return a.issue(ticket{kind: previewTicket, host: strings.ToLower(host)}, PreviewTicketLifetime)
}

// IssuePreviewRedirect is IssuePreview for a redirect of an app in a computer, group, to
// another of its ports (internal/preview/redirect.go). The app decides how many the browser
// asks for, so these have places of their own: past maxRedirectTicketsPerGroup of group's,
// or maxRedirectTickets in all, the oldest of them goes, and no other ticket does.
func (a *Auth) IssuePreviewRedirect(host, group string) (string, error) {
	if a.isPreview == nil || !a.isPreview(host) {
		return "", errInvalidPreviewHost
	}
	return a.issue(ticket{kind: previewTicket, host: strings.ToLower(host), redirect: true, group: group}, PreviewTicketLifetime)
}

func (a *Auth) issue(t ticket, lifetime time.Duration) (string, error) {
	for {
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		token := base64.RawURLEncoding.EncodeToString(raw[:])
		if token == ControlToken(a.key) {
			continue
		}

		a.mu.Lock()
		now := a.now()
		a.pruneLocked(now)
		if _, exists := a.tickets[token]; exists {
			a.mu.Unlock()
			continue
		}
		if t.redirect {
			a.makeRedirectRoomLocked(t.group)
		}
		for len(a.tickets) >= maxOutstandingTickets {
			a.removeLocked(a.order.Front())
		}
		t.expires = now.Add(lifetime)
		entry := &ticketEntry{token: token, ticket: t}
		a.tickets[token] = a.order.PushBack(entry)
		a.mu.Unlock()
		return token, nil
	}
}

// makeRedirectRoomLocked drops the oldest redirect tickets until one more of group's fits
// under both of their bounds.
func (a *Auth) makeRedirectRoomLocked(group string) {
	all, own := 0, 0
	for el := a.order.Front(); el != nil; el = el.Next() {
		if t := el.Value.(*ticketEntry).ticket; t.redirect {
			all++
			if t.group == group {
				own++
			}
		}
	}
	for el := a.order.Front(); el != nil && (all >= maxRedirectTickets || own >= maxRedirectTicketsPerGroup); {
		next := el.Next()
		t := el.Value.(*ticketEntry).ticket
		if t.redirect && (all >= maxRedirectTickets || (t.group == group && own >= maxRedirectTicketsPerGroup)) {
			a.removeLocked(el)
			all--
			if t.group == group {
				own--
			}
		}
		el = next
	}
}

func (a *Auth) pruneLocked(now time.Time) {
	for el := a.order.Front(); el != nil; {
		next := el.Next()
		entry := el.Value.(*ticketEntry)
		if !now.Before(entry.ticket.expires) {
			a.removeLocked(el)
		}
		el = next
	}
}

func (a *Auth) removeLocked(el *list.Element) {
	if el == nil {
		return
	}
	entry := el.Value.(*ticketEntry)
	delete(a.tickets, entry.token)
	a.order.Remove(el)
}

func (a *Auth) consume(token string, kind ticketKind, host string) bool {
	_, ok := a.take(token, kind, host)
	return ok
}

// take redeems a ticket and returns it.
func (a *Auth) take(token string, kind ticketKind, host string) (ticket, bool) {
	if token == "" {
		return ticket{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.pruneLocked(now)
	el := a.tickets[token]
	if el == nil {
		return ticket{}, false
	}
	entry := el.Value.(*ticketEntry)
	if entry.ticket.kind != kind || !now.Before(entry.ticket.expires) || (kind != loginTicket && entry.ticket.host != host) {
		return ticket{}, false
	}
	a.removeLocked(el)
	return entry.ticket, true
}

// ControlToken returns the install-key credential accepted only by POST /api/auth/launch
// and POST /api/auth/quit. Invalid key lengths produce an empty token.
func ControlToken(key []byte) string {
	if len(key) != 32 {
		return ""
	}
	sum := mac(key, "control-token/v1", []byte("issue-login"))
	return base64.RawURLEncoding.EncodeToString(sum)
}

// Middleware serves the exact authentication endpoints, protects every other
// /api path, and gates preview hosts with their separate preview cookie.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		apiPath := isAPIPath(path)
		if apiPath {
			noStore(w)
		}
		// A paired device's cookie belongs to the remote listener (internal/remote), and the
		// browser sends it only there. One here came another way, such as through a proxy:
		// loopback never takes it.
		if _, err := r.Cookie(DeviceCookie); err == nil {
			http.Error(w, "a paired device's cookie is only good on the remote listener", http.StatusForbidden)
			return
		}

		host := strings.ToLower(r.Host)
		if isMainHost(r.Host) {
			if a.serveAuthEndpoint(w, r, host) {
				return
			}
			if apiPath {
				// Ending the session ends the request, an event stream or a terminal too.
				tracked, done, ok := a.track(r, host)
				if !ok {
					writeAuthRequired(w, a.endedReason(r, host))
					return
				}
				defer done()
				r = tracked
			}
			next.ServeHTTP(w, r)
			return
		}

		if _, ok := DevToolsToken(r.Host); ok {
			// The grant in the host is checked by the browser broker's route, which
			// answers every request to these hosts (DevToolsToken).
			next.ServeHTTP(w, r)
			return
		}

		if a.previewHost(r.Host) {
			if path == PreviewLoginPath {
				a.servePreviewLogin(w, r, host)
				return
			}
			r, worker := a.takeWorkerToken(r, host)
			if worker {
				next.ServeHTTP(w, r)
				return
			}
			if keyed, valid := a.keyedHost(host); keyed {
				// The host's key stands in for the cookie (keyed.go); a wrong one gets nothing.
				if !valid {
					http.Error(w, "Open this preview from Sandbox Studio.", http.StatusForbidden)
					return
				}
				if path == WorkerPatchPath {
					a.serveWorkerPatch(w, r, host)
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			if !a.validCookie(r, PreviewCookie, "preview", host) && !a.validFrameCookie(r, host) {
				http.Error(w, "Open this preview from Sandbox Studio.", http.StatusForbidden)
				return
			}
			if path == WorkerPatchPath {
				a.serveWorkerPatch(w, r, host)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		http.Error(w, "unknown host", http.StatusMisdirectedRequest)
	})
}

func isAPIPath(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}

func (a *Auth) previewHost(host string) bool {
	return a.isPreview != nil && a.isPreview(host)
}

func (a *Auth) serveAuthEndpoint(w http.ResponseWriter, r *http.Request, host string) bool {
	switch r.URL.Path {
	case "/api/auth/status":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		// remote and tier tell the web UI it runs on the host, where every control works; the
		// remote listener answers its own status (internal/remote). ended says why a browser
		// that had logged in no longer is, so that its login page doesn't greet it as new.
		authenticated, ended := a.validSession(r, host), ""
		if !authenticated {
			ended = a.endedReason(r, host)
		}
		writeJSON(w, http.StatusOK, struct {
			Authenticated bool   `json:"authenticated"`
			Remote        bool   `json:"remote"`
			Tier          string `json:"tier"`
			Ended         string `json:"ended,omitempty"`
		}{Authenticated: authenticated, Tier: "local", Ended: ended})
		return true
	case "/api/auth/exchange":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		a.exchange(w, r, host)
		return true
	case "/api/auth/launch":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		a.launch(w, r)
		return true
	case "/api/auth/quit":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		a.quit(w, r)
		return true
	case "/api/auth/logout":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		// The session's row goes, so a copy of the cookie stops working too.
		ended, err := a.logout(r, host)
		if err != nil {
			http.Error(w, "could not end the session", http.StatusInternalServerError)
			return true
		}
		if !ended {
			writeAuthRequired(w, a.endedReason(r, host))
			return true
		}
		http.SetCookie(w, &http.Cookie{
			Name: SessionCookie, Value: "", Path: "/", Expires: time.Unix(1, 0), MaxAge: -1,
			HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
		})
		w.WriteHeader(http.StatusNoContent)
		return true
	default:
		return false
	}
}

type exchangeBody struct {
	Token string `json:"token"`
}

func (a *Auth) exchange(w http.ResponseWriter, r *http.Request, host string) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxExchangeBody))
	if err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var input exchangeBody
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.Token == "" {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if !a.consume(input.Token, loginTicket, "") {
		writeAuthRequired(w, "")
		return
	}
	// A browser that has a session here already gets a new one in its place: a login link
	// opened again doesn't add to the list in Settings.
	value, expires, err := a.newSession(r.Context(), host, r.UserAgent(), a.sessionOf(r, host))
	if err != nil {
		http.Error(w, "could not start a session", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: value, Path: "/", Expires: expires, MaxAge: int(expires.Sub(a.now()).Seconds()),
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (a *Auth) launch(w http.ResponseWriter, r *http.Request) {
	if !hasControlToken(r.Header.Get("Authorization"), ControlToken(a.key)) {
		writeAuthRequired(w, "")
		return
	}
	token := a.IssueLogin()
	if token == "" {
		http.Error(w, "could not issue login token", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Token string `json:"token"`
	}{Token: token})
}

// quit answers first and shuts Studio down after, so the caller learns that it will.
func (a *Auth) quit(w http.ResponseWriter, r *http.Request) {
	if a.Quit == nil {
		http.NotFound(w, r)
		return
	}
	if !hasControlToken(r.Header.Get("Authorization"), ControlToken(a.key)) {
		writeAuthRequired(w, "")
		return
	}
	w.WriteHeader(http.StatusAccepted)
	go a.Quit()
}

func hasControlToken(header, expected string) bool {
	if expected == "" || !strings.HasPrefix(header, "Bearer ") {
		return false
	}
	token := strings.TrimPrefix(header, "Bearer ")
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

func (a *Auth) servePreviewLogin(w http.ResponseWriter, r *http.Request, host string) {
	noStore(w)
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	values, ok := r.URL.Query()["token"]
	if !ok || len(values) != 1 || !a.consume(values[0], previewTicket, host) {
		http.Error(w, "Open this preview from Sandbox Studio.", http.StatusForbidden)
		return
	}
	next := previewNext(r.URL.Query().Get("next"))
	cookie := a.signedCookie(r, PreviewCookie, "preview", host, a.now().Add(previewSessionLife), http.SameSiteLaxMode)
	if r.URL.Query().Get("embed") == "1" {
		// The chat's preview panel frames the preview, which is cross-site to Studio: only a
		// SameSite=None cookie is sent there. Browsers require Secure for that, and allow it
		// on *.localhost as a secure context; Partitioned keeps it to frames under Studio.
		cookie.SameSite, cookie.Secure, cookie.Partitioned = http.SameSiteNoneMode, true, true
		// Chromium sends a partitioned cookie neither with a framed page's service worker
		// script nor with the worker's own fetches, so an app's worker could not install.
		// This cookie is not partitioned, which a browser blocking third-party cookies
		// refuses, and counts only for the requests such a worker makes; see validFrameCookie.
		frame := a.signedCookie(r, PreviewFrameCookie, "preview-frame", host, a.now().Add(previewSessionLife), http.SameSiteNoneMode)
		frame.Secure = true
		http.SetCookie(w, frame)
	}
	http.SetCookie(w, cookie)
	if r.URL.Query().Get("renew") == "1" {
		// The preview panel renews the cookies of a preview it shows from a hidden frame, so
		// an app left open keeps working past their eight hours; the app's page stays as it is.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>Preview renewed</title>`)
		return
	}
	if r.URL.Query().Get("fresh") == "1" {
		// Starts the preview over: its caches and storage go, service workers among them,
		// which may serve an app that no longer runs on the port. Cookies stay, so the one
		// just set does. A page rather than a redirect, so that every browser applies it.
		w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=`+html.EscapeString(next)+`"><title>Opening preview</title>`)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// previewNext is the page a preview login lands on: next when it is a path on the preview's
// own host, such as /login?tab=2 from a link the agent wrote, and the root otherwise.
func previewNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\x00\r\n\t") {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	return next
}

// signedCookie makes a preview cookie: signed with the install key, and kept nowhere.
func (a *Auth) signedCookie(r *http.Request, name, kind, host string, expires time.Time, sameSite http.SameSite) *http.Cookie {
	payload := cookiePayload(kind, host, expires.Unix())
	signature := mac(a.key, "cookie/"+kind+"/v1", payload)
	value := base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(signature)
	maxAge := int(expires.Sub(a.now()).Seconds())
	return &http.Cookie{
		Name: name, Value: value, Path: "/", Expires: expires, MaxAge: maxAge,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: sameSite,
	}
}

// validFrameCookie accepts the preview panel's unpartitioned cookie for same-origin
// requests and navigations only: what the preview's own pages and service worker send. It
// goes with every request to the preview host, also from other sites, which can't send
// either kind: browsers set Sec-Fetch-* themselves, and requests without them are refused.
func (a *Auth) validFrameCookie(r *http.Request, host string) bool {
	if r.Header.Get("Sec-Fetch-Site") != "same-origin" && r.Header.Get("Sec-Fetch-Mode") != "navigate" {
		return false
	}
	return a.validCookie(r, PreviewFrameCookie, "preview-frame", host)
}

func (a *Auth) validCookie(r *http.Request, name, kind, host string) bool {
	value, ok := singleCookie(r, name)
	if !ok || len(value) > maxSignedCookieBytes {
		return false
	}
	parts := strings.Split(value, ".")
	if len(parts) != 2 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	want := mac(a.key, "cookie/"+kind+"/v1", payload)
	if !hmac.Equal(signature, want) {
		return false
	}
	fields := strings.Split(string(payload), ".")
	if len(fields) != 4 || fields[0] != "v1" || fields[1] != kind {
		return false
	}
	expires, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || a.now().Unix() >= expires {
		return false
	}
	boundHost, err := base64.RawURLEncoding.DecodeString(fields[3])
	return err == nil && string(boundHost) == host
}

func singleCookie(r *http.Request, name string) (string, bool) {
	var value string
	count := 0
	for _, cookie := range r.Cookies() {
		if cookie.Name == name {
			value = cookie.Value
			count++
		}
	}
	return value, count == 1
}

func cookiePayload(kind, host string, expires int64) []byte {
	encodedHost := base64.RawURLEncoding.EncodeToString([]byte(host))
	return []byte("v1." + kind + "." + strconv.FormatInt(expires, 10) + "." + encodedHost)
}

// writeAuthRequired answers 401. ended is why the request's login ended (endedReason), empty
// for a request that never had one.
func writeAuthRequired(w http.ResponseWriter, ended string) {
	detail := "Open a Studio launch link to connect."
	switch ended {
	case EndedUpdate:
		detail = "Studio's update ended the logins from before it. Open a new login link: run studio login-url on the host."
	case EndedExpired:
		detail = "This login ran out after 30 days. Open a new login link: run studio login-url on the host."
	case EndedSignedOut:
		detail = "This login ended. Open a new login link: run studio login-url on the host."
	}
	writeJSON(w, http.StatusUnauthorized, struct {
		Status int    `json:"status"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Ended  string `json:"ended,omitempty"`
	}{http.StatusUnauthorized, "Authentication required", detail, ended})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}

func isMainHost(hostport string) bool {
	host := hostport
	if parsedHost, port, err := net.SplitHostPort(hostport); err == nil {
		if !validPort(port) {
			return false
		}
		host = parsedHost
	} else if strings.Contains(hostport, ":") {
		if strings.HasPrefix(hostport, "[") && strings.HasSuffix(hostport, "]") {
			host = hostport[1 : len(hostport)-1]
		} else if net.ParseIP(hostport) == nil {
			return false
		}
	}
	host = strings.ToLower(host)
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validPort(port string) bool {
	if port == "" {
		return false
	}
	for _, digit := range port {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	value, err := strconv.Atoi(port)
	return err == nil && value >= 1 && value <= 65535
}

func mac(key []byte, domain string, message []byte) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = io.WriteString(h, "sandbox-studio/")
	_, _ = io.WriteString(h, domain)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(message)
	return h.Sum(nil)
}
