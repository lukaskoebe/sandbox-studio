package inner_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/api"
	"github.com/lukaskoebe/sandbox-studio/internal/inner"
	"github.com/lukaskoebe/sandbox-studio/internal/preview"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

func studio(t *testing.T, key byte, wrap func(addr string, h http.Handler) http.Handler, dial preview.DialFunc) (*webauth.Auth, string) {
	t.Helper()
	auth, err := webauth.New([]byte(strings.Repeat(string(key), 32)), func(host string) bool {
		_, _, ok := preview.Parse(host)
		return ok
	})
	if err != nil {
		t.Fatal(err)
	}
	pages := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "studio "+string(key))
	})
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	srv.Config.Handler = wrap(addr, api.Guard(auth.Middleware(preview.Route(dial, nil, nil, nil, pages))))
	srv.Start()
	t.Cleanup(srv.Close)
	return auth, addr
}

// A browser signs in to a Studio in a computer through the outer Studio's preview of its port,
// and the preview of a computer of the inner one is still a preview.
func TestLoginThroughAPreview(t *testing.T) {
	innerAuth, innerAddr := studio(t, 'i', func(addr string, h http.Handler) http.Handler {
		return inner.Handler(addr, func(_ context.Context, id string) bool { return id == "innerbox" }, h)
	}, func(context.Context, string, int) (net.Conn, error) { return nil, io.EOF })
	outerAuth, outerAddr := studio(t, 'o', func(_ string, h http.Handler) http.Handler { return h },
		func(ctx context.Context, id string, port int) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", innerAddr)
		})
	_, innerPort, _ := net.SplitHostPort(innerAddr)
	_, outerPort, _ := net.SplitHostPort(outerAddr)

	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, outerAddr)
		},
	}}
	do := func(method, u, body, origin string) (int, string, http.Header) {
		t.Helper()
		req, err := http.NewRequest(method, u, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}
	open := func(computer string) string {
		t.Helper()
		host := innerPort + "-" + computer + ".localhost:" + outerPort
		ticket, err := outerAuth.IssuePreview(host)
		if err != nil {
			t.Fatal(err)
		}
		u := url.URL{Scheme: "http", Host: host, Path: webauth.PreviewLoginPath, RawQuery: url.Values{"token": {ticket}}.Encode()}
		if code, _, _ := do("GET", u.String(), "", ""); code != 200 && computer == "outerbox" {
			t.Fatalf("open the preview: %d", code)
		}
		return "http://" + host
	}

	at := open("outerbox")
	code, body, h := do("GET", at+"/", "", "")
	if code != 200 || body != "studio i" || h.Get("X-Frame-Options") != "" {
		t.Fatalf("the inner Studio's page: %d %q %v", code, body, h)
	}
	if code, _, _ := do("GET", at+"/api/x", "", ""); code != 401 {
		t.Fatalf("the inner API without a login: %d", code)
	}
	login := func(origin string) int {
		code, _, _ := do("POST", at+"/api/auth/exchange", `{"token":"`+innerAuth.IssueLogin()+`"}`, origin)
		return code
	}
	if code := login("http://3000-outerbox.localhost:" + outerPort); code != 403 {
		t.Fatalf("a login from another preview: %d", code)
	}
	if code := login(at); code != 204 {
		t.Fatalf("login: %d", code)
	}
	u, _ := url.Parse(at)
	for _, c := range jar.Cookies(u) {
		if c.Name == webauth.SessionCookie {
			t.Fatal("the outer Studio let the inner one set its session cookie")
		}
	}
	if code, body, _ := do("GET", at+"/api/x", "", ""); code != 200 || body != "studio i" {
		t.Fatalf("the inner API, logged in: %d %q", code, body)
	}
	if code, _, _ := do("POST", at+"/api/auth/logout", "", at); code != 204 {
		t.Fatalf("logout: %d", code)
	}
	if code, _, _ := do("GET", at+"/api/x", "", ""); code != 401 {
		t.Fatalf("the inner API after the logout: %d", code)
	}

	if code, body, _ := do("GET", open("innerbox")+"/", "", ""); code != 403 {
		t.Fatalf("a preview of the inner Studio's own computer: %d %q", code, body)
	}
}

// What the inner Studio shows in a frame may be in the outer Studio's preview panel too, at any
// address of that one, and only when the request came through its preview.
func TestAround(t *testing.T) {
	var got []string
	h := inner.Handler("127.0.0.1:7979", func(context.Context, string) bool { return false },
		http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = inner.Around(r) }))
	for host, want := range map[string]string{
		"7979-outerbox.localhost:7878": "http://127.0.0.1:7878 http://localhost:7878",
		"127.0.0.1:7979":               "",
		"3000-outerbox.localhost:7878": "",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		h.ServeHTTP(httptest.NewRecorder(), r)
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%s: %q, want %q", host, s, want)
		}
	}
}
