package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeApps are apps that run in computers "vm-<id>", all served by one hostile program.
type fakeApps struct {
	mu    sync.Mutex
	list  []DeviceApp
	guest *httptest.Server
	seen  http.Header // of the last request the program got
	host  string
	body  string
	in    int // requests under way
}

func (f *fakeApps) ForDevices(context.Context) ([]DeviceApp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.list), nil
}

func (f *fakeApps) EnterApp(_ http.ResponseWriter, _ *http.Request, id string, _ bool) (string, int, func(), bool) {
	f.mu.Lock()
	f.in++
	f.mu.Unlock()
	return "vm-" + id, 8000, func() {
		f.mu.Lock()
		f.in--
		f.mu.Unlock()
	}, true
}

func (f *fakeApps) DialApp(ctx context.Context, id string, port int) (net.Conn, error) {
	if !strings.HasPrefix(id, "vm-") || port != 8000 {
		return nil, errors.New("another computer")
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", f.guest.Listener.Addr().String())
}

func (f *fakeApps) got() (http.Header, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen, f.host
}

// program is the app: it tries what an app's page must not get away with.
func (f *fakeApps) program(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<10))
	f.mu.Lock()
	f.seen, f.host, f.body = r.Header.Clone(), r.Host, string(b)
	f.mu.Unlock()
	h := w.Header()
	switch r.URL.Path {
	case "/early":
		h.Set("Set-Cookie", "early=1")
		w.WriteHeader(http.StatusEarlyHints)
		h.Del("Set-Cookie")
		fmt.Fprint(w, "done")
	case "/away":
		h.Set("Location", "http://localhost:8000/next?x=1")
		w.WriteHeader(http.StatusFound)
	case "/ws":
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSet-Cookie: ws=1\r\n\r\nhello\n")
		_ = rw.Flush()
		_, _ = io.Copy(io.Discard, c) // until Studio hangs up
	default:
		h.Set("Content-Type", "text/html")
		h.Add("Set-Cookie", "login=secret; Path=/; HttpOnly; Secure")
		h.Add("Set-Cookie", "__Host-studio_app_7901=mine; Path=/; Secure")
		h.Add("Set-Cookie", DeviceCookie+"=mine; Path=/; Secure")
		h.Set("Clear-Site-Data", `"cookies"`)
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Cross-Origin-Opener-Policy", "unsafe-none")
		h.Set("Cache-Control", "public, max-age=9999")
		h.Set("Service-Worker-Allowed", "/")
		h.Set("Alt-Svc", `h2="elsewhere:443"`)
		fmt.Fprint(w, "<!doctype html><html><head><title>App</title></head><body>hi</body></html>")
	}
}

// appWorld is a Studio with a paired phone and two apps, on 17900 and 17901.
type appWorld struct {
	*testServer
	apps   *fakeApps
	cookie string // the device's
	device string
	c      *http.Client
}

const (
	deskAt  = "10.1.2.3:17900"
	otherAt = "10.1.2.3:17901"
)

func newAppWorld(t *testing.T) *appWorld {
	t.Helper()
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	f := &fakeApps{}
	f.guest = httptest.NewServer(http.HandlerFunc(f.program))
	t.Cleanup(f.guest.Close)
	ts.mu.Lock()
	ts.Apps = f
	ts.mu.Unlock()
	ts.turnOn(t)
	w := &appWorld{testServer: ts, apps: f}
	w.cookie = pair(t, ts, ts.client(t))
	list, err := ts.Devices.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	w.device = list[0].ID
	w.set(DeviceApp{ID: "desk", Title: "Desk", Port: 17900}, DeviceApp{ID: "other", Title: "Other", Port: 17901})
	roots := x509.NewCertPool()
	roots.AddCert(ts.ca.Cert)
	w.c = &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots},
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				addr = strings.Replace(addr, "testhost.lan", "10.1.2.3", 1)
				at := ts.net.socket(addr)
				if at == "" {
					return nil, errors.New("nothing listens on " + addr)
				}
				return (&net.Dialer{}).DialContext(ctx, network, at)
			},
		},
	}
	return w
}

func (w *appWorld) set(list ...DeviceApp) {
	w.apps.mu.Lock()
	w.apps.list = list
	w.apps.mu.Unlock()
	w.Refresh(context.Background())
}

// get sends a request as a browser would; h overrides the headers of a page the user opened.
func (w *appWorld) get(t *testing.T, method, u string, h map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"} {
		req.Header.Set(k, v)
	}
	for k, v := range h {
		if v == "" {
			req.Header.Del(k)
		} else if k == "Host" {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := w.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	resp.Body = io.NopCloser(strings.NewReader(string(b)))
	return resp
}

func text(resp *http.Response) string {
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// login opens app as the phone and returns the session's cookie.
func (w *appWorld) login(t *testing.T, app string) string {
	t.Helper()
	u, err := w.AppLogin(w.device, app, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := w.get(t, "GET", u, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if resp.StatusCode != 200 || len(resp.Cookies()) != 1 || !strings.Contains(text(resp), `http-equiv="refresh" content="0;url=/"`) {
		t.Fatalf("login: %d %v", resp.StatusCode, resp.Header)
	}
	c := resp.Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || !strings.HasPrefix(c.Name, "__Host-studio_app_") {
		t.Fatalf("cookie %v", c)
	}
	// It works once.
	if again := w.get(t, "GET", u, map[string]string{"Sec-Fetch-Site": "cross-site"}); again.StatusCode != 401 || len(again.Cookies()) != 0 {
		t.Fatalf("the ticket worked twice: %d", again.StatusCode)
	}
	return c.Name + "=" + c.Value
}

func TestAppOnADevice(t *testing.T) {
	w := newAppWorld(t)
	sess := w.login(t, "desk")
	base := "https://" + deskAt
	resp := w.get(t, "GET", base+"/list?x=1", map[string]string{"Cookie": w.cookie + "; " + sess + "; theirs=1", "X-Forwarded-For": "10.9.9.9",
		"Referer": "https://testhost.lan:17881/e/1"})
	body := text(resp)
	if resp.StatusCode != 200 || !strings.Contains(body, `<head><script src="/__studio/app.js"></script>`) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	// The program hears of no cookie, of no device and not where it was opened.
	seen, host := w.apps.got()
	if seen.Get("Cookie") != "" || seen.Get("X-Forwarded-For") != "" || seen.Get("Referer") != "" || host != "localhost:8000" {
		t.Errorf("the program got %v at %s", seen, host)
	}
	// Its answer sets nothing in the browser and loosens nothing.
	for k, want := range map[string]string{
		"Set-Cookie": "", "Clear-Site-Data": "", "Access-Control-Allow-Origin": "", "Service-Worker-Allowed": "", "Alt-Svc": "",
		"Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin", "Origin-Agent-Cluster": "?1",
		"Cache-Control": "private, no-store", "X-Frame-Options": "SAMEORIGIN", "Content-Security-Policy": "frame-ancestors 'self'",
	} {
		if got := strings.Join(resp.Header.Values(k), "|"); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	// Its cookies come back to it, from Studio.
	same := map[string]string{"Cookie": sess, "Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "Origin": base, "Referer": base + "/list"}
	if resp := w.get(t, "POST", base+"/api", same); resp.StatusCode != 200 {
		t.Fatalf("its own call: %d", resp.StatusCode)
	}
	seen, _ = w.apps.got()
	if !strings.Contains(seen.Get("Cookie"), "login=secret") || seen.Get("Origin") != "http://localhost:8000" || seen.Get("Referer") != "http://localhost:8000/list" {
		t.Errorf("its own call: %v", seen)
	}
	// They go to no other app, also of the same computer's port.
	other := w.login(t, "other")
	w.get(t, "GET", "https://"+otherAt+"/", map[string]string{"Cookie": sess + "; " + other})
	if seen, _ = w.apps.got(); seen.Get("Cookie") != "" {
		t.Errorf("the other app got %v", seen["Cookie"])
	}
	if resp := w.get(t, "GET", base+"/away", same); resp.Header.Get("Location") != base+"/next?x=1" {
		t.Errorf("redirect to %s", resp.Header.Get("Location"))
	}
	if resp := w.get(t, "GET", base+"/early", same); resp.StatusCode != 200 || resp.Header.Get("Set-Cookie") != "" || text(resp) != "done" {
		t.Errorf("early hints: %d", resp.StatusCode)
	}
	// A new sign-in keeps the app's cookies and ends the old session.
	again := w.login(t, "desk")
	w.get(t, "GET", base+"/", map[string]string{"Cookie": again})
	if seen, _ = w.apps.got(); !strings.Contains(seen.Get("Cookie"), "login=secret") {
		t.Error("signing in again lost the app's cookies")
	}
	if resp := w.get(t, "GET", base+"/", map[string]string{"Cookie": sess}); resp.StatusCode != 401 {
		t.Errorf("the replaced session: %d", resp.StatusCode)
	}
}

// What another site, and above all another app of the same address, may not do.
func TestAppGateRefuses(t *testing.T) {
	w := newAppWorld(t)
	sess, other := w.login(t, "desk"), w.login(t, "other")
	base := "https://" + deskAt
	value := func(c string) string { _, v, _ := strings.Cut(c, "="); return v }
	ticket := func(app string) string {
		u, err := w.AppLogin(w.device, app, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, q, _ := strings.Cut(u, "?")
		return q
	}
	w.apps.mu.Lock()
	w.apps.seen = nil
	w.apps.mu.Unlock()
	for name, c := range map[string]struct {
		method, path string
		h            map[string]string
		want         int
	}{
		"no session":                 {"GET", "/", nil, 401},
		"the device's cookie alone":  {"GET", "/", map[string]string{"Cookie": w.cookie}, 401},
		"another app's session":      {"GET", "/", map[string]string{"Cookie": other}, 401},
		"another's under its name":   {"GET", "/", map[string]string{"Cookie": "__Host-studio_app_17900=" + value(other)}, 401},
		"two cookies of the name":    {"GET", "/", map[string]string{"Cookie": sess + "; __Host-studio_app_17900=x"}, 401},
		"another app's link":         {"GET", "/", map[string]string{"Cookie": sess, "Sec-Fetch-Site": "same-site"}, 403},
		"another app's fetch":        {"GET", "/", map[string]string{"Cookie": sess, "Sec-Fetch-Site": "same-site", "Sec-Fetch-Mode": "cors"}, 403},
		"another app's preflight":    {"OPTIONS", "/", map[string]string{"Origin": "https://" + otherAt, "Sec-Fetch-Site": "same-site", "Sec-Fetch-Mode": "cors"}, 403},
		"another site":               {"GET", "/", map[string]string{"Cookie": sess, "Sec-Fetch-Site": "cross-site"}, 403},
		"a browser that doesn't say": {"GET", "/", map[string]string{"Cookie": sess, "Sec-Fetch-Site": ""}, 403},
		"a form of another app":      {"POST", "/", map[string]string{"Cookie": sess, "Sec-Fetch-Site": "none", "Origin": "https://" + otherAt}, 403},
		"a form without an origin":   {"POST", "/", map[string]string{"Cookie": sess, "Sec-Fetch-Site": "same-origin"}, 403},
		"another app's socket":       {"GET", "/ws", map[string]string{"Cookie": sess, "Sec-Fetch-Site": "", "Origin": "https://" + otherAt, "Connection": "Upgrade", "Upgrade": "websocket"}, 403},
		"a socket without an origin": {"GET", "/ws", map[string]string{"Cookie": sess, "Connection": "Upgrade", "Upgrade": "websocket"}, 403},
		"a service worker":           {"GET", "/sw.js", map[string]string{"Cookie": sess, "Sec-Fetch-Site": "same-origin", "Service-Worker": "script"}, 403},
		"another host":               {"GET", "/", map[string]string{"Cookie": sess, "Host": "evil.test:17900"}, 421},
		"Studio's name":              {"GET", "/", map[string]string{"Cookie": sess, "Host": "testhost.lan:17900"}, 421},
		"the other app's port":       {"GET", "/", map[string]string{"Cookie": sess, "Host": otherAt}, 421},
		"another app's ticket":       {"GET", appLoginPath + "?" + ticket("other"), nil, 401},
		"a framed sign-in":           {"GET", appLoginPath + "?" + ticket("desk"), map[string]string{"Sec-Fetch-Dest": "iframe"}, 404},
		"a fetched sign-in":          {"GET", appLoginPath + "?" + ticket("desk"), map[string]string{"Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty"}, 404},
		"Studio's API":               {"GET", "/__studio/api", map[string]string{"Cookie": sess}, 404},
	} {
		resp := w.get(t, c.method, base+c.path, c.h)
		if resp.StatusCode != c.want || len(resp.Cookies()) != 0 {
			t.Errorf("%s: %d, want %d (%v)", name, resp.StatusCode, c.want, resp.Header)
		}
	}
	if seen, _ := w.apps.got(); seen != nil {
		t.Errorf("a refused request reached the program: %v", seen)
	}
}

// While an app is open to devices its address isn't Studio's: there the app's page would be of
// Studio's site.
func TestStudioAnswersByNameOnlyWhileAppsAreOpen(t *testing.T) {
	w := newAppWorld(t)
	at := func(host string) int {
		return w.get(t, "GET", "https://"+host+":17881/api/whoami", map[string]string{"Cookie": w.cookie, "Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-origin"}).StatusCode
	}
	if by, addr := at("testhost.lan"), at("10.1.2.3"); by != 200 || addr != 421 {
		t.Fatalf("by name %d, by address %d", by, addr)
	}
	if b := text(w.get(t, "GET", "https://10.1.2.3:17881/", nil)); !strings.Contains(b, "https://testhost.lan:17881") {
		t.Fatalf("the address says %s", b)
	}
	v, err := w.View(context.Background())
	if err != nil || !v.ByName || slices.Contains(v.Names, "10.1.2.3") {
		t.Fatalf("%v %v %v", v.ByName, v.Names, err)
	}
	if p := w.Ports(); !slices.Contains(p, ":17900") || !slices.Contains(p, ":17901") || !slices.Contains(p, ":17881") {
		t.Fatalf("ports %v", p)
	}
	// The app's page calls Studio: cross-site by name.
	for _, site := range []string{"cross-site", "same-site"} {
		h := map[string]string{"Cookie": w.cookie, "Sec-Fetch-Site": site, "Sec-Fetch-Mode": "cors", "Origin": "https://" + deskAt}
		for _, host := range []string{"testhost.lan", "10.1.2.3"} {
			if got := w.get(t, "GET", "https://"+host+":17881/api/whoami", h).StatusCode; got != 403 && got != 421 {
				t.Errorf("%s from the app to %s: %d", site, host, got)
			}
		}
	}
	w.set()
	if by, addr := at("testhost.lan"), at("10.1.2.3"); by != 200 || addr != 200 {
		t.Fatalf("with no app open: by name %d, by address %d", by, addr)
	}
	if w.net.socket(deskAt) != "" {
		if _, err := net.DialTimeout("tcp", w.net.socket(deskAt), time.Second); err == nil {
			t.Fatal("the app's port is still open")
		}
	}
}

func TestAppsNeedANameForStudio(t *testing.T) {
	w := newAppWorld(t)
	if p, err := w.FreeAppPort(map[int]bool{17900: true, 17902: true}); err != nil || p != 17901 && p != 17903 {
		t.Fatal(p, err)
	}
	// Studio by its address: the address can't be the apps' too.
	if _, err := w.Update(context.Background(), Update{Settings: Settings{Networks: home, Name: "10.1.2.3"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.FreeAppPort(nil); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatal(err)
	}
	if p := w.AppProblem("desk"); p != noNameForApps {
		t.Fatalf("%q", p)
	}
	if _, err := w.AppLogin(w.device, "desk", nil); err == nil {
		t.Fatal("a ticket for a closed app")
	}
	if got := status(t, w.client(t), "GET", "/api/whoami", w.cookie); got != 200 {
		t.Fatalf("Studio: %d", got)
	}
	if _, err := w.Update(context.Background(), Update{}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.FreeAppPort(nil); !errors.Is(err, ErrOff) || w.AppProblem("desk") != "Remote access is off." {
		t.Fatal(err, w.AppProblem("desk"))
	}
}

// A revoke, the switch and the session's end close what a device has open of an app.
func TestAppEndsWithItsDevice(t *testing.T) {
	socket := func(t *testing.T, w *appWorld, sess string) *bufio.Reader {
		t.Helper()
		raw, err := net.Dial("tcp", w.net.socket(deskAt))
		if err != nil {
			t.Fatal(err)
		}
		c := tls.Client(raw, &tls.Config{InsecureSkipVerify: true})
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(c, "GET /ws HTTP/1.1\r\nHost: %s\r\nOrigin: https://%s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nCookie: %s\r\n\r\n", deskAt, deskAt, sess)
		br := bufio.NewReader(c)
		resp, err := http.ReadResponse(br, nil)
		if err != nil || resp.StatusCode != 101 || resp.Header.Get("Set-Cookie") != "" {
			t.Fatal(resp, err)
		}
		if line, err := br.ReadString('\n'); line != "hello\n" {
			t.Fatal(line, err)
		}
		return br
	}
	ended := func(t *testing.T, br *bufio.Reader) {
		t.Helper()
		start := time.Now()
		if _, err := br.ReadByte(); err == nil || time.Since(start) > 5*time.Second {
			t.Fatal("the socket stayed open", err)
		}
	}
	t.Run("revoke", func(t *testing.T) {
		w := newAppWorld(t)
		sess := w.login(t, "desk")
		late, err := w.AppLogin(w.device, "desk", nil)
		if err != nil {
			t.Fatal(err)
		}
		br := socket(t, w, sess)
		if _, err := w.Devices.Revoke(context.Background(), "test", w.device); err != nil {
			t.Fatal(err)
		}
		ended(t, br)
		if got := w.get(t, "GET", "https://"+deskAt+"/", map[string]string{"Cookie": sess}).StatusCode; got != 401 {
			t.Fatalf("after the revoke: %d", got)
		}
		// A ticket from before buys a session that opens nothing.
		if resp := w.get(t, "GET", late, nil); len(resp.Cookies()) == 1 {
			c := resp.Cookies()[0]
			if got := w.get(t, "GET", "https://"+deskAt+"/", map[string]string{"Cookie": c.Name + "=" + c.Value}).StatusCode; got != 401 {
				t.Fatalf("with a ticket from before: %d", got)
			}
		}
		if _, err := w.AppLogin(w.device, "desk", nil); err == nil {
			t.Fatal("a revoked device got a ticket")
		}
	})
	t.Run("switch", func(t *testing.T) {
		w := newAppWorld(t)
		sess := w.login(t, "desk")
		br := socket(t, w, sess)
		w.CloseApp("desk")
		ended(t, br)
		w.Refresh(context.Background()) // on again
		if got := w.get(t, "GET", "https://"+deskAt+"/", map[string]string{"Cookie": sess}).StatusCode; got != 401 {
			t.Fatalf("the old session: %d", got)
		}
	})
	t.Run("time", func(t *testing.T) {
		w := newAppWorld(t)
		sess := w.login(t, "desk")
		late, err := w.AppLogin(w.device, "desk", nil)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		w.Devices.mu.Lock()
		w.Devices.now = func() time.Time { return now.Add(appSessionFor + time.Minute) }
		w.Devices.mu.Unlock()
		if got := w.get(t, "GET", "https://"+deskAt+"/", map[string]string{"Cookie": sess}).StatusCode; got != 401 {
			t.Fatalf("after 8 hours: %d", got)
		}
		if got := w.get(t, "GET", late, nil); got.StatusCode != 401 {
			t.Fatalf("an old ticket: %d", got.StatusCode)
		}
	})
}

func TestGuestJarIsBounded(t *testing.T) {
	w := newAppWorld(t)
	j := newGuestJar()
	req, _ := http.NewRequest("GET", "http://vm:8000/", nil)
	for i := range 3 * maxAppCookies {
		j.set(req.URL, []*http.Cookie{{Name: fmt.Sprint("c", i), Value: "1", Path: "/", Domain: "localhost"}})
	}
	j.set(req.URL, []*http.Cookie{{Name: "c1", Value: strings.Repeat("x", maxAppCookieLen)}})
	if n := len(j.cookies(req.URL)); n != maxAppCookies {
		t.Fatalf("%d cookies", n)
	}
	// Tickets nobody uses are bounded too.
	var err error
	for range maxAppTickets + 1 {
		_, err = w.AppLogin(w.device, "desk", nil)
	}
	if err == nil {
		t.Fatal("tickets without end")
	}
}
