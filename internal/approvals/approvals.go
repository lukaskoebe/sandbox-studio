// Package approvals is what every held action shares (docs/design/gates-and-grants.md): how
// long an answer holds, and waiting for the user's answer to an approval. The kinds keep their
// own payloads, and what they do once the answer is there.
package approvals

import (
	"context"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// recheck is how often a wait reads its approval again without being woken. Every decision
// wakes its waits (Waiters.Changed); this only bounds what a path that forgot to costs.
const recheck = time.Second

// Waiters wakes the actions held for an approval when it changes. One is shared by everything
// that holds actions, so whoever settles an approval need not know who waits on it. The zero
// value is ready, and a nil one wakes nobody: its waits read again every second.
type Waiters struct {
	mu    sync.Mutex
	m     map[string][]chan struct{}
	holds map[string]*held // what is held right now, by approval ID
}

// held is what waits on an approval's answer right now: how many actions, how many of them
// without a limit, and when the last of the others gives up.
type held struct {
	count, open int
	until       time.Time
}

// Hold notes an action held for the approval until the time, or for as long as it takes when
// the time is zero. The returned function ends that. Note it before the approval's event goes
// out, so what a page loads for the event says that something waits.
func (w *Waiters) Hold(id string, until time.Time) (release func()) {
	if w == nil {
		return func() {}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.holds == nil {
		w.holds = map[string]*held{}
	}
	h := w.holds[id]
	if h == nil {
		h = &held{}
		w.holds[id] = h
	}
	h.count++
	open := until.IsZero()
	if open {
		h.open++
	} else if until.After(h.until) {
		h.until = until
	}
	return sync.OnceFunc(func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if open {
			h.open--
		}
		if h.count--; h.count == 0 {
			delete(w.holds, id)
		}
	})
}

// HeldUntil says whether an action is held for the approval now, and when the last of them
// gives up: the zero time when one waits for as long as it takes. False means nothing waits on
// the answer, as after a timeout or a restart: it then only helps the next attempt.
func (w *Waiters) HeldUntil(id string) (time.Time, bool) {
	if w == nil {
		return time.Time{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	h := w.holds[id]
	if h == nil {
		return time.Time{}, false
	}
	if h.open > 0 {
		return time.Time{}, true
	}
	return h.until, true
}

// Watch returns a channel closed at the approval's next change, and what ends the watch. Take
// it before reading the approval: a change between the two is then not missed.
func (w *Waiters) Watch(id string) (<-chan struct{}, func()) {
	if w == nil {
		return nil, func() {}
	}
	ch := make(chan struct{})
	w.mu.Lock()
	if w.m == nil {
		w.m = map[string][]chan struct{}{}
	}
	w.m[id] = append(w.m[id], ch)
	w.mu.Unlock()
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		list := w.m[id]
		for i, c := range list {
			if c == ch {
				w.m[id] = append(list[:i:i], list[i+1:]...)
				break
			}
		}
		if len(w.m[id]) == 0 {
			delete(w.m, id)
		}
	}
}

// Changed wakes everything that watches the approval: it was decided, or what became of an
// allowed action was recorded in it.
func (w *Waiters) Changed(id string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	list := w.m[id]
	delete(w.m, id)
	w.mu.Unlock()
	for _, ch := range list {
		close(ch)
	}
}

// Watching reports whether anything watches the approval now.
func (w *Waiters) Watching(id string) bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.m[id]) > 0
}

// Reader reads an approval; *store.Store is one.
type Reader interface {
	Approval(ctx context.Context, envID, id string) (store.Approval, error)
}

// Await waits until done says the approval is settled, for hold at most, and returns the
// approval as it was read last. A nil done waits until the approval is no longer pending. Past
// hold it returns the approval still unsettled and no error: the caller tells the agent that
// the user hasn't answered yet.
func Await(ctx context.Context, r Reader, w *Waiters, envID, id string, hold time.Duration, done func(store.Approval) bool) (store.Approval, error) {
	if done == nil {
		done = func(a store.Approval) bool { return a.Status != store.StatusPending }
	}
	timer := time.NewTimer(hold)
	defer timer.Stop()
	tick := time.NewTicker(recheck)
	defer tick.Stop()
	for {
		changed, stop := w.Watch(id)
		a, err := r.Approval(ctx, envID, id)
		if err != nil || done(a) {
			stop()
			return a, err
		}
		select {
		case <-changed:
		case <-tick.C:
		case <-timer.C:
			stop()
			return a, nil
		case <-ctx.Done():
			stop()
			return a, ctx.Err()
		}
		stop()
	}
}
