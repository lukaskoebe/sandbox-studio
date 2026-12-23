package connected

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/lukaskoebe/sandbox-studio/internal/preview"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// The previews and DevTools of another Studio have addresses of their own there,
// <port>-<computer>.localhost and devtools-<token>.localhost, which are random names. This one
// serves them at the same names, at its own port: it learns whose they are as a page of that Studio
// opens one. The other Studio lets a browser in to them itself, with its ticket and cookie.

// maxOwners bounds what is kept; beyond it the oldest addresses have to be opened again.
const maxOwners = 4096

// owners has the Studio of each computer and DevTools token that was opened.
type owners struct {
	mu sync.Mutex
	m  map[string]string
}

// ownedName is what an address of a preview or DevTools belongs to a Studio by.
func ownedName(host string) (name string, computer bool) {
	if id, _, ok := preview.Parse(host); ok {
		return id, true
	}
	token, _ := webauth.DevToolsToken(host)
	return token, false
}

// ownerOf is the connection of the Studio that opened the preview or DevTools at host here.
func (s *Service) ownerOf(host string) *conn {
	name, _ := ownedName(host)
	if name == "" {
		return nil
	}
	s.owners.mu.Lock()
	id := s.owners.m[name]
	s.owners.mu.Unlock()
	if id == "" {
		return nil
	}
	k, err := s.conn(id)
	if err != nil {
		return nil // disconnected since
	}
	return k
}

var openPath = regexp.MustCompile(`^/api/environments/[^/]+/(sandboxes/[^/]+/previews/[0-9]+/open|teammates/[^/]+/browser/devtools)$`)

// opens reports whether r asks for the address of a preview or DevTools.
func opens(r *http.Request) bool {
	return r.Method == http.MethodPost && openPath.MatchString(r.URL.Path)
}

// learn keeps whose the address is that the answer has.
func (s *Service) learn(resp *http.Response, k *conn) {
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" {
		return
	}
	head, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	var v struct {
		URL string `json:"url"`
	}
	if err != nil || json.Unmarshal(head, &v) != nil {
		return
	}
	u, err := url.Parse(v.URL)
	if err != nil {
		return
	}
	name, computer := ownedName(u.Host)
	// A computer of this Studio's own stays its own, whatever another says.
	if name == "" || computer && s.Known != nil && s.Known(context.WithoutCancel(resp.Request.Context()), name) {
		return
	}
	s.owners.mu.Lock()
	defer s.owners.mu.Unlock()
	if s.owners.m == nil || len(s.owners.m) >= maxOwners {
		s.owners.m = map[string]string{}
	}
	// Nor does one Studio take over the address of another that is still connected.
	if id := s.owners.m[name]; id != "" {
		if _, err := s.conn(id); err == nil {
			return
		}
	}
	s.owners.m[name] = k.studio().ID
}

// passOpened passes a request to a preview or DevTools of k's Studio.
func (s *Service) passOpened(proxy http.Handler, w http.ResponseWriter, r *http.Request, k *conn) {
	s.send(proxy, w, r, &passing{s: s, k: k, opened: true})
}

// openedRequest leaves the request as it is, but for a login of this Studio, which a page on
// another name could have planted there.
func openedRequest(out *http.Request) {
	cookies := out.Cookies()
	out.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name != webauth.SessionCookie && c.Name != webauth.StudioCookie {
			out.AddCookie(c)
		}
	}
}

// openedResponse keeps what the other Studio sends to its own address: no cookie for others, and
// nothing cleared beyond it. at is where its pages are shown, which frame its DevTools.
func openedResponse(resp *http.Response, at string) {
	cookies := resp.Header.Values("Set-Cookie")
	resp.Header.Del("Set-Cookie")
	for _, v := range cookies {
		c, err := http.ParseSetCookie(v)
		if err != nil || c.Domain != "" || c.Name == webauth.SessionCookie || c.Name == webauth.StudioCookie {
			continue
		}
		resp.Header.Add("Set-Cookie", v)
	}
	if v := resp.Header.Get("Clear-Site-Data"); strings.Contains(v, "cookies") || strings.Contains(v, "*") {
		resp.Header.Del("Clear-Site-Data") // cookies would go for all of localhost
	}
	if _, ok := webauth.DevToolsToken(resp.Request.Host); ok {
		if v := resp.Header.Get("Content-Security-Policy"); v != "" {
			resp.Header.Set("Content-Security-Policy", strings.Replace(v, "frame-ancestors ", "frame-ancestors http://"+at+" ", 1))
		}
	}
}
