package connected

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/inner"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// The tests' ssh is this test binary: it forwards to the "other computer", which is this one, and
// answers `studio login-url` with a login of the fake Studio there.
func TestMain(m *testing.M) {
	if os.Getenv("CONNECTED_FAKE_SSH") != "" {
		fakeSSH(os.Args[1:])
	}
	os.Exit(m.Run())
}

func fakeSSH(args []string) {
	dir := os.Getenv("CONNECTED_FAKE_SSH")
	if said, err := os.ReadFile(filepath.Join(dir, "fail")); err == nil {
		fmt.Fprintln(os.Stderr, string(said))
		os.Exit(255)
	}
	end := slices.Index(args, "--")
	if i := slices.Index(args, "-L"); i >= 0 {
		if _, err := os.Stat(filepath.Join(dir, "jump")); err == nil {
			// A jump host's ssh, which holds stderr and hears no signal but the last.
			c := exec.Command("sh", "-c", "trap '' TERM; sleep 20")
			c.Stderr = os.Stderr
			_ = c.Start()
		}
		spec := args[i+1]
		at := strings.LastIndex(spec[:strings.LastIndex(spec, ":127.0.0.1:")+1], ":")
		local, far := spec[:at], spec[at+1:]
		network := "unix"
		if !filepath.IsAbs(local) {
			network = "tcp4"
		}
		l, err := net.Listen(network, local)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(255)
		}
		for {
			c, err := l.Accept()
			if err != nil {
				os.Exit(1)
			}
			go func() {
				defer c.Close()
				f, err := net.Dial("tcp4", far)
				if err != nil {
					return
				}
				defer f.Close()
				go func() { _, _ = io.Copy(f, c); f.Close() }()
				_, _ = io.Copy(c, f)
			}()
		}
	}
	// host program -addr 127.0.0.1:port login-url
	program, far := args[end+2], args[end+4]
	if want, err := os.ReadFile(filepath.Join(dir, "program")); err == nil && string(want) != program {
		fmt.Fprintf(os.Stderr, "bash: line 1: %s: command not found\n", program)
		os.Exit(127)
	}
	f, _ := os.OpenFile(filepath.Join(dir, "logins"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	_, _ = f.WriteString("x")
	f.Close()
	fmt.Printf("Welcome!\nhttp://%s/#studio-login=ticket\n", far)
	os.Exit(0)
}

// farStudio stands in for the other computer's Studio.
type farStudio struct {
	*httptest.Server
	mu       sync.Mutex
	sessions int             // logins given
	live     map[string]bool // by cookie
	writes   int
	summary  string // what waits there; a Studio from before summaries has none
	decided  []string
}

func (f *farStudio) signedIn(r *http.Request) bool {
	c, err := r.Cookie(webauth.SessionCookie)
	f.mu.Lock()
	defer f.mu.Unlock()
	return err == nil && len(r.Cookies()) == 1 && f.live[c.Value]
}

func (f *farStudio) endLogins() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live = map[string]bool{}
}

func newFar(t *testing.T) *farStudio {
	f := &farStudio{live: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/exchange", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Token string }
		if json.NewDecoder(r.Body).Decode(&b) != nil || b.Token != "ticket" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.mu.Lock()
		f.sessions++
		v := "far-" + strconv.Itoa(f.sessions)
		f.live[v] = true
		if c, err := r.Cookie(webauth.SessionCookie); err == nil {
			delete(f.live, c.Value) // as Studio's own exchange does
		}
		f.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: webauth.SessionCookie, Value: v})
	})
	mux.HandleFunc("GET /api/auth/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"authenticated": f.signedIn(r)})
	})
	mux.HandleFunc("POST /api/auth/logout", func(_ http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(webauth.SessionCookie); err == nil {
			f.mu.Lock()
			delete(f.live, c.Value)
			f.mu.Unlock()
		}
	})
	mux.HandleFunc("GET /a/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "frame-ancestors http://"+r.Host)
		w.Header().Set("Allow-CSP-From", "http://"+r.Host)
		fmt.Fprint(w, r.Header.Get("Cookie"))
	})
	// A preview and DevTools, which have names of their own and see to their logins themselves.
	open := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !f.signedIn(r) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, port, _ := net.SplitHostPort(webauth.ShownAt(r))
			fmt.Fprintf(w, `{"url":"http://%s.localhost:%s/_login?token=x"}`, name, port)
		}
	}
	mux.HandleFunc("POST /api/environments/main/sandboxes/theirs/previews/3000/open", open("3000-theirs"))
	mux.HandleFunc("POST /api/environments/main/sandboxes/mine/previews/3000/open", open("3000-mine"))
	mux.HandleFunc("POST /api/environments/main/teammates/iris/browser/devtools", open("devtools-"+devtoolsToken))
	opened := func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "app", Value: "1"})
		http.SetCookie(w, &http.Cookie{Name: webauth.PreviewCookie, Value: "2"})
		http.SetCookie(w, &http.Cookie{Name: webauth.SessionCookie, Value: "3"})
		http.SetCookie(w, &http.Cookie{Name: webauth.StudioCookie, Value: "4"})
		http.SetCookie(w, &http.Cookie{Name: "wide", Value: "5", Domain: "localhost"})
		w.Header().Set("Clear-Site-Data", `"cookies"`)
		w.Header().Set("Content-Security-Policy", "frame-ancestors http://localhost:*")
		fmt.Fprintf(w, "opened %s host=%s origin=%s cookie=%s at=%s", r.URL.Path, r.Host, r.Header.Get("Origin"), r.Header.Get("Cookie"), webauth.ShownAt(r))
	}
	mux.HandleFunc("GET /api/stream", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("GET /api/live", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "http://"+r.Host || !f.signedIn(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "websocket")
		w.WriteHeader(http.StatusSwitchingProtocols)
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		line, _ := rw.ReadString('\n')
		fmt.Fprint(c, "echo "+line)
	})
	mux.HandleFunc("POST /api/environments/{env}/approvals/{id}/decide", func(w http.ResponseWriter, r *http.Request) {
		if !f.signedIn(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.PathValue("id") == "gone" {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"detail":"nothing waits\nfor this any more"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.decided = append(f.decided, r.PathValue("env")+"/"+r.PathValue("id")+" "+string(body))
		f.mu.Unlock()
	})
	mux.HandleFunc("GET /api/summary", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		sum := f.summary
		f.mu.Unlock()
		switch {
		case !f.signedIn(r):
			w.WriteHeader(http.StatusUnauthorized)
		case sum == "busy":
			w.WriteHeader(http.StatusInternalServerError)
		case sum == "":
			w.WriteHeader(http.StatusNotFound)
		default:
			fmt.Fprint(w, sum)
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") && !f.signedIn(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			f.mu.Lock()
			f.writes++
			f.mu.Unlock()
		}
		http.SetCookie(w, &http.Cookie{Name: "stray", Value: "1"})
		fmt.Fprintf(w, "far %s host=%s origin=%s", r.URL.Path, r.Host, r.Header.Get("Origin"))
	})
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Host, "3000-") || strings.HasPrefix(r.Host, "devtools-") {
			opened(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { f.CloseClientConnections(); f.Close() })
	return f
}

const devtoolsToken = "0123456789abcdef0123456789abcdef"

type near struct {
	*Service
	t       *testing.T
	web     *httptest.Server
	dir     string // the fake ssh's
	session string // a login of this Studio
	stop    func()
}

func newNear(t *testing.T) *near {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	auth, err := webauth.New(make([]byte, 32), func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	n := &near{t: t, dir: t.TempDir()}
	t.Setenv("CONNECTED_FAKE_SSH", n.dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	n.web = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	n.Service = &Service{Store: st, Auth: auth, Addr: n.web.Listener.Addr().String(), SSH: exe,
		Known: func(_ context.Context, computer string) bool { return computer == "mine" }}
	h = n.Handler(auth.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "near") })))
	ctx, cancel := context.WithCancel(context.Background())
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	n.stop = func() { cancel(); n.Wait() }
	t.Cleanup(func() { n.web.CloseClientConnections(); n.web.Close(); n.stop() })

	resp, err := http.Post("http://"+n.Addr+"/api/auth/exchange", "application/json", strings.NewReader(`{"token":"`+auth.IssueLogin()+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == webauth.SessionCookie {
			n.session = c.Value
		}
	}
	if n.session == "" {
		t.Fatalf("no login: %d", resp.StatusCode)
	}
	return n
}

// sessionID is the ID of the login's session, as a request with it has.
func (n *near) sessionID() string {
	var id string
	r := httptest.NewRequest(http.MethodGet, "http://"+n.Addr+"/api/x", nil)
	r.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: n.session})
	n.Auth.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { id, _ = webauth.SessionFrom(r.Context()) })).ServeHTTP(httptest.NewRecorder(), r)
	return id
}

func (n *near) add(f *farStudio) Studio {
	n.t.Helper()
	v, err := n.Add(n.t.Context(), New{Name: "My NAS", Host: "me@nas.lan", Port: portOf(f)})
	if err != nil {
		n.t.Fatal(err)
	}
	return v
}

func portOf(f *farStudio) int {
	u, _ := url.Parse(f.URL)
	p, _ := strconv.Atoi(u.Port())
	return p
}

// do sends a request to another Studio's address here.
func (n *near) do(method, id, path string, head map[string]string) (*http.Response, string) {
	n.t.Helper()
	req, _ := http.NewRequestWithContext(n.t.Context(), method, "http://"+n.Addr+path, nil)
	req.Host = n.host(id)
	for k, v := range head {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// open signs in at the Studio's address and returns the cookie.
func (n *near) open(id string) string {
	n.t.Helper()
	link, err := n.Open(n.t.Context(), id, n.sessionID(), "/e/main?x=1")
	if err != nil {
		n.t.Fatal(err)
	}
	u, _ := url.Parse(link)
	if u.Host != n.host(id) {
		n.t.Fatalf("link goes to %s", u.Host)
	}
	resp, body := n.do("GET", id, u.RequestURI(), map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"})
	if resp.StatusCode != 200 || !strings.Contains(body, "url=/e/main?x=1") || len(resp.Cookies()) != 1 {
		n.t.Fatalf("login: %d %s", resp.StatusCode, body)
	}
	if resp, _ := n.do("GET", id, u.RequestURI(), nil); resp.StatusCode != http.StatusForbidden {
		n.t.Fatalf("the link worked twice: %d", resp.StatusCode)
	}
	c := resp.Cookies()[0]
	return c.Name + "=" + c.Value
}

func TestServesAnotherStudio(t *testing.T) {
	f, n := newFar(t), newNear(t)
	v := n.add(f)
	if v.ID != "my-nas" || v.State != StateConnected {
		t.Fatalf("added %+v", v)
	}
	cookie := n.open(v.ID)
	own := "http://" + n.host(v.ID)

	resp, body := n.do("GET", v.ID, "/api/things", map[string]string{"Cookie": cookie + "; studio_session=" + n.session, "Sec-Fetch-Site": "same-origin"})
	if want := "far /api/things host=" + strings.TrimPrefix(f.URL, "http://") + " origin="; resp.StatusCode != 200 || body != want {
		t.Errorf("GET: %d %q, want %q", resp.StatusCode, body, want)
	}
	if len(resp.Cookies()) != 0 {
		t.Errorf("the other Studio's cookies came through: %v", resp.Cookies())
	}
	if resp, body := n.do("POST", v.ID, "/api/things", map[string]string{"Cookie": cookie, "Origin": own}); resp.StatusCode != 200 || !strings.HasSuffix(body, "origin="+f.URL) {
		t.Errorf("POST: %d %q", resp.StatusCode, body)
	}
	// A cookie planted by a page on another .localhost name doesn't lock out the real one.
	if resp, _ := n.do("GET", v.ID, "/api/things", map[string]string{"Cookie": "studio_connected=planted; " + cookie}); resp.StatusCode != 200 {
		t.Errorf("with a planted cookie: %d", resp.StatusCode)
	}
	// An artifact's own policy names the address here, and its request carries no login there.
	resp, body = n.do("GET", v.ID, "/a/token/index.html", map[string]string{"Sec-Fetch-Site": "cross-site"})
	if got := resp.Header.Get("Content-Security-Policy"); got != "frame-ancestors "+own || resp.Header.Get("Allow-CSP-From") != own || body != "" {
		t.Errorf("artifact: policy %q, cookies %q", got, body)
	}
	// The page learns where it is and the way back.
	_, body = n.do("GET", v.ID, "/api/auth/status", map[string]string{"Cookie": cookie})
	var st struct {
		Authenticated bool
		Connected     Connected
	}
	if err := json.Unmarshal([]byte(body), &st); err != nil || !st.Authenticated || st.Connected != (Connected{"My NAS", "http://" + n.Addr}) {
		t.Errorf("status: %s", body)
	}
	if resp, body := n.do("GET", "", "/", nil); resp.StatusCode == 200 {
		t.Errorf("a host without an ID answered: %s", body)
	}
}

func TestRefusesOthersPages(t *testing.T) {
	f, n := newFar(t), newNear(t)
	id := n.add(f).ID
	cookie := n.open(id)
	for name, c := range map[string]struct {
		method, path string
		head         map[string]string
		want         int
	}{
		"a page of a preview reads":        {"GET", "/api/things", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "no-cors"}, 403},
		"one on the same site":             {"GET", "/api/things", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		"a write from elsewhere":           {"POST", "/api/things", map[string]string{"Origin": "http://" + n.Addr}, 403},
		"a socket from elsewhere":          {"GET", "/api/live", map[string]string{"Origin": "http://" + n.Addr, "Connection": "Upgrade", "Upgrade": "websocket"}, 403},
		"framed elsewhere":                 {"GET", "/", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "iframe"}, 403},
		"its other Studios":                {"GET", "/api/studios", map[string]string{"Sec-Fetch-Site": "same-origin"}, 403},
		"a login for its own address":      {"POST", "/api/auth/exchange", map[string]string{"Origin": "http://" + n.host(id)}, 403},
		"its service worker":               {"GET", "/sw.js", map[string]string{"Service-Worker": "script"}, 404},
		"a link from elsewhere is a visit": {"GET", "/", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}, 200},
	} {
		c.head["Cookie"] = cookie
		if resp, body := n.do(c.method, id, c.path, c.head); resp.StatusCode != c.want {
			t.Errorf("%s: %d %q, want %d", name, resp.StatusCode, body, c.want)
		}
	}
	// Without the login here: a page goes by way of this Studio, and the rest gets nothing.
	page := map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	resp, _ := n.do("GET", id, "/e/main?a=b", page)
	if got, want := resp.Header.Get("Location"), "http://"+n.Addr+"/studios/my-nas?next=%2Fe%2Fmain%3Fa%3Db"; resp.StatusCode != http.StatusSeeOther || got != want {
		t.Errorf("signed out: %d to %q, want %q", resp.StatusCode, got, want)
	}
	page["Sec-Fetch-Site"] = "same-origin"
	if resp, _ := n.do("GET", id, "/", page); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a browser that keeps no cookie would go round for good: %d", resp.StatusCode)
	}
	for _, c := range []string{"", "studio_session=" + n.session, strings.TrimSuffix(cookie, cookie[len(cookie)-2:]) + "xx"} {
		if resp, _ := n.do("GET", id, "/api/things", map[string]string{"Cookie": c}); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("cookie %q: %d", c, resp.StatusCode)
		}
	}
	// One Studio's login is no other's.
	f2 := newFar(t)
	if _, err := n.Add(t.Context(), New{Host: "office", Port: portOf(f2)}); err != nil {
		t.Fatal(err)
	}
	if resp, _ := n.do("GET", "office", "/api/things", map[string]string{"Cookie": cookie}); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("the login of one opened the other: %d", resp.StatusCode)
	}
}

func TestStreamsEndWithTheLogin(t *testing.T) {
	f, n := newFar(t), newNear(t)
	id := n.add(f).ID
	cookie := n.open(id)

	// A socket passes both ways.
	c, err := net.Dial("tcp4", n.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET /api/live HTTP/1.1\r\nHost: %s\r\nOrigin: http://%[1]s\r\nCookie: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", n.host(id), cookie)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade: %v %v", resp, err)
	}
	fmt.Fprint(c, "hello\n")
	if line, _ := br.ReadString('\n'); line != "echo hello\n" {
		t.Errorf("socket said %q", line)
	}

	req, _ := http.NewRequest(http.MethodGet, "http://"+n.Addr+"/api/stream", nil)
	req.Host = n.host(id)
	req.Header.Set("Cookie", cookie)
	resp, err = http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	stream := bufio.NewReader(resp.Body)
	if line, err := stream.ReadString('\n'); line != "data: 1\n" {
		t.Fatalf("stream said %q, %v", line, err)
	}
	ended := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, stream); close(ended) }()
	out, _ := http.NewRequest(http.MethodPost, "http://"+n.Addr+"/api/auth/logout", nil)
	out.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: n.session})
	if resp, err := http.DefaultTransport.RoundTrip(out); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the stream outlived the login of this Studio")
	}
	if resp, _ := n.do("GET", id, "/api/things", map[string]string{"Cookie": cookie}); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("after the logout: %d", resp.StatusCode)
	}
}

func TestNewLoginWhenTheOldOneEnded(t *testing.T) {
	f, n := newFar(t), newNear(t)
	id := n.add(f).ID
	cookie := n.open(id)
	f.endLogins()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if resp, body := n.do("GET", id, "/api/things", map[string]string{"Cookie": cookie}); resp.StatusCode != 200 {
				t.Errorf("after the login ended there: %d %s", resp.StatusCode, body)
			}
		})
	}
	wg.Wait()
	if b, _ := os.ReadFile(filepath.Join(n.dir, "logins")); len(b) != 2 {
		t.Errorf("asked for %d logins, want 2", len(b))
	}
	// A write isn't sent twice.
	f.endLogins()
	head := map[string]string{"Cookie": cookie, "Origin": "http://" + n.host(id)}
	if resp, _ := n.do("POST", id, "/api/things", head); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("write: %d", resp.StatusCode)
	}
	if resp, _ := n.do("POST", id, "/api/things", head); resp.StatusCode != 200 || f.writes != 1 {
		t.Errorf("the next write: %d, %d done", resp.StatusCode, f.writes)
	}
	// Studio gives its login back when it stops.
	n.stop()
	if len(f.live) != 0 {
		t.Errorf("logins left there: %v", f.live)
	}
}

func TestProblems(t *testing.T) {
	f, n := newFar(t), newNear(t)
	fail := filepath.Join(n.dir, "fail")
	for said, want := range map[string]struct {
		text string
		wait bool
	}{
		"me@nas.lan: Permission denied (publickey).":                                            {"didn't take this computer's SSH key", true},
		"Host key verification failed.":                                                         {"doesn't know nas's host key yet", true},
		"@  WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!  @\nHost key verification failed.": {"another host key than before", true},
		"ssh: Could not resolve hostname nas: Name or service not known":                        {"isn't a name this computer finds", false},
		"ssh: connect to host nas port 22: Connection timed out":                                {"doesn't answer", false},
		"something else": {"something else", false},
	} {
		if err := os.WriteFile(fail, []byte(said), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := n.Add(t.Context(), New{Host: "nas", Port: portOf(f)})
		var p *Problem
		if !errors.As(err, &p) || !strings.Contains(p.Text, want.text) || p.Wait != want.wait {
			t.Errorf("%q: %+v", said, err)
		}
	}
	os.Remove(fail)
	if list, _ := n.List(t.Context()); len(list) != 0 {
		t.Errorf("a Studio that never connected was kept: %+v", list)
	}

	// The command isn't on the path of a command over SSH, but where the installer puts it.
	program := filepath.Join(n.dir, "program")
	_ = os.WriteFile(program, []byte("/opt/studio"), 0o600)
	if _, err := n.Add(t.Context(), New{Host: "nas", Port: portOf(f)}); err == nil || !strings.Contains(err.Error(), "wasn't found") {
		t.Errorf("no studio command: %v", err)
	}
	if _, err := n.Add(t.Context(), New{Host: "given", Port: portOf(f), Program: "/opt/studio"}); err != nil {
		t.Errorf("with its path: %v", err)
	}
	_ = os.WriteFile(program, []byte("~/.local/bin/studio"), 0o600)
	if _, err := n.Add(t.Context(), New{Host: "nas", Port: portOf(f)}); err != nil {
		t.Errorf("the installer's place: %v", err)
	}

	for _, c := range []New{{Host: "-oProxyCommand=x"}, {Host: "nas; rm"}, {Host: ""}, {Host: "a", Program: "studio; id"}, {Host: "a", Program: "$(id)"}, {Host: "a", Program: "-x"}, {Host: "nas"}} {
		if _, err := n.Add(t.Context(), c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestGoesDownAndComesBack(t *testing.T) {
	f, n := newFar(t), newNear(t)
	id := n.add(f).ID
	cookie := n.open(id)
	k, _ := n.conn(id)
	fail := filepath.Join(n.dir, "fail")
	if err := os.WriteFile(fail, []byte("Permission denied (publickey)."), 0o600); err != nil {
		t.Fatal(err)
	}
	k.up().stop()
	until(t, func() bool { return k.view().State == StateDown })
	if v, _ := n.Connect(t.Context(), id); v.State != StateDown || !v.Waits {
		t.Errorf("refused: %+v", v)
	}

	resp, body := n.do("GET", id, "/api/things", map[string]string{"Cookie": cookie})
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "SSH key") {
		t.Errorf("while down: %d %s", resp.StatusCode, body)
	}
	resp, _ = n.do("GET", id, "/e/x", map[string]string{"Cookie": cookie, "Accept": "text/html"})
	if got := resp.Header.Get("Location"); got != "http://"+n.Addr+"/studios/my-nas?next=%2Fe%2Fx" {
		t.Errorf("a page while down goes to %q", got)
	}
	if _, err := n.Open(t.Context(), id, n.sessionID(), "/"); err == nil || !strings.Contains(err.Error(), "SSH key") {
		t.Errorf("open while down: %v", err)
	}
	os.Remove(fail)
	if v, err := n.Connect(t.Context(), id); err != nil || v.State != StateConnected || v.Problem != "" {
		t.Errorf("again: %+v, %v", v, err)
	}
	if resp, _ := n.do("GET", id, "/api/things", map[string]string{"Cookie": cookie}); resp.StatusCode != 200 {
		t.Errorf("the login here ended with the connection: %d", resp.StatusCode)
	}
	if len(f.live) != 1 {
		t.Errorf("%d logins there, want the new one alone", len(f.live))
	}

	if v, err := n.Rename(t.Context(), id, "  Den \n"); err != nil || v.Name != "Den" || v.ID != id {
		t.Errorf("rename: %+v, %v", v, err)
	}
	if err := n.Remove(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if resp, _ := n.do("GET", id, "/api/things", map[string]string{"Cookie": cookie}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("removed: %d", resp.StatusCode)
	}
	if err := n.Remove(t.Context(), id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removed twice: %v", err)
	}
}

// A preview and DevTools of the other Studio open at their own names at this Studio's port, once a
// page of that Studio asked for them.
func TestPreviewsOfOthers(t *testing.T) {
	f, n := newFar(t), newNear(t)
	id := n.add(f).ID
	cookie := n.open(id)
	_, p, _ := net.SplitHostPort(n.Addr)
	get := func(host string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+n.Addr+"/page", nil)
		req.Host = host + ".localhost:" + p
		req.Header.Set("Origin", "http://"+req.Host)
		req.Header.Set("Cookie", "app=1; "+webauth.PreviewCookie+"=2; "+webauth.SessionCookie+"=mine; "+webauth.StudioCookie+"=mine")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	devtools := "devtools-" + devtoolsToken
	if resp, got := get("3000-theirs"); resp.StatusCode != http.StatusNotFound || !strings.Contains(got, "Open this preview again") {
		t.Errorf("a preview nobody opened: %d %s", resp.StatusCode, got)
	}
	if _, got := get(devtools); strings.Contains(got, "opened") {
		t.Errorf("DevTools nobody opened: %s", got)
	}
	head := map[string]string{"Cookie": cookie, "Origin": "http://" + n.host(id), "Accept-Encoding": "gzip"}
	for path, name := range map[string]string{
		"sandboxes/theirs/previews/3000/open": "3000-theirs", "sandboxes/mine/previews/3000/open": "3000-mine", "teammates/iris/browser/devtools": devtools,
	} {
		resp, got := n.do("POST", id, "/api/environments/main/"+path, head)
		if want := `{"url":"http://` + name + ".localhost:" + p + `/_login?token=x"}`; resp.StatusCode != 200 || got != want {
			t.Errorf("%s: %d %s", path, resp.StatusCode, got)
		}
	}
	for _, name := range []string{"3000-theirs", "8080-theirs", devtools} {
		resp, got := get(name)
		if name == "8080-theirs" {
			// Another port of the same computer; the stand-in there has no page for it.
			if strings.Contains(got, "Open this preview again") {
				t.Errorf("%s: %s", name, got)
			}
			continue
		}
		at := name + ".localhost:" + p
		if want := "opened /page host=" + at + " origin=http://" + at + " cookie=app=1; " + webauth.PreviewCookie + "=2 at=" + n.host(id); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, want)
		}
		var names []string
		for _, c := range resp.Cookies() {
			names = append(names, c.Name)
		}
		if strings.Join(names, " ") != "app "+webauth.PreviewCookie || resp.Header.Get("Clear-Site-Data") != "" {
			t.Errorf("%s sets %v, clears %q", name, names, resp.Header.Get("Clear-Site-Data"))
		}
		framed := strings.Contains(resp.Header.Get("Content-Security-Policy"), "http://"+n.host(id))
		if framed != (name == devtools) {
			t.Errorf("%s: %s", name, resp.Header.Get("Content-Security-Policy"))
		}
	}
	// What the other Studio says about a computer of this one counts for nothing.
	if _, got := get("3000-mine"); strings.Contains(got, "opened") || strings.Contains(got, "Open this preview again") {
		t.Errorf("a preview of a computer here: %s", got)
	}
	// Nor does what a third Studio says about one of the second's.
	f2 := newFar(t)
	other, err := n.Add(t.Context(), New{Host: "office", Port: portOf(f2)})
	if err != nil {
		t.Fatal(err)
	}
	head2 := map[string]string{"Cookie": n.open(other.ID), "Origin": "http://" + n.host(other.ID)}
	if resp, _ := n.do("POST", other.ID, "/api/environments/main/sandboxes/theirs/previews/3000/open", head2); resp.StatusCode != 200 {
		t.Fatalf("open at the third: %d", resp.StatusCode)
	}
	if _, got := get("3000-theirs"); !strings.Contains(got, "at="+n.host(id)) {
		t.Errorf("the third Studio took the preview: %s", got)
	}
	// They go with the connection.
	if err := n.Remove(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, got := get("3000-theirs"); strings.Contains(got, "opened") {
		t.Errorf("after disconnecting: %s", got)
	}
}

// A jump host's ssh may stay until its own connection times out: that holds up nothing here.
func TestEndsWithoutTheJumpHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell command")
	}
	f, n := newFar(t), newNear(t)
	_ = os.WriteFile(filepath.Join(n.dir, "jump"), nil, 0o600)
	n.add(f)
	start := time.Now()
	n.stop()
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("stopping took %s", d)
	}
}

// A Studio in a computer of another one is seen through that one's preview, whose computer it
// doesn't know. Connecting to others must not take that for a preview of theirs.
func TestThroughTheOuterStudio(t *testing.T) {
	f, n := newFar(t), newNear(t)
	n.add(f)
	_, p, _ := net.SplitHostPort(n.Addr)
	h := inner.Handler(n.Addr, n.Known, n.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "here ", inner.Through(r.Context())) })))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Host = p + "-outer.localhost:" + p
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if got := w.Body.String(); got != "here true" {
		t.Errorf("through the outer Studio: %d %s", w.Code, got)
	}
}

func until(t *testing.T, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("not in time")
}

func TestNewID(t *testing.T) {
	for name, want := range map[string]string{"nas": "nas", "My  NAS!": "my-nas", "Büro": "b-ro", "日本": "other", strings.Repeat("a", 50): strings.Repeat("a", 30), "taken": "taken-2"} {
		if got := newID(name, []string{"taken"}); got != want || !webauth.ValidStudioID(got) {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
