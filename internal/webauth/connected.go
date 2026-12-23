package webauth

import (
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"html"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
)

// Another computer's Studio, connected over SSH, is served at studio-<id>.localhost
// (internal/connected, docs/design/connected-studios.md): an origin of its own, so its pages run
// without this Studio's login. That address has a login too, one that belongs to a login of this
// Studio and ends with it. The browser gets it with a one-time ticket, as a preview's.

const (
	// StudioCookie is the login at another Studio's address.
	StudioCookie = "studio_connected"
	// StudioLoginPath is where such an address takes its ticket and sets the cookie.
	StudioLoginPath = "/__studio/connected-login"

	studioHostPrefix = "studio-"
)

var studioID = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// ValidStudioID reports whether id can stand in an address.
func ValidStudioID(id string) bool { return studioID.MatchString(id) }

// StudioHost is the host, with port, that serves the Studio id.
func StudioHost(id, port string) string {
	return net.JoinHostPort(studioHostPrefix+id+".localhost", port)
}

// StudioID is the Studio a host serves, if hostport is another Studio's address.
func StudioID(hostport string) (string, bool) {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	label, ok := strings.CutSuffix(strings.ToLower(host), ".localhost")
	if !ok {
		return "", false
	}
	id, ok := strings.CutPrefix(label, studioHostPrefix)
	return id, ok && ValidStudioID(id)
}

// IssueStudio makes the one-time ticket that signs a browser in at another Studio's address, for
// as long as the session is on.
func (a *Auth) IssueStudio(host, session string) (string, error) {
	if _, ok := StudioID(host); !ok {
		return "", errors.New("not another Studio's address")
	}
	if !a.SessionLive(session) {
		return "", errors.New("the login ended")
	}
	return a.issue(ticket{kind: studioTicket, host: strings.ToLower(host), session: session}, PreviewTicketLifetime)
}

// ServeStudioLogin answers StudioLoginPath at another Studio's address. The page it sends goes on
// to next by itself: Safari sends a strict cookie only from a page of the same site, not on a
// redirect that began on another.
func (a *Auth) ServeStudioLogin(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	host := strings.ToLower(r.Host)
	values := r.URL.Query()["token"]
	t, ok := ticket{}, false
	if len(values) == 1 {
		t, ok = a.take(values[0], studioTicket, host)
	}
	a.smu.Lock()
	s := a.sessions[t.session]
	a.smu.Unlock()
	if !ok || s == nil {
		http.Error(w, "This link was used already or is too old. Open the Studio again from the one on this computer.", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: StudioCookie, Value: a.studioCookie(t.session, host), Path: "/", Expires: s.ExpiresAt, MaxAge: int(s.ExpiresAt.Sub(a.now()).Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=`+
		html.EscapeString(previewNext(r.URL.Query().Get("next")))+`"><title>Opening Studio</title>`)
}

func (a *Auth) studioCookie(session, host string) string {
	sum := mac(a.key, "studio-cookie/v1", []byte(session+"\x00"+host))
	return session + "." + base64.RawURLEncoding.EncodeToString(sum)
}

// TrackStudio checks r's login at another Studio's address and has r end with the login of this
// Studio it belongs to. home is the address that login was made at, where the way back goes. A
// page on any .localhost name can plant a cookie of this name in some browsers, so ones that
// this Studio didn't sign don't count, and don't lock out the one it did.
func (a *Auth) TrackStudio(r *http.Request) (tracked *http.Request, done func(), home string, ok bool) {
	host := strings.ToLower(r.Host)
	for _, c := range r.Cookies() {
		if c.Name != StudioCookie || len(c.Value) > maxSessionValue {
			continue
		}
		id, _, _ := strings.Cut(c.Value, ".")
		if !hmac.Equal([]byte(c.Value), []byte(a.studioCookie(id, host))) {
			continue
		}
		a.smu.Lock()
		s := a.sessions[id]
		if s == nil || !a.now().Before(s.ExpiresAt) {
			a.smu.Unlock()
			continue
		}
		tracked, done = a.trackLocked(r, s)
		return tracked, done, "http://" + s.Host, true
	}
	return r, nil, "", false
}
