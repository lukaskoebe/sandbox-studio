package preview

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// redirectFixture is a guest app that answers each request with the status and headers the test
// sets, behind the preview proxy and, for the logins, Studio's gate.
type redirectFixture struct {
	t      *testing.T
	auth   *webauth.Auth
	h      http.Handler
	status int
	header http.Header
}

func newRedirectFixture(t *testing.T, redirects func(*webauth.Auth) *Redirects) *redirectFixture {
	t.Helper()
	f := &redirectFixture{t: t}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range f.header {
			w.Header()[k] = v
		}
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte("Found."))
	}))
	t.Cleanup(upstream.Close)
	auth, err := webauth.New(make([]byte, 32), func(host string) bool {
		_, _, ok := Parse(host)
		return ok
	})
	if err != nil {
		t.Fatal(err)
	}
	f.auth = auth
	dial := func(ctx context.Context, _ string, _ int) (net.Conn, error) {
		return net.Dial("tcp", upstream.Listener.Addr().String())
	}
	f.h = Route(dial, nil, nil, redirects(auth), http.NotFoundHandler())
	return f
}

func studioRedirects(auth *webauth.Auth) *Redirects {
	return &Redirects{Auth: auth, Hostname: func(id string) string {
		if id == "sb1" {
			return "my-app"
		}
		return ""
	}}
}

// answer has the app answer status with header to method target, a navigation into dest
// ("document" for a tab, "iframe" for a frame) or, with dest "", a script's fetch.
func (f *redirectFixture) answer(status int, header http.Header, method, target, dest string) *httptest.ResponseRecorder {
	f.status, f.header = status, header
	req := httptest.NewRequest(method, target, nil)
	if dest != "" {
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		req.Header.Set("Sec-Fetch-Dest", dest)
	} else {
		req.Header.Set("Sec-Fetch-Mode", "cors")
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func (f *redirectFixture) location(status int, loc, method, target, dest string) *httptest.ResponseRecorder {
	return f.answer(status, http.Header{"Location": {loc}}, method, target, dest)
}

// login checks that to is a one-time login on host that lands on next, and that Studio's gate
// takes it.
func (f *redirectFixture) login(to, host, next string, embed bool) {
	f.t.Helper()
	u, err := url.Parse(to)
	if err != nil || u.Host != host || u.Path != webauth.PreviewLoginPath || u.Query().Get("token") == "" ||
		u.Query().Get("next") != next || (u.Query().Get("embed") == "1") != embed {
		f.t.Fatalf("login %q: want one on %s to %q, embed %v", to, host, next, embed)
	}
	// Browsers keep the fragment to themselves.
	u.Fragment, u.RawFragment = "", ""
	rec := httptest.NewRecorder()
	f.auth.Middleware(f.h).ServeHTTP(rec, httptest.NewRequest("GET", u.String(), nil))
	want := next
	if want == "" {
		want = "/"
	}
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want || len(rec.Result().Cookies()) == 0 {
		f.t.Fatalf("the gate answered %q with %d to %q, cookies %v", to, rec.Code, rec.Header().Get("Location"), rec.Result().Cookies())
	}
}

const page3000 = "http://3000-sb1.localhost:7878/start?x=1"

// A redirect to the computer itself, by any of its names, lands on the preview of the same port
// with its path, query and fragment; a relative one and one to another site are left alone.
func TestRedirectSamePort(t *testing.T) {
	f := newRedirectFixture(t, studioRedirects)
	for loc, want := range map[string]string{
		"/login":                             "/login",
		"login?next=/":                       "login?next=/",
		"http://localhost:3000/login?x=1#f":  "http://3000-sb1.localhost:7878/login?x=1#f",
		"http://127.0.0.1:3000/a":            "http://3000-sb1.localhost:7878/a",
		"http://127.0.0.2:3000/a":            "http://3000-sb1.localhost:7878/a",
		"http://0.0.0.0:3000/a":              "http://3000-sb1.localhost:7878/a",
		"http://[::1]:3000/a":                "http://3000-sb1.localhost:7878/a",
		"http://[::]:3000/a":                 "http://3000-sb1.localhost:7878/a",
		"http://localhost.:3000/a":           "http://3000-sb1.localhost:7878/a",
		"http://my-app:3000/a":               "http://3000-sb1.localhost:7878/a",
		"http://MY-APP:3000":                 "http://3000-sb1.localhost:7878/",
		"//localhost:3000/a":                 "http://3000-sb1.localhost:7878/a",
		"http://3000-sb1.localhost:7878/own": "http://3000-sb1.localhost:7878/own",
		"mailto:dev@example.com":             "mailto:dev@example.com",
	} {
		for _, dest := range []string{"document", "iframe", ""} {
			rec := f.location(http.StatusFound, loc, "GET", page3000, dest)
			if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
				t.Errorf("%s from %q: %d to %q, want 302 to %q", loc, dest, rec.Code, rec.Header().Get("Location"), want)
			}
		}
	}
	// Another site, another computer's preview or another Studio's is left alone; a frame gets
	// a page for them instead (TestRedirectInFrame).
	for _, loc := range []string{
		"https://github.com/login?c=1",
		"http://3000-sb2.localhost:7878/x",
		"http://3000-sb1.localhost:9999/x",
		"http://other-host:3000/a",
		"http://app.localhost:3000/a",
	} {
		for _, dest := range []string{"document", ""} {
			rec := f.location(http.StatusFound, loc, "GET", page3000, dest)
			if rec.Code != http.StatusFound || rec.Header().Get("Location") != loc {
				t.Errorf("%s from %q: %d to %q", loc, dest, rec.Code, rec.Header().Get("Location"))
			}
		}
	}
	// A computer whose name Studio doesn't know keeps a redirect to it.
	g := newRedirectFixture(t, func(*webauth.Auth) *Redirects { return nil })
	if rec := g.location(http.StatusFound, "http://my-app:3000/a", "GET", page3000, "document"); rec.Header().Get("Location") != "http://my-app:3000/a" {
		t.Errorf("unknown name: %q", rec.Header().Get("Location"))
	}
	if rec := g.location(http.StatusFound, "http://localhost:3000/a", "GET", page3000, "document"); rec.Header().Get("Location") != "http://3000-sb1.localhost:7878/a" {
		t.Errorf("without Redirects: %q", rec.Header().Get("Location"))
	}
}

// A tab sent to another port of the computer goes there through that port's login, which
// Studio's gate takes; a keyed host goes to the other port's keyed host, which needs none.
func TestRedirectOtherPortInTab(t *testing.T) {
	f := newRedirectFixture(t, studioRedirects)
	for loc, want := range map[string]struct{ host, next string }{
		"http://localhost:8080/api?q=1":    {"8080-sb1.localhost:7878", "/api?q=1"},
		"http://my-app:8080/":              {"8080-sb1.localhost:7878", ""},
		"http://localhost/":                {"80-sb1.localhost:7878", ""},
		"http://8080-sb1.localhost:7878/x": {"8080-sb1.localhost:7878", "/x"},
	} {
		for _, status := range []int{http.StatusFound, http.StatusMovedPermanently, http.StatusPermanentRedirect} {
			rec := f.location(status, loc, "GET", page3000, "document")
			if rec.Code != status {
				t.Fatalf("%s: %d", loc, rec.Code)
			}
			// A cached redirect would send the browser to a used ticket from then on.
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s with %d: a ticket in a cacheable response, Cache-Control %q", loc, status, rec.Header().Get("Cache-Control"))
			}
			f.login(rec.Header().Get("Location"), want.host, want.next, false)
		}
	}
	// One without a ticket keeps the app's caching.
	if rec := f.answer(http.StatusMovedPermanently, http.Header{"Location": {"http://localhost:3000/a"}, "Cache-Control": {"max-age=60"}}, "GET", page3000, "document"); rec.Header().Get("Cache-Control") != "max-age=60" {
		t.Fatalf("same port: Cache-Control %q", rec.Header().Get("Cache-Control"))
	}
	// A POST's 303 becomes a GET, which the login takes; the fragment rides on the login.
	rec := f.location(http.StatusSeeOther, "http://localhost:8080/done#top", "POST", page3000, "document")
	if u, _ := url.Parse(rec.Header().Get("Location")); u.Fragment != "top" {
		t.Fatalf("303: %q", rec.Header().Get("Location"))
	}
	// A 307 would send the POST's body on to the login, which takes none.
	if rec := f.location(http.StatusTemporaryRedirect, "http://localhost:8080/form", "POST", page3000, "document"); rec.Header().Get("Location") != "http://8080-sb1.localhost:7878/form" {
		t.Fatalf("307 POST: %q", rec.Header().Get("Location"))
	}
	// A script's fetch gets the plain address: it couldn't take a login's cookie across sites.
	if rec := f.location(http.StatusFound, "http://localhost:8080/api", "GET", page3000, ""); rec.Header().Get("Location") != "http://8080-sb1.localhost:7878/api" {
		t.Fatalf("fetch: %q", rec.Header().Get("Location"))
	}
	// So does a page Location that isn't a redirect, such as a 201's.
	if rec := f.location(http.StatusCreated, "http://localhost:8080/items/1", "POST", page3000, "document"); rec.Code != http.StatusCreated || rec.Header().Get("Location") != "http://8080-sb1.localhost:7878/items/1" {
		t.Fatalf("201: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := f.location(http.StatusCreated, "http://localhost:3000/items/1", "POST", page3000, ""); rec.Header().Get("Location") != "http://3000-sb1.localhost:7878/items/1" {
		t.Fatalf("201 same port: %q", rec.Header().Get("Location"))
	}

	keyed3000, _ := f.auth.KeyedHost("3000-sb1.localhost:7878")
	keyed8080, _ := f.auth.KeyedHost("8080-sb1.localhost:7878")
	for _, dest := range []string{"document", ""} {
		rec := f.location(http.StatusFound, "http://localhost:8080/api", "GET", "http://"+keyed3000+"/", dest)
		if rec.Header().Get("Location") != "http://"+keyed8080+"/api" {
			t.Fatalf("keyed %q: %q, want on %s", dest, rec.Header().Get("Location"), keyed8080)
		}
	}
	if rec := f.location(http.StatusFound, "http://localhost:3000/a", "GET", "http://"+keyed3000+"/", "document"); rec.Header().Get("Location") != "http://"+keyed3000+"/a" {
		t.Fatalf("keyed same port: %q", rec.Header().Get("Location"))
	}
	if rec := f.location(http.StatusMovedPermanently, "http://localhost:8080/api", "GET", "http://"+keyed3000+"/", "document"); rec.Header().Get("Cache-Control") != "" {
		t.Fatalf("keyed: Cache-Control %q without a ticket", rec.Header().Get("Cache-Control"))
	}
}

// In a frame, which is Studio's panel or one of the app's own, a redirect to another port or
// another site is a page that asks the panel, or goes on by itself in any other frame.
func TestRedirectInFrame(t *testing.T) {
	f := newRedirectFixture(t, studioRedirects)
	rec := f.answer(http.StatusFound, http.Header{
		"Location":        {"http://127.0.0.1:8080/api?q=1#top"},
		"Set-Cookie":      {"sid=1; Path=/"},
		"X-Frame-Options": {"DENY"},
	}, "GET", page3000, "iframe")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Location") != "" || rec.Header().Get("X-Frame-Options") != "" ||
		rec.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("port page: %d %v", rec.Code, rec.Header())
	}
	if c := rec.Result().Cookies(); len(c) != 1 || c[0].Name != "sid" {
		t.Fatalf("the redirect's cookie: %v", c)
	}
	for _, want := range []string{"The app sent you to port 8080", `"href":"http://localhost:8080/api?q=1#top"`, `"event":"link"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("port page lacks %s:\n%s", want, body)
		}
	}
	// Any other frame goes on through the login, made for a frame.
	f.login(frameNext(t, body), "8080-sb1.localhost:7878", "/api?q=1", true)

	rec = f.location(http.StatusFound, "https://github.com/login/oauth/authorize?client_id=x&state=<s>", "GET", page3000, "iframe")
	body = rec.Body.String()
	for _, want := range []string{"The app sent you to github.com", `"path":"/start?x=1"`, `id="open"`, `id="here"`, "state=\u0026lt;s\u0026gt;"} {
		if !strings.Contains(body, want) {
			t.Fatalf("away page lacks %s:\n%s", want, body)
		}
	}
	if next := frameNext(t, body); next != "https://github.com/login/oauth/authorize?client_id=x&state=<s>" {
		t.Fatalf("away page goes on to %q", next)
	}
	if strings.Contains(body, "<s>") {
		t.Fatal("the address reached the page unescaped")
	}
	// After a POST, Studio opens the page shown before it, which it knows itself.
	if body := f.location(http.StatusSeeOther, "https://github.com/login", "POST", page3000, "iframe").Body.String(); !strings.Contains(body, `"path":""`) {
		t.Fatalf("away page after a POST:\n%s", body)
	}
	// A script's fetch, and a tab, follow a redirect to another site as before.
	for _, dest := range []string{"document", ""} {
		if rec := f.location(http.StatusFound, "https://github.com/login", "GET", page3000, dest); rec.Code != http.StatusFound {
			t.Fatalf("%q: %d", dest, rec.Code)
		}
	}
}

// frameNext is where a frame page goes on to outside Studio's panel.
func frameNext(t *testing.T, page string) string {
	t.Helper()
	_, rest, ok := strings.Cut(page, `"next":"`)
	if !ok {
		t.Fatalf("no next in:\n%s", page)
	}
	next, _, _ := strings.Cut(rest, `"`)
	return strings.NewReplacer(`\u0026`, "&", `\u003c`, "<", `\u003e`, ">").Replace(next)
}

// An app that sends the browser to HTTPS on the computer gets a page saying why the preview
// can't follow, where it would loop or leave the preview; a fetch keeps its redirect.
func TestRedirectToHTTPS(t *testing.T) {
	f := newRedirectFixture(t, studioRedirects)
	for loc, port := range map[string]string{
		"https://localhost:5001/":          "5001",
		"https://localhost:3000/start?x=1": "3000",
		"https://my-app/":                  "443",
		// An app that builds the address from the Host header, which is the preview's.
		"https://3000-sb1.localhost:7878/start?x=1": "3000",
		"https://8080-sb1.localhost:7878/":          "8080",
	} {
		for _, dest := range []string{"document", "iframe"} {
			rec := f.location(http.StatusMovedPermanently, loc, "GET", page3000, dest)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || rec.Header().Get("Location") != "" || !strings.Contains(body, "The app sent you to HTTPS") ||
				!strings.Contains(body, "HTTPS on port "+port+".") {
				t.Fatalf("%s in %s: %d %q\n%s", loc, dest, rec.Code, rec.Header().Get("Location"), body)
			}
		}
	}
	for _, loc := range []string{"https://localhost:5001/", "https://3000-sb1.localhost:7878/a"} {
		if rec := f.location(http.StatusFound, loc, "GET", page3000, ""); rec.Header().Get("Location") != loc {
			t.Fatalf("fetch: %q", rec.Header().Get("Location"))
		}
	}
	// A preview reached over HTTPS follows one.
	rec := f.location(http.StatusFound, "https://3000-sb1.localhost:7878/a", "GET", "https://3000-sb1.localhost:7878/start", "document")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://3000-sb1.localhost:7878/a" {
		t.Fatalf("preview over HTTPS: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

// A Refresh header to the computer goes to the preview, through a login for another port in a
// page; one to another site is left alone.
func TestRedirectRefresh(t *testing.T) {
	f := newRedirectFixture(t, studioRedirects)
	refresh := func(v, dest string) string {
		return f.answer(http.StatusOK, http.Header{"Refresh": {v}}, "GET", page3000, dest).Header().Get("Refresh")
	}
	for v, want := range map[string]string{
		"0; url=http://localhost:3000/next":  "0; url=http://3000-sb1.localhost:7878/next",
		"5;URL='http://[::1]:3000/n?a=b'":    "5; url=http://3000-sb1.localhost:7878/n?a=b",
		"3, url = \"http://my-app:3000/\"":   "3; url=http://3000-sb1.localhost:7878/",
		"0; url=/relative":                   "0; url=/relative",
		"0; url=https://example.com/":        "0; url=https://example.com/",
		"30":                                 "30",
		"0; url=https://localhost:3000/next": "0; url=https://localhost:3000/next",
	} {
		if got := refresh(v, "document"); got != want {
			t.Errorf("Refresh %q: %q, want %q", v, got, want)
		}
	}
	for _, delay := range []string{"2", "30", ".5"} {
		for dest, embed := range map[string]bool{"document": false, "iframe": true} {
			rec := f.answer(http.StatusOK, http.Header{"Refresh": {delay + "; url=http://localhost:8080/x"}, "Cache-Control": {"max-age=3600"}}, "GET", page3000, dest)
			login, ok := strings.CutPrefix(rec.Header().Get("Refresh"), delay+"; url=")
			if !ok {
				t.Fatalf("Refresh to another port: %q", rec.Header().Get("Refresh"))
			}
			// The page names a one-time ticket: a cached copy would name a used one.
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("Refresh %s with a ticket: Cache-Control %q", delay, rec.Header().Get("Cache-Control"))
			}
			f.login(login, "8080-sb1.localhost:7878", "/x", embed)
		}
	}
	// A delay the ticket wouldn't last goes to the plain address, and the page stays cacheable.
	for _, delay := range []string{"31", "300", "99999999999"} {
		rec := f.answer(http.StatusOK, http.Header{"Refresh": {delay + "; url=http://localhost:8080/x"}, "Cache-Control": {"max-age=3600"}}, "GET", page3000, "document")
		if got := rec.Header().Get("Refresh"); got != delay+"; url=http://8080-sb1.localhost:7878/x" || rec.Header().Get("Cache-Control") != "max-age=3600" {
			t.Fatalf("Refresh after %s: %q, Cache-Control %q", delay, got, rec.Header().Get("Cache-Control"))
		}
	}
}

func TestRefreshDelay(t *testing.T) {
	for v, want := range map[string]time.Duration{"0": 0, "5": 5 * time.Second, "5.9": 5 * time.Second, ".5": 0, "30x": 30 * time.Second} {
		if d, ok := refreshDelay(v); !ok || d != want {
			t.Errorf("refreshDelay(%q) = %v %v, want %v", v, d, ok, want)
		}
	}
	for _, v := range []string{"", "x", "-1"} {
		if _, ok := refreshDelay(v); ok {
			t.Errorf("refreshDelay(%q) took a delay browsers ignore", v)
		}
	}
	if d, ok := refreshDelay("12345678901234567890"); !ok || d <= ticketRefresh {
		t.Errorf("a huge delay: %v %v", d, ok)
	}
}

func TestParseRefresh(t *testing.T) {
	for v, want := range map[string][2]string{
		"0;url=/a":        {"0", "/a"},
		"0; URL = '/a b'": {"0", "/a b"},
		"1, \"/a\"":       {"1", "/a"},
		"2;/a":            {"2", "/a"},
		"3;urlish":        {"3", "urlish"},
	} {
		delay, raw, ok := parseRefresh(v)
		if !ok || delay != want[0] || raw != want[1] {
			t.Errorf("parseRefresh(%q) = %q %q %v", v, delay, raw, ok)
		}
	}
	if _, _, ok := parseRefresh("5"); ok {
		t.Error("a Refresh without a URL")
	}
}

// A cookie for the computer, such as Domain=localhost, becomes the preview's own; one for any
// other domain could reach Studio or a sibling preview and is dropped.
func TestRedirectCookieDomains(t *testing.T) {
	f := newRedirectFixture(t, studioRedirects)
	rec := f.answer(http.StatusOK, http.Header{"Set-Cookie": {
		"a=1; Domain=localhost; Path=/",
		"b=2; domain=.localhost; HttpOnly",
		"c=3; Domain=127.0.0.1",
		"d=4; Domain=my-app",
		"e=5; Domain=3000-sb1.localhost",
		"f=6; Domain=3000-sb2.localhost",
		"g=7; Domain=sb1.localhost",
		"h=8; Domain=example.com",
		"i=9; Path=/",
	}}, "GET", page3000, "document")
	got := rec.Header().Values("Set-Cookie")
	want := []string{"a=1; Path=/", "b=2; HttpOnly", "c=3", "d=4", "e=5", "i=9; Path=/"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("cookies %q, want %q", got, want)
	}
}
