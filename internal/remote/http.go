package remote

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// pairRequests requests a minute from one address may go to /api/pair/info and claim.
	pairRequests = 10
	maxPairBody  = 4096
)

// deviceCheck is the remote listener's authentication: it serves the CA and the pairing
// endpoints to anyone, and lets an /api request through only with a paired device's cookie.
// It never reads studio_session or the control token, and has no launch, exchange or quit
// endpoint. The web UI's files need no cookie, so that /pair can load.
func (s *Server) deviceCheck(next http.Handler) http.Handler {
	ds := &s.Devices
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		path := r.URL.Path
		if isAPIPath(path) {
			w.Header().Set("Cache-Control", "no-store")
		}
		// A phone waiting for the host's Allow asks for its claim's state every few seconds.
		// Its 256-bit claim token guards that, so it isn't limited: a slow Allow mustn't lose the
		// phone its cookie, while the host already lists the device.
		if path == "/api/pair/status" {
			s.servePair(w, r, ip)
			return
		}
		ds.mu.Lock()
		err := ds.loadLocked(r.Context())
		blocked := err == nil && ds.failures.over(ip, ds.clock())
		ds.mu.Unlock()
		if err != nil {
			http.Error(w, "remote access can't read its devices", http.StatusInternalServerError)
			return
		}
		if blocked {
			writeProblem(w, http.StatusTooManyRequests, "Too many failed attempts",
				"Too many failed attempts from this address. Try again in 10 minutes.")
			return
		}
		switch {
		case path == "/ca.crt" || path == "/ca.mobileconfig":
			s.serveCA(w, r)
			return
		case strings.HasPrefix(path, "/api/pair/"):
			if s.pairLimit().add(ip, ds.clock()) {
				writeProblem(w, http.StatusTooManyRequests, "Too many requests", "Wait a minute, then try again.")
				return
			}
			s.servePair(w, r, ip)
			return
		case path == "/api/auth/status":
			s.serveStatus(w, r, ip)
			return
		case path == "/api/auth/logout":
			s.serveLogout(w, r, ip)
			return
		case path == "/api/auth/passkey/options" || path == "/api/auth/passkey":
			s.servePasskey(w, r, ip)
			return
		case strings.HasPrefix(path, "/api/auth/"):
			http.NotFound(w, r) // no launch, exchange or quit here
			return
		}

		ds.mu.Lock()
		d, state := ds.fromCookieLocked(w, r, ip)
		ok := state == cookieOK || state == cookieStale
		var done func()
		var cancel context.CancelFunc
		ctx := r.Context()
		if ok {
			ctx, cancel = context.WithCancel(WithDevice(ctx, d.requestView(ds.clock(), state)))
			done, ok = ds.trackLocked(d, &live{cancel: cancel, conn: connFrom(r.Context())}, stream(r))
			if !ok {
				ds.mu.Unlock()
				cancel()
				writeProblem(w, http.StatusTooManyRequests, "Too many open streams", "This device has too many pages open. Close some, then reload.")
				return
			}
		}
		ds.mu.Unlock()
		if !ok {
			switch {
			case !isAPIPath(path):
				next.ServeHTTP(w, r)
			case state == cookieSignedOut:
				writeTyped(w, signInProblem())
			default:
				writeProblem(w, http.StatusUnauthorized, "Pair this device",
					"This device isn't paired with Studio, or its pairing ended. Open /pair to pair it.")
			}
			return
		}
		defer cancel()
		defer done()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// fromCookieLocked returns the device whose cookie r carries, and records the visit of a
// paired one. A cookie that names no device, or has the wrong secret, counts as a failed check
// on the API only: a browser that kept a revoked device's cookie sends it with the page and
// each of its files, and that mustn't block its address. The answer clears such a cookie, and
// an expired one, so the browser stops sending it and can pair again, and has the browser drop
// the offline copies the device kept.
func (ds *Devices) fromCookieLocked(w http.ResponseWriter, r *http.Request, ip string) (*device, cookieState) {
	value, present := singleCookie(r, DeviceCookie)
	if !present {
		return nil, cookieMissing
	}
	d, state := ds.check(r.Context(), value)
	switch state {
	case cookieWrong:
		if isAPIPath(r.URL.Path) {
			ds.failedLocked(r.Context(), ip, "a device cookie that isn't valid")
		}
		endDevice(w)
	case cookieExpired:
		endDevice(w)
	case cookieOK, cookieStale:
		ds.seenLocked(r.Context(), d, ip)
	}
	return d, state
}

// clearDeviceCookie tells the browser to drop its device cookie. The attributes are the
// cookie's own: a __Host- cookie is only replaced by one with Secure and Path=/.
func clearDeviceCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: DeviceCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

// endDevice tells a browser that its pairing is over: its cookie goes, and what it kept.
func endDevice(w http.ResponseWriter) {
	clearDeviceCookie(w)
	clearSite(w)
}

func singleCookie(r *http.Request, name string) (string, bool) {
	var value string
	n := 0
	for _, c := range r.Cookies() {
		if c.Name == name {
			value = c.Value
			n++
		}
	}
	return value, n == 1
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) serveCA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	ca := s.ca
	s.mu.Unlock()
	if ca == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/ca.mobileconfig" {
		w.Header().Set("Content-Type", "application/x-apple-aspen-config")
		w.Header().Set("Content-Disposition", `attachment; filename="sandbox-studio.mobileconfig"`)
		_, _ = w.Write(ca.MobileConfig())
		return
	}
	// Android and desktop browsers take a PEM certificate with this type as a CA to install.
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="sandbox-studio-ca.crt"`)
	_, _ = w.Write(ca.PEM())
}

// statusView is /api/auth/status on the remote listener.
type statusView struct {
	Authenticated bool `json:"authenticated"`
	Remote        bool `json:"remote"`
	// Tier is step-up for a device with a passkey for this name: it may do step-up operations
	// after a check.
	Tier   Tier    `json:"tier"`
	Device *Device `json:"device,omitempty"`
	// SignIn: the device's pairing expired, and its passkey signs it in again.
	SignIn bool `json:"signIn,omitempty"`
	// PasskeyName is the name passkeys belong to here; empty when the device uses an address.
	PasskeyName string `json:"passkeyName,omitempty"`
	// URL is the address devices should open, by the listener's name.
	URL string `json:"url,omitempty"`
	// OfflineDays is how many days after this answer the device may show what it kept of Studio
	// without a connection; 0, also for a device that isn't signed in, is not at all.
	OfflineDays int `json:"offlineDays"`
	// Previews: devices may open previews of the ports of computers.
	Previews bool `json:"previews"`
}

func (s *Server) serveStatus(w http.ResponseWriter, r *http.Request, ip string) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	rpID, _, _ := relyingParty(r)
	out := statusView{Remote: true, Tier: Steer, PasskeyName: rpID, URL: s.URL()}
	offlineDays, previews := s.OfflineDays(), s.previewsOpen()
	ds := &s.Devices
	ds.mu.Lock()
	d, state := ds.fromCookieLocked(w, r, ip)
	if state == cookieOK || state == cookieStale || state == cookieSignedOut {
		v := d.requestView(ds.clock(), state)
		out.Device = &v
		out.Authenticated, out.SignIn = state != cookieSignedOut, state == cookieSignedOut
		if out.Authenticated {
			out.OfflineDays, out.Previews = offlineDays, previews
		}
		if rpID != "" && d.usable(rpID) {
			out.Tier = StepUp
		}
	}
	ds.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

// serveLogout revokes the device that asks: a device's sign-in is its pairing. A device that
// waits to sign in again may give up and sign out too.
func (s *Server) serveLogout(w http.ResponseWriter, r *http.Request, ip string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ds := &s.Devices
	ds.mu.Lock()
	d, state := ds.fromCookieLocked(w, r, ip)
	ok := state == cookieOK || state == cookieStale || state == cookieSignedOut
	id := ""
	if ok {
		id = d.ID
	}
	ds.mu.Unlock()
	if !ok {
		writeProblem(w, http.StatusUnauthorized, "Pair this device", "This device isn't paired.")
		return
	}
	endDevice(w)
	w.WriteHeader(http.StatusNoContent)
	// After the answer: the revoke ends this very request.
	go func() {
		if _, err := ds.Revoke(context.WithoutCancel(r.Context()), "signed out on the device", id); err != nil {
			ds.logger().Warn("remote access: sign a device out", "device", id, "err", err)
		}
	}()
}

// PairInfo is what /pair and /ca show before a device is paired.
type PairInfo struct {
	URL         string   `json:"url"`
	Words       []string `json:"words"`
	Fingerprint string   `json:"fingerprint"`
	Paired      bool     `json:"paired"`
	// Trusted: the name the page was opened by has the owner's own certificate, so the device
	// needs no Studio CA there.
	Trusted bool `json:"trusted"`
}

func (s *Server) servePair(w http.ResponseWriter, r *http.Request, ip string) {
	switch r.URL.Path {
	case "/api/pair/info":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		rpID, _, _ := relyingParty(r)
		s.mu.Lock()
		ca, url, trusted := s.ca, s.urlLocked(), rpID != "" && s.own.covers(rpID, time.Now())
		s.mu.Unlock()
		info := PairInfo{URL: url, Words: []string{}, Trusted: trusted}
		if ca != nil {
			info.Words, info.Fingerprint = ca.Words(), ca.Fingerprint()
		}
		ds := &s.Devices
		ds.mu.Lock()
		if value, ok := singleCookie(r, DeviceCookie); ok {
			_, state := ds.check(r.Context(), value)
			info.Paired = state == cookieOK
			if state == cookieWrong || state == cookieExpired {
				endDevice(w) // not counted: the pairing page asks this before it pairs again
			}
		}
		ds.mu.Unlock()
		writeJSON(w, http.StatusOK, info)
	case "/api/pair/claim":
		var in struct {
			Secret string `json:"secret"`
			Code   string `json:"code"`
			Name   string `json:"name"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		claim, token, err := s.Pairings.Claim(in.Secret, in.Code, in.Name, r.UserAgent(), ip)
		switch {
		case errors.Is(err, ErrWrongCode):
			s.Devices.Note(r.Context(), failedEntry(s.Devices.clock(), ip, "a wrong pairing code"))
			writeProblem(w, http.StatusUnauthorized, "Wrong code", "That code is wrong. Check it on the computer running Studio and try again.")
			return
		case errors.Is(err, ErrNoPairing):
			writeProblem(w, http.StatusGone, "No pairing open", err.Error())
			return
		case errors.Is(err, ErrClaimed):
			writeProblem(w, http.StatusConflict, "In use", err.Error())
			return
		case err != nil:
			writeProblem(w, http.StatusInternalServerError, "Pairing failed", err.Error())
			return
		}
		s.publish()
		writeJSON(w, http.StatusOK, struct {
			Claim     string    `json:"claim"`
			Words     []string  `json:"words"`
			ExpiresAt time.Time `json:"expiresAt"`
		}{token, claim.Words, claim.At.Add(allowWithin)})
	case "/api/pair/status":
		var in struct {
			Claim string `json:"claim"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		state, cookie := s.Pairings.Status(in.Claim)
		if cookie != "" {
			setDeviceCookie(w, cookie, deviceLifetime)
		}
		writeJSON(w, http.StatusOK, struct {
			State string `json:"state"`
		}{state})
	default:
		http.NotFound(w, r)
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return readJSONMax(w, r, v, maxPairBody)
}

// readJSONMax reads a POST's JSON body of at most limit bytes into v.
func readJSONMax(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || json.Unmarshal(body, v) != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// pairLimit counts the requests to /api/pair per address.
func (s *Server) pairLimit() *limiter {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pairs == nil {
		s.pairs = newLimiter(time.Minute, cmp.Or(s.PairRequests, pairRequests), 0)
	}
	return s.pairs
}
