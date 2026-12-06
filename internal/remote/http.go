package remote

import (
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
	// pairRequests requests a minute from one address may go to /api/pair.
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
		case strings.HasPrefix(path, "/api/auth/"):
			http.NotFound(w, r) // no launch, exchange or quit here
			return
		}

		ds.mu.Lock()
		d, ok := ds.fromCookieLocked(r, ip)
		var done func()
		var cancel context.CancelFunc
		ctx := r.Context()
		if ok {
			ctx, cancel = context.WithCancel(WithDevice(ctx, d.view()))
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
			if isAPIPath(path) {
				writeProblem(w, http.StatusUnauthorized, "Pair this device",
					"This device isn't paired with Studio, or its pairing ended. Open /pair to pair it.")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		defer cancel()
		defer done()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// fromCookieLocked returns the device whose cookie r carries, and records the visit. A cookie
// that names no device, or the wrong secret, counts as a failed check.
func (ds *Devices) fromCookieLocked(r *http.Request, ip string) (*device, bool) {
	value, present := singleCookie(r, DeviceCookie)
	if !present {
		return nil, false
	}
	d, ok := ds.check(r.Context(), value)
	if !ok {
		ds.failedLocked(r.Context(), ip, "a device cookie that isn't valid")
		return nil, false
	}
	ds.seenLocked(r.Context(), d, ip)
	return d, true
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
	Authenticated bool    `json:"authenticated"`
	Remote        bool    `json:"remote"`
	Tier          Tier    `json:"tier"`
	Device        *Device `json:"device,omitempty"`
}

func (s *Server) serveStatus(w http.ResponseWriter, r *http.Request, ip string) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ds := &s.Devices
	ds.mu.Lock()
	d, ok := ds.fromCookieLocked(r, ip)
	var view *Device
	if ok {
		v := d.view()
		view = &v
	}
	ds.mu.Unlock()
	writeJSON(w, http.StatusOK, statusView{Authenticated: ok, Remote: true, Tier: Steer, Device: view})
}

// serveLogout revokes the device that asks: a device's sign-in is its pairing.
func (s *Server) serveLogout(w http.ResponseWriter, r *http.Request, ip string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ds := &s.Devices
	ds.mu.Lock()
	d, ok := ds.fromCookieLocked(r, ip)
	id := ""
	if ok {
		id = d.ID
	}
	ds.mu.Unlock()
	if !ok {
		writeProblem(w, http.StatusUnauthorized, "Pair this device", "This device isn't paired.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: DeviceCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0), Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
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
}

func (s *Server) servePair(w http.ResponseWriter, r *http.Request, ip string) {
	switch r.URL.Path {
	case "/api/pair/info":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.mu.Lock()
		ca, url := s.ca, s.urlLocked()
		s.mu.Unlock()
		info := PairInfo{URL: url, Words: []string{}}
		if ca != nil {
			info.Words, info.Fingerprint = ca.Words(), ca.Fingerprint()
		}
		ds := &s.Devices
		ds.mu.Lock()
		if value, ok := singleCookie(r, DeviceCookie); ok {
			_, info.Paired = ds.check(r.Context(), value)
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
			http.SetCookie(w, &http.Cookie{
				Name: DeviceCookie, Value: cookie, Path: "/", MaxAge: int(deviceLifetime.Seconds()),
				Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
		}
		writeJSON(w, http.StatusOK, struct {
			State string `json:"state"`
		}{state})
	default:
		http.NotFound(w, r)
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPairBody))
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
		s.pairs = newLimiter(time.Minute, pairRequests, 0)
	}
	return s.pairs
}
