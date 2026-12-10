package approvals

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeReader is one approval that a test changes.
type fakeReader struct {
	mu sync.Mutex
	a  store.Approval
	n  int
}

func (f *fakeReader) Approval(context.Context, string, string) (store.Approval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	return f.a, nil
}

func (f *fakeReader) set(status string, payload string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.a.Status, f.a.Payload = status, []byte(payload)
}

func (f *fakeReader) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

func TestAwaitReturnsAtTheDecision(t *testing.T) {
	r := &fakeReader{a: store.Approval{ID: "a1", Status: store.StatusPending}}
	w := &Waiters{}
	got := make(chan store.Approval, 1)
	go func() {
		a, err := Await(context.Background(), r, w, "env", "a1", time.Minute, nil)
		if err != nil {
			t.Error(err)
		}
		got <- a
	}()
	waitFor(t, func() bool { return w.Watching("a1") })
	r.set(store.StatusApproved, "")
	w.Changed("a1")
	select {
	case a := <-got:
		if a.Status != store.StatusApproved {
			t.Fatalf("status %q", a.Status)
		}
	case <-time.After(recheck / 2):
		t.Fatal("the wait wasn't woken by the change")
	}
	if w.Watching("a1") {
		t.Fatal("the wait left its watch behind")
	}
}

func TestAwaitGivesUpAfterTheHoldAndStaysPending(t *testing.T) {
	r := &fakeReader{a: store.Approval{ID: "a1", Status: store.StatusPending}}
	w := &Waiters{}
	a, err := Await(context.Background(), r, w, "env", "a1", 20*time.Millisecond, nil)
	if err != nil || a.Status != store.StatusPending {
		t.Fatalf("got %q, %v", a.Status, err)
	}
	if w.Watching("a1") {
		t.Fatal("the wait left its watch behind")
	}
}

func TestAwaitWaitsForWhatBecameOfAnAllowedAction(t *testing.T) {
	r := &fakeReader{a: store.Approval{ID: "a1", Status: store.StatusPending}}
	w := &Waiters{}
	ran := func(a store.Approval) bool { return string(a.Payload) == "done" }
	got := make(chan store.Approval, 1)
	go func() {
		a, _ := Await(context.Background(), r, w, "env", "a1", time.Minute, ran)
		got <- a
	}()
	waitFor(t, func() bool { return w.Watching("a1") })
	r.set(store.StatusApproved, "running")
	w.Changed("a1")
	waitFor(t, func() bool { return r.reads() >= 2 && w.Watching("a1") })
	select {
	case <-got:
		t.Fatal("the wait ended at the decision, before the action ran")
	default:
	}
	r.set(store.StatusApproved, "done")
	w.Changed("a1")
	select {
	case a := <-got:
		if string(a.Payload) != "done" {
			t.Fatalf("payload %q", a.Payload)
		}
	case <-time.After(recheck / 2):
		t.Fatal("the wait wasn't woken when the action ended")
	}
}

func TestAwaitSeesADecisionMadeBeforeItWatched(t *testing.T) {
	r := &fakeReader{a: store.Approval{ID: "a1", Status: store.StatusDenied}}
	a, err := Await(context.Background(), r, &Waiters{}, "env", "a1", time.Minute, nil)
	if err != nil || a.Status != store.StatusDenied {
		t.Fatalf("got %q, %v", a.Status, err)
	}
}

func TestAwaitWithoutWaitersReadsAgain(t *testing.T) {
	r := &fakeReader{a: store.Approval{ID: "a1", Status: store.StatusPending}}
	go func() {
		time.Sleep(50 * time.Millisecond)
		r.set(store.StatusApproved, "")
	}()
	a, err := Await(context.Background(), r, nil, "env", "a1", 5*recheck, nil)
	if err != nil || a.Status != store.StatusApproved {
		t.Fatalf("got %q, %v", a.Status, err)
	}
}

func TestAwaitEndsWithItsContext(t *testing.T) {
	r := &fakeReader{a: store.Approval{ID: "a1", Status: store.StatusPending}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Await(ctx, r, &Waiters{}, "env", "a1", time.Minute, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

func TestChangedWakesEveryWatchOfTheApprovalOnly(t *testing.T) {
	w := &Waiters{}
	a1, stop1 := w.Watch("a")
	a2, stop2 := w.Watch("a")
	b, stopB := w.Watch("b")
	defer stop1()
	defer stop2()
	defer stopB()
	w.Changed("a")
	for _, ch := range []<-chan struct{}{a1, a2} {
		select {
		case <-ch:
		default:
			t.Fatal("a watch of the approval wasn't woken")
		}
	}
	select {
	case <-b:
		t.Fatal("a watch of another approval was woken")
	default:
	}
}

func TestParseLifetime(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]Lifetime{
		"":         {},
		"once":     {Kind: Once},
		" Always ": {Kind: Always},
		"session":  {Kind: Session},
		"1h":       {For: time.Hour},
		"90m":      {For: 90 * time.Minute},
		"720h":     {For: MaxFor},
	} {
		got, err := ParseLifetime(in)
		if err != nil || got != want {
			t.Errorf("ParseLifetime(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"forever", "30s", "721h", "-1h", "1 hour"} {
		if _, err := ParseLifetime(in); !errors.Is(err, ErrLifetime) {
			t.Errorf("ParseLifetime(%q): err %v", in, err)
		}
	}
	if e := (Lifetime{For: time.Hour}).Expiry(now); e == nil || !e.Equal(now.Add(time.Hour)) {
		t.Errorf("expiry of an hour: %v", e)
	}
	if e := (Lifetime{Kind: Always}).Expiry(now); e != nil {
		t.Errorf("always expires at %v", e)
	}
	if s := (Lifetime{For: time.Hour}).String(); s != "1h0m0s" {
		t.Errorf("string %q", s)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out waiting")
}

// What is held for an approval is noted in one place: how many actions, until when the last of
// them waits, and whether one waits for as long as it takes.
func TestHold(t *testing.T) {
	var w Waiters
	if _, ok := w.HeldUntil("a"); ok {
		t.Fatal("held before anything holds it")
	}
	soon, later := time.Now().Add(time.Minute), time.Now().Add(time.Hour)
	first := w.Hold("a", later)
	second := w.Hold("a", soon)
	if until, ok := w.HeldUntil("a"); !ok || !until.Equal(later) {
		t.Fatalf("two holds: %v %v, want the later end", until, ok)
	}
	if _, ok := w.HeldUntil("b"); ok {
		t.Fatal("another approval is held")
	}
	first()
	first() // ending a hold twice ends it once
	if _, ok := w.HeldUntil("a"); !ok {
		t.Fatal("not held while one action still waits")
	}
	// One that waits without a limit: held, with no end to name.
	open := w.Hold("a", time.Time{})
	if until, ok := w.HeldUntil("a"); !ok || !until.IsZero() {
		t.Fatalf("an open hold: %v %v", until, ok)
	}
	open()
	if until, ok := w.HeldUntil("a"); !ok || until.IsZero() {
		t.Fatalf("after the open hold ended: %v %v", until, ok)
	}
	second()
	if _, ok := w.HeldUntil("a"); ok {
		t.Fatal("held after every hold ended")
	}
	// A nil Waiters notes nothing and says so.
	var none *Waiters
	none.Hold("a", later)()
	if _, ok := none.HeldUntil("a"); ok {
		t.Fatal("a nil Waiters holds something")
	}
}
