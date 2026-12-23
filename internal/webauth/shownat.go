package webauth

import (
	"context"
	"net"
	"net/http"
	"strings"
)

// ShownAtHeader is set on the requests that another Studio passes to this one, which it shows at
// an address of its own (internal/connected): that address, studio-<id>.localhost:<port>. This
// one's previews and DevTools are then reached at that Studio's port, and framed by that address.
// It is no credential: the most it does is put a studio-<id>.localhost name, which only a Studio
// serves, into the answer to whoever sent it.
const ShownAtHeader = "Studio-Shown-At"

// CleanShownAt is the address a ShownAtHeader names, or empty when it isn't one.
func CleanShownAt(v string) string {
	v = strings.ToLower(v)
	_, port, err := net.SplitHostPort(v)
	if _, ok := StudioID(v); !ok || err != nil || port == "" || strings.Trim(port, "0123456789") != "" || len(port) > 5 {
		return ""
	}
	return v
}

// ShownAt is where another Studio shows this one, for a request that came through it.
func ShownAt(r *http.Request) string { return CleanShownAt(r.Header.Get(ShownAtHeader)) }

type shownAtKey struct{}

// WithShownAt keeps the address for the answer to a request whose header goes no further.
func WithShownAt(ctx context.Context, at string) context.Context {
	return context.WithValue(ctx, shownAtKey{}, at)
}

// ShownAtFrom is the address WithShownAt kept.
func ShownAtFrom(ctx context.Context) string {
	at, _ := ctx.Value(shownAtKey{}).(string)
	return at
}

// loopbackPages is, in the scripts of a page that Studio's preview panel frames, the origins
// Studio's own page may have.
const loopbackPages = `s+"[::1]"+q]`

// FramedAt has such a script also talk to the page of a Studio shown at an address of another's.
func FramedAt(script, at string) string {
	if at == "" {
		return script
	}
	return strings.Replace(script, loopbackPages, strings.TrimSuffix(loopbackPages, "]")+`,"http://`+at+`"]`, 1)
}
