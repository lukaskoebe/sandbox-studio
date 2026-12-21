// Package fallback tells when an AI provider is at a limit or down for a sandbox's agent, so its
// chat can go on with the teammate's other model (docs/teammates.md#fallback). It goes by what
// the provider answered, which the gateway sees as it swaps in the key, and else by the error the
// agent ended its turn with.
package fallback

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// Some agents try again for as long as it takes: after StalledAfter with nothing but at least
	// stalledTries failures, the provider is taken for down.
	StalledAfter = 2 * time.Minute
	stalledTries = 4
	// recent is how old a provider's last answer may be to explain a failed turn.
	recent = 5 * time.Minute

	// How long the fallback is used: what the provider said, within these, or a guess.
	limitFor  = 30 * time.Minute
	OutageFor = 10 * time.Minute
	most      = 7 * 24 * time.Hour
)

// Failure is why a provider doesn't serve.
type Failure struct {
	Limit bool          // a rate or usage limit, else an outage
	For   time.Duration // how long to leave the provider alone
}

// What says it after the provider's name: "reached its limit".
func (f Failure) What() string {
	if f.Limit {
		return "reached its limit"
	}
	return "isn't answering"
}

// Watch keeps what providers last answered each sandbox's agents.
type Watch struct {
	Now func() time.Time // time.Now when nil
	// Stalled is told, on a goroutine of its own, when a provider has only failed a sandbox's
	// requests for a while, and again each while after.
	Stalled func(envID, sandboxID, host string, f Failure)

	mu sync.Mutex
	m  map[[2]string]*streak // by sandbox and host
}

type streak struct {
	since, last, told time.Time
	n                 int
	limit             bool
	until             time.Time // when the provider says to come back
}

func (w *Watch) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// modelCall reports whether a path is a call of a model. The agents call their vendors' hosts
// for other things too, such as telemetry.
func modelCall(path string) bool {
	return strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/responses") || strings.HasSuffix(path, "/chat/completions")
}

// Answered is the gateway's hook: host answered a sandbox's request with status, 0 when it
// couldn't be reached.
func (w *Watch) Answered(envID, sandboxID, host, path string, status int, h http.Header) {
	if !modelCall(path) {
		return
	}
	key := [2]string{sandboxID, host}
	now := w.now()
	w.mu.Lock()
	defer w.mu.Unlock()
	limit := status == http.StatusTooManyRequests
	if !limit && status != 0 && (status < 500 || status == http.StatusNotImplemented) {
		delete(w.m, key)
		return
	}
	if w.m == nil {
		w.m = map[[2]string]*streak{}
	}
	s := w.m[key]
	if s == nil || now.Sub(s.last) > recent {
		s = &streak{since: now}
		w.m[key] = s
	}
	s.n++
	s.last, s.limit, s.until = now, limit, comeBack(h, now, limit)
	if s.n >= stalledTries && now.Sub(s.since) >= StalledAfter && now.Sub(s.told) >= StalledAfter && w.Stalled != nil {
		s.told = now
		go w.Stalled(envID, sandboxID, host, s.failure(now))
	}
}

func (s *streak) failure(now time.Time) Failure {
	f := Failure{Limit: s.limit, For: OutageFor}
	if s.limit {
		f.For = limitFor
	}
	if d := s.until.Sub(now); d > 0 {
		f.For = min(max(d, OutageFor), most)
	}
	return f
}

// comeBack reads when a provider says to try again; zero when it doesn't. A subscription names the
// end of its usage window in every answer: only at a limit is that when it comes back.
func comeBack(h http.Header, now time.Time, limit bool) time.Time {
	if n, err := strconv.ParseInt(h.Get("anthropic-ratelimit-unified-reset"), 10, 64); limit && err == nil && n > 0 {
		return time.Unix(n, 0)
	}
	v := h.Get("Retry-After")
	if n, err := strconv.Atoi(v); err == nil && n > 0 && time.Duration(n) < most/time.Second {
		return now.Add(time.Duration(n) * time.Second)
	}
	if t, err := http.ParseTime(v); err == nil {
		return t
	}
	return time.Time{}
}

var (
	limitWords  = regexp.MustCompile(`(?i)\b429\b|rate.?limit|usage.?limit|hit your ([\w-]+ )*limit|too many requests`)
	outageWords = regexp.MustCompile(`(?i)\b(500|502|503|504|529)\b|overloaded|service unavailable|bad gateway|internal server error|connection refused`)
)

// Why tells whether a turn that ended with the agent's error text failed because host doesn't
// serve sandboxID: its last answer was a failure, or the error says so.
func (w *Watch) Why(sandboxID, host, text string) (Failure, bool) {
	now := w.now()
	w.mu.Lock()
	s := w.m[[2]string{sandboxID, host}]
	if s != nil && now.Sub(s.last) <= recent {
		f, said := s.failure(now), !s.until.IsZero()
		w.mu.Unlock()
		if d, ok := resetIn(text, now); ok && f.Limit && !said {
			f.For = min(max(d, OutageFor), most)
		}
		return f, true
	}
	w.mu.Unlock()
	switch {
	case strings.Contains(text, "Sandbox Studio"):
		return Failure{}, false // Studio's own refusal, such as a connection the user denied
	case limitWords.MatchString(text):
		f := Failure{Limit: true, For: limitFor}
		if d, ok := resetIn(text, now); ok {
			f.For = min(max(d, OutageFor), most)
		}
		return f, true
	case outageWords.MatchString(text):
		return Failure{For: OutageFor}, true
	}
	return Failure{}, false
}
