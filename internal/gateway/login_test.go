package gateway

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// newLoginHarness is newInterceptHarness with an MCP login window's browser VM, vm9, whose
// window started on auth.example.com. open says whether the window is open.
func newLoginHarness(t *testing.T) (*interceptHarness, *LoginSites, *http.Client, func(bool)) {
	t.Helper()
	h := newInterceptHarness(t)
	agent := h.gw.Sandbox
	h.gw.Sandbox = func(ctx context.Context, id string) (store.Sandbox, error) {
		if id == "vm9" {
			return store.Sandbox{ID: "vm9", EnvironmentID: h.envID, Name: "mcp-login-x", Kind: store.SandboxKindMCPLogin}, nil
		}
		return agent(ctx, id)
	}
	sites := NewLoginSites("auth.example.com")
	var mu sync.Mutex
	open := true
	h.gw.Login = func(sb store.Sandbox) *LoginSites {
		mu.Lock()
		defer mu.Unlock()
		if sb.ID != "vm9" || !open {
			return nil
		}
		return sites
	}
	c := h.clientAs(t, "vm9", h.envCA)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return h, sites, c, func(o bool) { mu.Lock(); open = o; mu.Unlock() }
}

// navigate is how Chromium marks a page it goes to.
var navigate = []string{"Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}

// The window reaches the site it started on, and a site that a page of an allowed site sends it
// to by a redirect or a navigation; what such a page loads passes without adding its site, and
// nothing else passes. No rule decides any of it, and nothing is asked.
func TestLoginWindowReachesTheSitesOfItsSignIn(t *testing.T) {
	h, sites, c, _ := newLoginHarness(t)
	ok := func(url string, header ...string) {
		t.Helper()
		resp, body := get(t, c, url, header...)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", url, resp.StatusCode, body)
		}
	}
	refused := func(url string, header ...string) {
		t.Helper()
		before := h.requests()
		resp, body := get(t, c, url, header...)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "only the sites this sign-in goes through") {
			t.Fatalf("%s: %d %s", url, resp.StatusCode, body)
		}
		if h.requests() != before {
			t.Fatalf("%s reached the upstream", url)
		}
	}
	ok("https://auth.example.com/authorize?client_id=x", navigate...)
	ok("https://login.example.com/", navigate...) // the same site
	// A page of the provider loads a script from elsewhere: it passes, and adds nothing.
	ok("https://cdn.static.net/app.js", "Referer", "https://auth.example.com/", "Sec-Fetch-Mode", "no-cors")
	refused("https://cdn.static.net/app.js")
	refused("https://cdn.static.net/", navigate...)
	// A page with an http Referer, or one of another site, sends nothing anywhere new.
	refused("https://idp.corp.net/sso", append([]string{"Referer", "http://auth.example.com/"}, navigate...)...)
	refused("https://idp.corp.net/sso", append([]string{"Referer", "https://cdn.static.net/"}, navigate...)...)
	// A form of the provider's posts to the company's identity provider: its site joins.
	ok("https://idp.corp.net/sso", append([]string{"Origin", "https://auth.example.com"}, navigate...)...)
	ok("https://www.corp.net/logo.png")
	// The provider redirects to another site: it joins too. A redirect to the program's
	// localhost adds nothing; the browser goes there in its own VM.
	resp, _ := get(t, c, "https://auth.example.com/redirect?to=https%3A%2F%2Faccounts.provider.org%2Fx", navigate...)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("redirect: %d", resp.StatusCode)
	}
	get(t, c, "https://auth.example.com/redirect?to=http%3A%2F%2Flocalhost%3A43117%2Fcallback", navigate...)
	// A redirect a page's script fetch gets is no navigation, and adds nothing.
	get(t, c, "https://auth.example.com/redirect?to=https%3A%2F%2Ftracker.ads.net%2F", "Sec-Fetch-Mode", "cors")
	ok("https://accounts.provider.org/x")
	if got := sites.Sites(); !slices.Equal(got, []string{"corp.net", "example.com", "provider.org"}) {
		t.Fatalf("sites %v", got)
	}
	for _, sent := range h.policy.asked {
		t.Errorf("the policy was asked about %+v", sent)
	}
	for _, conn := range h.gw.Conns.List("vm9") {
		if !conn.Intercepted && conn.Verdict == VerdictAllowed {
			t.Errorf("a connection went through unread: %+v", conn)
		}
	}
}

// What no login window reaches, whatever its sites: Studio's services, this computer, IP
// addresses, the local network list, plain HTTP and ports other than 443, and a host a deny rule
// refuses. Nothing of it is dialed.
func TestLoginWindowReachesNoStudioServiceOrLocalNetwork(t *testing.T) {
	h, _, c, _ := newLoginHarness(t)
	served := false
	h.gw.Virtual = append(h.gw.Virtual, VirtualHost{Name: "mcp.studio.internal", Serve: func(store.Sandbox) http.Handler {
		served = true
		return http.NotFoundHandler()
	}})
	h.gw.PrivateHosts = func(context.Context, string) ([]store.PrivateHost, error) {
		return []store.PrivateHost{{Host: "git.example.com"}}, nil
	}
	h.policy.mu.Lock()
	h.policy.refused = map[string]store.Rule{"blocked.example.com": {ID: "r99", Action: store.ActionDeny}}
	h.policy.mu.Unlock()
	for url, why := range map[string]string{
		"https://mcp.studio.internal/":              "none of Studio's own services",
		"https://echo.studio.internal/":             "none of Studio's own services",
		"https://host.studio.internal/":             "none of Studio's own services",
		"https://192-168-1-10.lan.studio.internal/": "not the address 192.168.1.10",
		"http://auth.example.com/":                  "HTTPS on port 443 alone",
		"https://auth.example.com:8443/":            "HTTPS on port 443 alone",
		"https://git.example.com/":                  "local network list",
		"https://blocked.example.com/":              "blocked by a Sandbox Studio network rule",
	} {
		resp, err := c.Get(url)
		if err != nil {
			t.Fatalf("%s: %v", url, err)
		}
		body := readAll(t, resp)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, why) {
			t.Errorf("%s: %d %q, want it refused with %q", url, resp.StatusCode, body, why)
		}
	}
	// An address the browser connects to without a name.
	if resp, err := c.Get("https://192.0.2.10/"); err == nil {
		if body := readAll(t, resp); resp.StatusCode != http.StatusForbidden {
			t.Errorf("an IP address: %d %q", resp.StatusCode, body)
		}
	}
	if served {
		t.Error("a Studio service was served to the login window")
	}
	h.mu.Lock()
	dialed := slices.Clone(h.dialed)
	h.mu.Unlock()
	if len(dialed) != 0 {
		t.Fatalf("dialed %v", dialed)
	}
	// The refusal of the address ends after the client gave up on its certificate.
	deadline := time.Now().Add(5 * time.Second)
	for {
		log := h.gw.Conns.List("vm9")
		pending := slices.ContainsFunc(log, func(c Conn) bool { return c.Ended == nil })
		if !pending || time.Now().After(deadline) {
			for _, conn := range log {
				if conn.Verdict != VerdictDenied {
					t.Errorf("log entry %+v, want it denied", conn)
				}
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Once the window ends, its browser reaches nothing, not even the site it started on.
func TestLoginWindowThatEndedReachesNothing(t *testing.T) {
	h, _, c, setOpen := newLoginHarness(t)
	get(t, c, "https://auth.example.com/", navigate...)
	c.Transport.(*http.Transport).CloseIdleConnections()
	setOpen(false)
	before := h.requests()
	resp, body := get(t, c, "https://auth.example.com/", navigate...)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "sign-in has ended") || h.requests() != before {
		t.Fatalf("after the end: %d %q", resp.StatusCode, body)
	}
}

// Without the e2e build's fake internet, the window dials public addresses alone.
func TestLoginWindowDialsPublicAddressesAlone(t *testing.T) {
	g := &Gateway{}
	for _, addr := range []string{"127.0.0.1:443", "10.0.0.8:443", "192.168.1.10:443", "[::1]:443"} {
		if c, err := g.publicDialer()(context.Background(), "tcp", addr); err == nil {
			c.Close()
			t.Errorf("dialed %s", addr)
		}
	}
}

// The sites a window may reach are bounded, so a page can't open the network one site at a
// time.
func TestLoginSitesAreBounded(t *testing.T) {
	l := NewLoginSites("auth.example.com")
	for i := range maxLoginSites + 5 {
		r, _ := http.NewRequest("GET", "https://x/", nil)
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Referer", "https://auth.example.com/")
		l.allow("idp"+strings.Repeat("a", i)+".example.org", r) // one site: example.org
		l.allow("s"+strings.Repeat("b", i+1)+".net", r)
	}
	if n := len(l.Sites()); n != maxLoginSites {
		t.Fatalf("%d sites", n)
	}
	for _, host := range []string{"10.0.0.1", "mcp.studio.internal", "192-168-1-10.lan.studio.internal"} {
		if got := NewLoginSites(host).Sites(); len(got) != 0 {
			t.Errorf("a window on %s may reach %v", host, got)
		}
	}
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
