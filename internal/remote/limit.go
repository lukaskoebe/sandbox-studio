package remote

import (
	"sync"
	"time"
)

// limiter counts events per key, such as an address, in a sliding window. Past max events in
// the window a key is over the limit, and with block > 0 it stays blocked for block after.
type limiter struct {
	window time.Duration
	max    int
	block  time.Duration

	mu      sync.Mutex
	hits    map[string][]time.Time
	blocked map[string]time.Time // until when
}

func newLimiter(window time.Duration, max int, block time.Duration) *limiter {
	return &limiter{window: window, max: max, block: block, hits: map[string][]time.Time{}, blocked: map[string]time.Time{}}
}

// maxKeys bounds the keys a limiter keeps; past it, the oldest go first.
const maxKeys = 4096

// add counts an event for key at now, and reports whether key is over the limit. An event
// over the limit is refused and not counted: a client that keeps trying is let in again once
// its counted events leave the window, rather than staying shut out as long as it tries.
func (l *limiter) add(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if until, ok := l.blocked[key]; ok && now.Before(until) {
		return true
	}
	hits := l.recentLocked(key, now)
	if len(hits) >= l.max {
		if l.block > 0 {
			l.blocked[key] = now.Add(l.block)
		}
		return true
	}
	l.hits[key] = append(hits, now)
	if len(l.hits) > maxKeys {
		l.pruneLocked(now)
	}
	return false
}

// over reports whether key is blocked, or at the limit, without counting an event.
func (l *limiter) over(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if until, ok := l.blocked[key]; ok {
		if now.Before(until) {
			return true
		}
		delete(l.blocked, key)
	}
	return l.block == 0 && len(l.recentLocked(key, now)) >= l.max
}

func (l *limiter) recentLocked(key string, now time.Time) []time.Time {
	hits := l.hits[key]
	i := 0
	for i < len(hits) && now.Sub(hits[i]) >= l.window {
		i++
	}
	if i == len(hits) {
		delete(l.hits, key)
		return nil
	}
	return hits[i:]
}

func (l *limiter) pruneLocked(now time.Time) {
	for k := range l.hits {
		l.recentLocked(k, now)
	}
	for k, until := range l.blocked {
		if !now.Before(until) {
			delete(l.blocked, k)
		}
	}
	for k := range l.hits {
		if len(l.hits) <= maxKeys {
			break
		}
		delete(l.hits, k)
	}
}
