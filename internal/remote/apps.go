package remote

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/preview"
)

// Apps of teammates on paired devices (docs/design/apps.md, "On paired devices"). An app's page
// is written by an agent and counts as hostile. Each app the user lets devices open has a TLS
// port of its own on the listener's addresses, and while there is one, Studio answers by name
// only: in a browser the address is another site than the name, so the page has no cookie of
// Studio's and its requests to Studio are cross-site. What the address doesn't keep apart, its
// own ports, the gate here does:
//
//   - the Host must be the app's address and port. Nothing is routed by Host;
//   - only the app's own pages and an address the user typed get through, by Sec-Fetch-Site, so
//     another app's page can't load, frame or call this one. Upgrades and unsafe methods need the
//     app's own Origin. A browser too old to say gets nothing;
//   - a session, whose cookie a one-time ticket of Studio's page buys, names the device and the
//     app. The device is checked on every request, and a revoke ends what it has under way;
//   - no cookie crosses: the app's own stay here, in a jar of the session, as a browser sends
//     a host's cookies to each of its ports and lets the scripts of each read them.

const (
	// appLoginPath takes a ticket. Nothing below appStudioPath reaches an app.
	appStudioPath = "/__studio/"
	appLoginPath  = appStudioPath + "app-login"
	appScriptPath = appStudioPath + "app.js"
	appCookie     = "__Host-studio_app_" // and the port: an address's cookies go to each of its ports

	appTicketFor  = time.Minute
	appSessionFor = 8 * time.Hour
	// appJarFor is how long an app's cookies outlast its session, for the device's next one.
	appJarFor = 7 * 24 * time.Hour
	// maxAppTickets bounds the tickets waiting, and maxAppCookies an app's cookies per device.
	maxAppTickets   = 64
	maxAppCookies   = 100
	maxAppCookieLen = 4096
	// AppPortCount is how many ports apps have, from FirstAppPort on.
	AppPortCount = 100
)

// DeviceApp is an app that paired devices may open, on a port of its own.
type DeviceApp struct {
	ID    string
	Title string
	Port  int
	// SandboxID and SandboxPort are the computer and port of a preview (previews.go). An app of a
	// teammate has none: Apps says where it runs. Reused: its port was another preview's.
	SandboxID   string
	SandboxPort int
	Reused      bool
}

// Apps are the apps of teammates (apps.Service).
type Apps interface {
	// ForDevices lists the apps paired devices may open.
	ForDevices(ctx context.Context) ([]DeviceApp, error)
	// EnterApp says where an app runs, and counts the request as a use of it until done is
	// called. For a page of an app that doesn't answer it starts the app, answers the request
	// itself and reports false.
	EnterApp(w http.ResponseWriter, r *http.Request, id string, page bool) (sandboxID string, port int, done func(), ok bool)
	DialApp(ctx context.Context, sandboxID string, port int) (net.Conn, error)
}

// appPort is one app on one address.
type appPort struct {
	app  DeviceApp
	host string // address:port
	l    *trackedListener
	srv  *http.Server
	tr   *http.Transport
}

func (p *appPort) close() {
	p.l.closeAll()
	_ = p.srv.Close()
	p.tr.CloseIdleConnections()
}

// isAddr reports whether a name of the listener is an address.
func isAddr(name string) bool {
	_, err := netip.ParseAddr(name)
	return err == nil
}

// --- the listeners --------------------------------------------------------------------------

// AppsChanged opens and closes the ports of apps anew, soon.
func (s *Server) AppsChanged() {
	select {
	case s.kick <- struct{}{}:
	default: // one is due already
	}
}

// CloseApp ends what devices have open of an app, and their sessions, now.
func (s *Server) CloseApp(id string) {
	s.mu.Lock()
	for key, p := range s.appPorts {
		if p.app.ID == id {
			p.close()
			delete(s.appPorts, key)
		}
	}
	s.mu.Unlock()
	s.door.forget(id)
}

// deviceApps are the apps and previews to open ports for. An app that can't be told counts as
// closed.
func (s *Server) deviceApps(ctx context.Context) []DeviceApp {
	previews := s.openPreviews(s.Devices.clock())
	if s.Apps == nil {
		return previews
	}
	list, err := s.Apps.ForDevices(ctx)
	if err != nil {
		s.logger().Warn("remote access: list the apps devices may open; none is open", "err", err)
		return previews
	}
	return append(list, previews...)
}

// portTaken begins the problem of an app whose port couldn't be opened.
const portTaken = "It can't open its port: "

const noNameForApps = "Devices open Studio by this computer's address, which apps need for themselves. Give Studio a name in Settings → Remote access first."

// openAppsLocked brings the ports of apps in line with the list and the addresses: those that
// should be closed close, and new ones open. Studio gives up its address for them (byName), so
// without a name for Studio none opens. It does so as soon as devices may open previews.
func (s *Server) openAppsLocked(addrs []netip.Addr, apps []DeviceApp) (changed bool) {
	byName := len(addrs) > 0 && (len(apps) > 0 || s.previewsOn) && len(s.names) > 0 && !isAddr(s.names[0])
	changed = s.byName != byName
	s.byName = byName
	problems := map[string]string{}
	want := map[string]DeviceApp{}
	for _, a := range apps {
		switch {
		case len(addrs) == 0:
		case !byName:
			problems[a.ID] = noNameForApps
		case a.Port == s.port:
			problems[a.ID] = fmt.Sprintf("Its port %d is the one Studio answers devices on. Set another for Studio in Settings → Remote access.", a.Port)
		default:
			for _, addr := range addrs {
				want[netip.AddrPortFrom(addr, uint16(a.Port)).String()] = a
			}
		}
	}
	for key, p := range s.appPorts {
		if want[key] != p.app {
			p.close()
			delete(s.appPorts, key)
			changed = true
		}
	}
	for key, a := range want {
		if s.appPorts[key] != nil {
			continue
		}
		raw, err := s.listen(key)
		if err != nil {
			problems[a.ID] = portTaken + err.Error()
			continue
		}
		if s.appPorts == nil {
			s.appPorts = map[string]*appPort{}
		}
		p := s.newAppPort(a, key, raw)
		s.appPorts[key] = p
		changed = true
		s.logger().Info("remote access: an app is open to devices", "app", a.ID, "addr", key)
		go func() {
			if err := p.srv.Serve(tls.NewListener(p.l, s.tlsConfig())); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				s.logger().Warn("remote access: an app's port stopped", "addr", key, "err", err)
			}
		}()
	}
	if !maps(problems, s.appProblems) {
		changed = true
	}
	s.appProblems = problems
	return changed
}

func (s *Server) closeAppsLocked() {
	for key, p := range s.appPorts {
		p.close()
		delete(s.appPorts, key)
	}
	s.byName, s.appProblems = false, nil
}

func (s *Server) newAppPort(a DeviceApp, host string, raw net.Listener) *appPort {
	p := &appPort{app: a, host: host, l: &trackedListener{Listener: raw, conns: map[*trackedConn]struct{}{}}}
	p.tr = &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			id, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			n, _ := strconv.Atoi(port)
			if a.preview() {
				if s.DialPreview == nil {
					return nil, errors.New("previews aren't available")
				}
				return s.DialPreview(ctx, id, n)
			}
			return s.Apps.DialApp(ctx, id, n)
		},
		MaxIdleConnsPerHost:    8,
		IdleConnTimeout:        30 * time.Second,
		MaxResponseHeaderBytes: 1 << 20,
	}
	p.srv = &http.Server{
		Handler:           s.appGate(p),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
		ErrorLog:          slog.NewLogLogger(s.logger().Handler(), slog.LevelDebug),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){}, // HTTP/1.1 only, as Studio's
	}
	return p
}

// FreeAppPort finds a port for an app that has none yet: one no app ever had (used), and that
// is free on this computer now. It refuses while devices reach Studio not at all or only by its
// address.
func (s *Server) FreeAppPort(used map[int]bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.listeners) == 0 {
		return 0, ErrOff
	}
	if len(s.names) == 0 || isAddr(s.names[0]) {
		return 0, errors.New(noNameForApps)
	}
	addrs := s.addrsLocked()
	first := s.FirstAppPort
	if first == 0 {
		first = s.DefaultPort + 19 // 7900
	}
	for port := first; port < first+AppPortCount && port <= 65535; port++ {
		if used[port] || port == s.port || slices.Contains(s.Reserved, port) {
			continue
		}
		free := true
		for _, a := range addrs {
			l, err := s.listen(netip.AddrPortFrom(a, uint16(port)).String())
			if err != nil {
				free = false
				break
			}
			_ = l.Close()
		}
		if free {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no port is left for another app on devices: %d to %d were all used, and an app keeps its port for good", first, first+AppPortCount-1)
}

// AppProblem says why devices don't reach an app they may open; "" when they do.
func (s *Server) AppProblem(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.listeners) == 0 {
		return "Remote access is off."
	}
	return s.appProblems[id]
}

// --- the way in -----------------------------------------------------------------------------

// AppLogin returns the address at which the device opens an app: it works once, within a
// minute. local is the address the device reached Studio on, whose port of the app it gets.
func (s *Server) AppLogin(device, app string, local net.Addr) (string, error) {
	return s.appLogin(device, app, "/", local)
}

// appLogin is AppLogin landing on the page next.
func (s *Server) appLogin(device, app, next string, local net.Addr) (string, error) {
	if !s.Devices.Paired(device) {
		return "", errors.New("this device isn't paired")
	}
	host := ""
	s.mu.Lock()
	for key, p := range s.appPorts {
		if p.app.ID != app {
			continue
		}
		if a, ok := local.(*net.TCPAddr); ok && strings.HasPrefix(key, a.IP.String()+":") {
			host = key
			break
		}
		if host == "" || key < host {
			host = key
		}
	}
	s.mu.Unlock()
	if host == "" {
		return "", errors.New("devices can't open this app now: turn on “Also on paired devices” for it on the computer running Studio")
	}
	token, err := s.door.issue(device, app, next, s.Devices.clock())
	if err != nil {
		return "", err
	}
	return "https://" + host + appLoginPath + "?token=" + token, nil
}

// appDoor has the tickets and sessions of devices in apps. They live in memory: after a restart
// a device opens its apps from Studio again.
type appDoor struct {
	mu       sync.Mutex
	tickets  map[[32]byte]appTicket
	sessions map[[32]byte]*appSession
}

type appTicket struct {
	device, app string
	next        string // the page to land on
	expires     time.Time
}

type appSession struct {
	device, app string
	expires     time.Time
	jar         *guestJar
}

func (d *appDoor) issue(device, app, next string, now time.Time) (string, error) {
	token, err := randomToken(32, base64.RawURLEncoding)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tickets == nil {
		d.tickets = map[[32]byte]appTicket{}
	}
	for k, t := range d.tickets {
		if !now.Before(t.expires) {
			delete(d.tickets, k)
		}
	}
	if len(d.tickets) >= maxAppTickets {
		return "", errors.New("too many apps are being opened at once: try again in a minute")
	}
	d.tickets[sha256.Sum256([]byte(token))] = appTicket{device, app, next, now.Add(appTicketFor)}
	return token, nil
}

// redeem turns a ticket for app into a session, which replaces the one the device had there and
// takes over the app's cookies. first reports that the device had none there: it is new to the
// app, as far as this run of Studio knows.
func (d *appDoor) redeem(token, app string, now time.Time) (value, next string, first, ok bool) {
	key := sha256.Sum256([]byte(token))
	d.mu.Lock()
	defer d.mu.Unlock()
	t, ok := d.tickets[key]
	delete(d.tickets, key)
	if !ok || t.app != app || !now.Before(t.expires) {
		return "", "", false, false
	}
	value, err := randomToken(32, base64.RawURLEncoding)
	if err != nil {
		return "", "", false, false
	}
	n := &appSession{device: t.device, app: app, expires: now.Add(appSessionFor)}
	for k, old := range d.sessions {
		if old.device == t.device && old.app == app {
			n.jar = old.jar
			delete(d.sessions, k)
		} else if now.After(old.expires.Add(appJarFor)) {
			delete(d.sessions, k)
		}
	}
	if first = n.jar == nil; first {
		n.jar = newGuestJar()
	}
	if d.sessions == nil {
		d.sessions = map[[32]byte]*appSession{}
	}
	d.sessions[sha256.Sum256([]byte(value))] = n
	return value, t.next, first, true
}

func (d *appDoor) session(value, app string, now time.Time) (*appSession, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.sessions[sha256.Sum256([]byte(value))]
	return s, ok && s.app == app && now.Before(s.expires)
}

func (d *appDoor) forget(app string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, t := range d.tickets {
		if t.app == app {
			delete(d.tickets, k)
		}
	}
	for k, s := range d.sessions {
		if s.app == app {
			delete(d.sessions, k)
		}
	}
}

// --- the gate -------------------------------------------------------------------------------

type appPlaceKey struct{}

// appPlace is where a request that passed the gate goes.
type appPlace struct {
	sandboxID string
	port      int
	jar       *guestJar
}

func (s *Server) appGate(p *appPort) http.Handler {
	origin := "https://" + p.host
	proxy := s.appProxy(p, origin)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAppPolicy(w.Header())
		page := r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" && !Upgrade(r)
		refuse := func(status int, why string) {
			if page {
				writeAppRefusal(w, status, why)
				return
			}
			http.Error(w, why, status)
		}
		if !strings.EqualFold(r.Host, p.host) {
			refuse(http.StatusMisdirectedRequest, "Unknown host.")
			return
		}
		if path := r.URL.Path; strings.HasPrefix(path, appStudioPath) {
			switch {
			case path == appLoginPath && page && r.Header.Get("Sec-Fetch-Dest") == "document":
				s.serveAppLogin(w, r, p)
			case path == appScriptPath && safeMethod(r.Method):
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
				_, _ = w.Write(appScript)
			default:
				refuse(http.StatusNotFound, "Nothing is here.")
			}
			return
		}
		site, from := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
		switch {
		// Chromium sends no Sec-Fetch-Site with an upgrade, but every browser its Origin.
		case Upgrade(r) && (from != origin || site != "" && site != "same-origin"),
			!Upgrade(r) && site != "same-origin" && site != "none",
			!safeMethod(r.Method) && from != origin:
			refuse(http.StatusForbidden, "Open this "+p.app.noun()+" from Studio.")
			return
		// A service worker would outlive the session, and answer in the gate's place.
		case r.Header.Get("Service-Worker") != "":
			refuse(http.StatusForbidden, "Apps and previews on devices have no service workers.")
			return
		}
		value, _ := singleCookie(r, appCookie+strconv.Itoa(p.app.Port))
		sess, ok := s.door.session(value, p.app.ID, s.Devices.clock())
		if !ok {
			refuse(http.StatusUnauthorized, "Open this "+p.app.noun()+" from Studio.")
			return
		}
		ctx, done, err := s.Devices.enter(r, sess.device, sess.expires)
		if errors.Is(err, errManyStreams) {
			refuse(http.StatusTooManyRequests, "This device has too many pages open. Close some, then reload.")
			return
		}
		if err != nil {
			refuse(http.StatusUnauthorized, "This device isn't paired with Studio any more.")
			return
		}
		defer done()
		r = r.WithContext(ctx)
		id, port := p.app.SandboxID, p.app.SandboxPort
		if !p.app.preview() {
			var left func()
			if id, port, left, ok = s.Apps.EnterApp(w, r, p.app.ID, page); !ok {
				return
			}
			defer left()
		}
		clear(w.Header()) // the proxy sets them on the app's answer: twice, a browser ignores some
		proxy.ServeHTTP(finalOnly{w}, r.WithContext(context.WithValue(ctx, appPlaceKey{}, appPlace{id, port, sess.jar})))
	})
}

var (
	errManyStreams = errors.New("too many streams")
	errNotPaired   = errors.New("not paired")
)

// enter counts r as a request of device id, which a revoke ends, at the latest until expires.
func (ds *Devices) enter(r *http.Request, id string, expires time.Time) (context.Context, func(), error) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := ds.loadLocked(r.Context()); err != nil {
		return nil, nil, err
	}
	d, ok := ds.devices[id]
	if !ok || d.signedOut || d.expired(ds.clock()) {
		return nil, nil, errNotPaired
	}
	ctx, cancel := context.WithTimeout(r.Context(), expires.Sub(ds.clock()))
	done, ok := ds.trackLocked(d, &live{cancel: cancel, conn: connFrom(r.Context())}, stream(r))
	if !ok {
		cancel()
		return nil, nil, errManyStreams
	}
	return ctx, func() { done(); cancel() }, nil
}

// serveAppLogin trades a ticket for a session. The cookie is Strict, which a browser doesn't send
// on a redirect of a visit that began on another site, Studio's, so the page goes on by itself.
func (s *Server) serveAppLogin(w http.ResponseWriter, r *http.Request, p *appPort) {
	value, next, first, ok := s.door.redeem(r.URL.Query().Get("token"), p.app.ID, s.Devices.clock())
	if !ok {
		writeAppRefusal(w, http.StatusUnauthorized, "This link was used already or is too old. Open the "+p.app.noun()+" from Studio again.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: appCookie + strconv.Itoa(p.app.Port), Value: value, Path: "/",
		MaxAge: int(appSessionFor / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	if p.app.Reused && first {
		// What the port's last preview kept in this browser. Never "cookies": those of an address
		// are its other ports' too.
		h.Set("Clear-Site-Data", `"storage"`)
	}
	_ = appHopPage.Execute(w, struct{ Title, Next string }{p.app.Title, next})
}

// --- the proxy ------------------------------------------------------------------------------

// appScript empties document.cookie: what an app's script put there, the scripts of every app on
// the address could read. It is for the apps that mean well; one that gets around it finds
// nothing, as no app's cookies are in the browser.
var appScript = []byte(`(function(){"use strict";
try{Object.defineProperty(Document.prototype,"cookie",{configurable:false,enumerable:true,get:function(){return ""},set:function(){}})}catch(e){}
try{Object.defineProperty(window,"cookieStore",{configurable:false,value:undefined})}catch(e){}
})();
`)

var appScriptTag = []byte(`<script src="` + appScriptPath + `"></script>`)

// setAppPolicy sets the headers every answer on an app's port has, the app's own replaced.
func setAppPolicy(h http.Header) {
	h.Set("Cache-Control", "private, no-store") // no page of it outlives the session
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Origin-Agent-Cluster", "?1") // document.domain would join two ports of the address
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Frame-Options", "SAMEORIGIN")
}

// guestHeaders are headers of an app's answer that act on more than its page: on the address's
// other ports, on the browser's storage, or on where its requests go.
var guestHeaders = []string{"Set-Cookie", "Set-Cookie2", "Clear-Site-Data", "Strict-Transport-Security", "Alt-Svc", "Service-Worker-Allowed",
	"Report-To", "Reporting-Endpoints", "Nel", "Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Trailer"}

func (s *Server) appProxy(p *appPort, origin string) http.Handler {
	return &httputil.ReverseProxy{
		Transport: p.tr,
		ErrorLog:  slog.NewLogLogger(s.logger().Handler(), slog.LevelDebug),
		Rewrite: func(pr *httputil.ProxyRequest) {
			at, _ := pr.In.Context().Value(appPlaceKey{}).(appPlace)
			pr.SetURL(&url.URL{Scheme: "http", Host: net.JoinHostPort(at.sandboxID, strconv.Itoa(at.port))})
			// The program is told what it serves as, not where the device found it.
			local := net.JoinHostPort("localhost", strconv.Itoa(at.port))
			pr.Out.Host = local
			h := pr.Out.Header
			if h.Get("Origin") == origin {
				h.Set("Origin", "http://"+local)
			}
			if rest, ok := strings.CutPrefix(h.Get("Referer"), origin+"/"); ok {
				h.Set("Referer", "http://"+local+"/"+rest)
			} else {
				h.Del("Referer")
			}
			h.Del("Cookie")
			for _, c := range at.jar.cookies(pr.In.URL) {
				pr.Out.AddCookie(c)
			}
			if pr.In.Header.Get("Sec-Fetch-Mode") == "navigate" {
				h.Del("Accept-Encoding") // the transport decodes what it asks for, so the script's tag fits in
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			at, _ := resp.Request.Context().Value(appPlaceKey{}).(appPlace)
			at.jar.set(resp.Request.URL, resp.Cookies())
			for _, k := range guestHeaders {
				resp.Header.Del(k)
			}
			setAppPolicy(resp.Header)
			resp.Header.Add("Content-Security-Policy", "frame-ancestors 'self'") // besides the app's own
			if to := resp.Header.Get("Location"); to != "" {
				resp.Header.Set("Location", appLocation(to, origin, at.port))
			}
			if resp.Request.Header.Get("Sec-Fetch-Mode") == "navigate" {
				preview.InsertInPage(resp, appScriptTag)
			}
			s.countPreview(p.app, resp.StatusCode)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			s.logger().Debug("remote access: an app didn't answer", "app", p.app.ID, "err", err)
			setAppPolicy(w.Header())
			if p.app.preview() {
				s.countPreview(p.app, http.StatusBadGateway)
				writeAppRefusal(w, http.StatusBadGateway, fmt.Sprintf("Nothing answered on port %d. Start a server on the computer that listens there, then reload.", p.app.SandboxPort))
				return
			}
			writeAppRefusal(w, http.StatusBadGateway, "The app didn't answer. Try again, or look at its logs in Studio.")
		},
	}
}

// countPreview counts an answer of a preview, as one on the computer running Studio is.
func (s *Server) countPreview(a DeviceApp, status int) {
	if !a.preview() || s.CountPreview == nil {
		return
	}
	if status == http.StatusSwitchingProtocols {
		status = 0
	}
	s.CountPreview(a.SandboxID, a.SandboxPort, status)
}

// appLocation is a redirect of an app as the device can follow it: the app knows itself as
// localhost.
func appLocation(to, origin string, port int) string {
	u, err := url.Parse(to)
	if err != nil || u.Host == "" {
		return to
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "0.0.0.0", "::1":
	default:
		return to
	}
	if u.Port() != strconv.Itoa(port) {
		return to
	}
	o, _ := url.Parse(origin)
	u.Scheme, u.Host, u.User = o.Scheme, o.Host, nil
	return u.String()
}

// finalOnly drops interim answers (1xx), whose headers no policy went over.
type finalOnly struct{ http.ResponseWriter }

func (w finalOnly) WriteHeader(code int) {
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w finalOnly) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// guestJar keeps the cookies an app set for one device. The app serves plain HTTP to Studio but
// HTTPS to the device, so its Secure cookies count.
type guestJar struct {
	mu   sync.Mutex
	jar  *cookiejar.Jar
	seen map[string]bool // name and path of every cookie it ever took, which bounds it
}

func newGuestJar() *guestJar {
	jar, _ := cookiejar.New(nil) // it fails never
	return &guestJar{jar: jar, seen: map[string]bool{}}
}

func jarURL(u *url.URL) *url.URL {
	return &url.URL{Scheme: "https", Host: "localhost", Path: u.Path}
}

func (j *guestJar) cookies(u *url.URL) []*http.Cookie { return j.jar.Cookies(jarURL(u)) }

func (j *guestJar) set(u *url.URL, list []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var kept []*http.Cookie
	for _, c := range list {
		c.Domain = "" // it is one host to the app
		key := c.Name + "\x00" + c.Path
		if c.Path == "" {
			key += u.Path
		}
		if len(c.Name)+len(c.Value) > maxAppCookieLen || len(key) > maxAppCookieLen || !j.seen[key] && len(j.seen) >= maxAppCookies {
			continue
		}
		j.seen[key] = true
		kept = append(kept, c)
	}
	j.jar.SetCookies(jarURL(u), kept)
}

// nameOnly tells a device that opens Studio by the address the apps have now where Studio is.
func (s *Server) nameOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if !isAddr(host) {
			next.ServeHTTP(w, r)
			return
		}
		s.mu.Lock()
		byName, at := s.byName, s.urlLocked()
		s.mu.Unlock()
		if !byName {
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
		w.WriteHeader(http.StatusMisdirectedRequest)
		_ = nameOnlyPage.Execute(w, at)
	})
}

// --- its pages ------------------------------------------------------------------------------

const appPageHead = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<style>:root{color-scheme:light dark}body{font:15px/1.5 system-ui,sans-serif;margin:15vh auto 0;max-width:30rem;padding:0 1.5rem}</style>`

var appHopPage = template.Must(template.New("hop").Parse(appPageHead +
	`<meta http-equiv="refresh" content="0;url={{.Next}}"><title>{{.Title}}</title></head><body><p>Opening {{.Title}}… <a href="{{.Next}}">Go on</a></p></body></html>`))

var appRefusalPage = template.Must(template.New("refusal").Parse(appPageHead + `<title>Sandbox Studio</title></head><body><p>{{.}}</p></body></html>`))

var nameOnlyPage = template.Must(template.New("name").Parse(appPageHead +
	`<title>Sandbox Studio</title></head><body><p>Studio answers at <a href="{{.}}">{{.}}</a>. This address is for apps and previews.</p></body></html>`))

func writeAppRefusal(w http.ResponseWriter, status int, why string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = appRefusalPage.Execute(w, why)
}
