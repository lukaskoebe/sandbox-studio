package connected

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/preview"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// Handler serves the other Studios at their addresses, and sends every other host to next. It
// goes before Studio's own chain, whose login never counts here.
func (s *Service) Handler(next http.Handler) http.Handler {
	proxy := s.proxy()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := webauth.StudioID(r.Host)
		if !ok {
			if k := s.ownerOf(r.Host); k != nil {
				s.passOpened(proxy, w, r, k)
				return
			}
			if computer, _, ok := preview.Parse(r.Host); ok && s.Known != nil && s.any() && !s.Known(r.Context(), computer) {
				w.Header().Set("Cache-Control", "no-store")
				page(w, http.StatusNotFound, "Open this preview again", "No computer of this Studio has this address. If it is one of a connected Studio, open the preview there again.", "http://"+s.Addr, "Open Studio")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		k, err := s.conn(id)
		if err != nil || !strings.EqualFold(r.Host, s.host(id)) {
			http.Error(w, "No Studio is connected at this address.", http.StatusNotFound)
			return
		}
		if !ownRequest(r) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		switch path := r.URL.Path; {
		case path == webauth.StudioLoginPath:
			s.Auth.ServeStudioLogin(w, r)
			return
		case r.Header.Get("Service-Worker") == "script":
			// The other Studio's worker would open its pages without either Studio, and answer
			// for this one while the login here has ended.
			http.NotFound(w, r)
			return
		case artifactPath(path) && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			// The address carries its own grant, and the sandboxed frame that asks sends no cookie.
			s.pass(proxy, w, r, k, false)
			return
		}
		r, done, home, ok := s.Auth.TrackStudio(r)
		if !ok {
			s.signedOut(w, r, k)
			return
		}
		defer done()
		k.setHome(home)
		switch path := r.URL.Path; {
		case path == "/api/auth/logout":
			http.SetCookie(w, &http.Cookie{Name: webauth.StudioCookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
			w.WriteHeader(http.StatusNoContent)
		case path == "/api/auth/status" && r.Method == http.MethodGet:
			s.status(w, r, k, home)
		case strings.HasPrefix(path, "/api/auth/"), path == "/api/studios", strings.HasPrefix(path, "/api/studios/"):
			// The rest of its login is for its own computer, and it connects to others from there.
			http.Error(w, "do this on that Studio's own computer", http.StatusForbidden)
		default:
			s.pass(proxy, w, r, k, true)
		}
	})
}

func (s *Service) any() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns) > 0
}

// ownRequest refuses what another site's page asks: anything but opening a page, and writes and
// sockets without this very origin. Browsers say themselves where a request comes from; one from
// a program says nothing, and needs the cookie as all do.
func ownRequest(r *http.Request) bool {
	own := "http://" + r.Host
	read := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
	if o := r.Header.Get("Origin"); o != "" && (!read || r.Header.Get("Upgrade") != "") && !strings.EqualFold(o, own) {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "none", "same-origin":
		return true
	}
	return read && (navigation(r) || artifactPath(r.URL.Path))
}

// navigation reports whether r opens a page in a tab.
func navigation(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" {
		return mode == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

func artifactPath(path string) bool {
	return strings.HasPrefix(path, "/a/") || strings.HasPrefix(path, "/_studio/")
}

// Connected is what /api/auth/status adds for a page of another Studio, for its way back.
type Connected struct {
	Name string `json:"name"` // what this Studio calls the other one
	Home string `json:"home"` // this Studio's own address
}

// signedOut answers a request without a login here. A page goes by way of this Studio, which
// signs the browser in when it can.
func (s *Service) signedOut(w http.ResponseWriter, r *http.Request, k *conn) {
	w.Header().Set("Cache-Control", "no-store")
	name, home := k.studio().Name, s.homeOf(k)
	switch {
	case r.URL.Path == "/api/auth/status":
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "remote": false, "tier": "local", "connected": Connected{name, home}})
	case strings.HasPrefix(r.URL.Path, "/api/"):
		writeJSON(w, http.StatusUnauthorized, map[string]any{"status": http.StatusUnauthorized, "title": "Authentication required",
			"detail": "Open this Studio again from the one on this computer."})
	case navigation(r) && r.Header.Get("Sec-Fetch-Site") != "same-origin":
		http.Redirect(w, r, s.opener(k, r), http.StatusSeeOther)
	case navigation(r):
		// It came from a page here, so the cookie was just set and didn't come back.
		page(w, http.StatusForbidden, "Open "+name+" again", "The login for this address ended, or the browser keeps no cookies for it.", s.opener(k, r), "Open it from this computer's Studio")
	default:
		http.Error(w, "Open this Studio from the one on this computer.", http.StatusForbidden)
	}
}

// opener is the page of this Studio that connects and opens the other one where r wanted to go.
func (s *Service) opener(k *conn, r *http.Request) string {
	to := s.homeOf(k) + "/studios/" + k.studio().ID
	if next := r.URL.RequestURI(); next != "/" && strings.HasPrefix(next, "/") {
		to += "?" + url.Values{"next": {next}}.Encode()
	}
	return to
}

func page(w http.ResponseWriter, code int, title, text, link, label string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><meta name="color-scheme" content="light dark"><title>`+html.EscapeString(title)+
		`</title><body style="font:15px system-ui;margin:3rem;max-width:34rem"><h1 style="font-size:1.2rem">`+html.EscapeString(title)+`</h1><p>`+
		html.EscapeString(text)+`</p><p><a href="`+html.EscapeString(link)+`">`+html.EscapeString(label)+`</a></p>`)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// status is the other Studio's own answer about the login, with the way back in it.
func (s *Service) status(w http.ResponseWriter, r *http.Request, k *conn, home string) {
	l := k.up()
	if l == nil {
		s.down(w, r, k)
		return
	}
	cookie := l.login()
	in, err := l.signedIn(r.Context())
	if err == nil && !in {
		if err = l.again(r.Context(), cookie); err == nil {
			in, err = l.signedIn(r.Context())
		}
	}
	if err != nil {
		k.poke()
		s.down(w, r, k)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": in, "remote": false, "tier": "local", "connected": Connected{k.studio().Name, home}})
}

// homeOf is where the browser that uses k is signed in to this Studio: 127.0.0.1 and localhost
// have a login each.
func (s *Service) homeOf(k *conn) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.home != "" {
		return k.home
	}
	return "http://" + s.Addr
}

func (k *conn) setHome(home string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.home = home
}

func (k *conn) up() *link {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.link
}

// down answers while the other Studio can't be reached: a page goes to the one here, which says
// why and connects again.
func (s *Service) down(w http.ResponseWriter, r *http.Request, k *conn) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := webauth.StudioID(r.Host); !ok {
		// A preview or DevTools there, perhaps in a frame of its page.
		c := k.studio()
		page(w, http.StatusBadGateway, c.Name+" isn't connected", "Reload once it is connected again.", s.homeOf(k)+"/studios/"+c.ID, "Open "+c.Name)
		return
	}
	if navigation(r) {
		http.Redirect(w, r, s.opener(k, r), http.StatusSeeOther)
		return
	}
	v := k.view()
	detail := v.Name + " isn't connected"
	if v.Problem != "" {
		detail += ": " + v.Problem
	}
	writeJSON(w, http.StatusBadGateway, map[string]any{"status": http.StatusBadGateway, "title": "Not connected", "detail": detail})
}

type passKey struct{}

type passing struct {
	s     *Service
	k     *conn
	l     *link
	own   string // the address here, http://studio-nas.localhost:7878
	login bool   // the request came with a login, so it gets the one there
	// opened is a request to a preview or DevTools there, which have an address of their own.
	opened bool
}

func (s *Service) pass(proxy http.Handler, w http.ResponseWriter, r *http.Request, k *conn, login bool) {
	s.send(proxy, w, r, &passing{s: s, k: k, own: "http://" + strings.ToLower(r.Host), login: login})
}

func (s *Service) send(proxy http.Handler, w http.ResponseWriter, r *http.Request, p *passing) {
	l := p.k.up()
	if l == nil {
		s.down(w, r, p.k)
		return
	}
	p.l = l
	// A connection that ends takes its requests along, event streams and terminals too.
	ctx, cancel := context.WithCancel(context.WithValue(r.Context(), passKey{}, p))
	defer cancel()
	go func() {
		select {
		case <-l.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

func (s *Service) proxy() http.Handler {
	of := func(r *http.Request) *passing { return r.Context().Value(passKey{}).(*passing) }
	return &httputil.ReverseProxy{
		Transport:     roundTrip{},
		FlushInterval: -1,
		ErrorLog:      slog.NewLogLogger(s.log().Handler(), slog.LevelDebug),
		Rewrite: func(pr *httputil.ProxyRequest) {
			p := of(pr.In)
			pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "http", p.l.far, p.l.far
			pr.Out.Header.Set(webauth.ShownAtHeader, p.s.host(p.k.studio().ID))
			if p.opened {
				pr.Out.Host = pr.In.Host
				openedRequest(pr.Out)
				return
			}
			if opens(pr.In) {
				pr.Out.Header.Del("Accept-Encoding") // its answer is read (learn)
			}
			if strings.EqualFold(pr.In.Header.Get("Origin"), p.own) {
				pr.Out.Header.Set("Origin", "http://"+p.l.far)
			}
			// Nothing of this Studio's goes there.
			for _, h := range []string{"Cookie", "Authorization", "Proxy-Authorization", "Referer"} {
				pr.Out.Header.Del(h)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			p := of(resp.Request)
			if p.opened {
				openedResponse(resp, p.s.host(p.k.studio().ID))
				return nil
			}
			if opens(resp.Request) {
				p.s.learn(resp, p.k)
			}
			// The browser never gets the login there, nor a word on what it keeps for localhost.
			resp.Header.Del("Set-Cookie")
			resp.Header.Del("Clear-Site-Data")
			// An artifact's policy names the address its page may load from and be framed at.
			for _, h := range []string{"Content-Security-Policy", "Allow-CSP-From", "Location"} {
				if v := resp.Header.Get(h); v != "" {
					resp.Header.Set(h, strings.ReplaceAll(v, "http://"+p.l.far, p.own))
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p := of(r)
			if r.Context().Err() == nil {
				p.k.poke()
			}
			p.s.down(w, r, p.k)
		},
	}
}

// roundTrip sends a request with the login at the other Studio, and a read once more with a new
// one when that one ended there.
type roundTrip struct{}

func (roundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	p := req.Context().Value(passKey{}).(*passing)
	if !p.login {
		return p.l.tr.RoundTrip(req)
	}
	send := func(cookie string) (*http.Response, error) {
		out := req.Clone(req.Context())
		out.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: cookie})
		return p.l.tr.RoundTrip(out)
	}
	cookie := p.l.login()
	resp, err := send(cookie)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(req.URL.Path, "/api/") {
		return resp, err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err := p.l.again(req.Context(), cookie); err != nil || (req.Method != http.MethodGet && req.Method != http.MethodHead) {
		return resp, nil // a write isn't sent twice; the next one has the new login
	}
	return send(p.l.login())
}
