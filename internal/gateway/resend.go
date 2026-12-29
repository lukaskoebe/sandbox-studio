package gateway

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

const (
	// maxResent is the largest request body kept to send a request again.
	maxResent = 16 << 20
	// resendWithin is how soon a reused connection must fail for its request to go again. One the
	// upstream closed while it was idle fails at once; later, the upstream may be at work on it.
	resendWithin = 5 * time.Second
)

// resend sends a request again, once, on a new connection when the one it went out on had been
// idle and turned out to be closed. An upstream hangs up on idle connections when it likes, and the
// request that crosses its goodbye fails through nobody's fault: after a pause, the next prompt of
// an agent got a 502. Go's transport can't repeat it by itself, as the sandbox's body is a stream
// that is gone once read, and it leaves out POST. Browsers repeat any request here too.
type resend struct{ t *http.Transport }

func (s resend) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil && r.Body != http.NoBody {
		if r.ContentLength <= 0 || r.ContentLength > maxResent {
			return s.t.RoundTrip(r) // of unknown length it may be a stream that answers as it goes
		}
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			return nil, err
		}
		r = r.Clone(r.Context())
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
		r.Body, _ = r.GetBody()
	}
	var reused atomic.Bool
	out := r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
		GotConn: func(c httptrace.GotConnInfo) { reused.Store(c.Reused) },
	}))
	start := time.Now()
	resp, err := s.t.RoundTrip(out)
	if err == nil || !reused.Load() || r.Context().Err() != nil || time.Since(start) > resendWithin {
		return resp, err
	}
	// The others may have gone the same way.
	s.t.CloseIdleConnections()
	if r.GetBody != nil {
		if r.Body, err = r.GetBody(); err != nil {
			return nil, err
		}
	}
	return s.t.RoundTrip(r)
}
