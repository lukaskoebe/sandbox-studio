package policy

import (
	"errors"
	"net"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ErrBadPattern rejects a browser pattern that could not match anything sensible.
var ErrBadPattern = errors.New("invalid browser pattern")

// SplitOrigin takes [scheme://]host[:port] apart; what is missing is empty.
func SplitOrigin(o string) (scheme, host, port string) {
	o = strings.ToLower(strings.TrimSpace(o))
	if i := strings.Index(o, "://"); i >= 0 {
		scheme, o = o[:i], o[i+3:]
	}
	o, _, _ = strings.Cut(o, "/")
	if h, p, err := net.SplitHostPort(o); err == nil {
		return scheme, strings.Trim(h, "[]"), p
	}
	return scheme, strings.Trim(o, "[]"), ""
}

// CheckBrowserPattern validates and normalizes a pattern before it is stored.
func CheckBrowserPattern(p store.BrowserPattern) (store.BrowserPattern, error) {
	p.Action = strings.TrimSpace(strings.ToLower(p.Action))
	p.Origin = strings.TrimSpace(strings.ToLower(p.Origin))
	p.Role = strings.TrimSpace(p.Role)
	p.Label = strings.TrimSpace(p.Label)
	if p.Verdict != store.BrowserAllow && p.Verdict != store.BrowserDeny && p.Verdict != store.BrowserSensitive {
		return p, ErrBadPattern
	}
	if p.Verdict == store.BrowserSensitive {
		p.Action = "*" // a field is sensitive for every action
		if p.Role == "" && p.Label == "" {
			return p, ErrBadPattern
		}
	}
	if p.Action == "" || len(p.Action) > 32 || len(p.Role) > 64 || len(p.Label) > 200 {
		return p, ErrBadPattern
	}
	if p.Origin != "*" {
		s, h, port := SplitOrigin(p.Origin)
		if s != "" && s != "http" && s != "https" {
			return p, ErrBadPattern
		}
		if n, err := strconv.Atoi(port); port != "" && (err != nil || n < 1 || n > 65535) {
			return p, ErrBadPattern
		}
		if rest := strings.TrimPrefix(p.Origin, s+"://"); strings.ContainsAny(rest, "/?#@") {
			return p, ErrBadPattern // an origin, not a URL
		}
		if _, err := ValidPattern(h); err != nil || h == "*" {
			return p, ErrBadPattern
		}
	}
	return p, nil
}
