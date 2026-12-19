package jobs

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fastRetries has jobs start again almost at once.
func fastRetries(t *testing.T) {
	first, most := retryFirst, retryMost
	retryFirst, retryMost = time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { retryFirst, retryMost = first, most })
}

// next is the run of the job name that isn't last, once it runs.
func (f *fixture) next(t *testing.T, name, last string) store.Job {
	t.Helper()
	var j store.Job
	eventually(t, name+" to run again", func() bool {
		j = f.running(t, name)
		return j.ID != "" && j.ID != last
	})
	return j
}

func TestRetryDelay(t *testing.T) {
	var got []string
	for i := range 8 {
		got = append(got, retryDelay(i).String())
	}
	if s := strings.Join(got, " "); s != "1s 2s 4s 8s 16s 32s 1m0s 1m0s" {
		t.Fatal(s)
	}
}

// A job that fails starts again up to its retries, as one job in the list, with a line in its
// chat each time and one message after the last.
func TestRestartOnFailure(t *testing.T) {
	fastRetries(t)
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	two := 2
	info, err := f.start(t, agentproto.JobStartParams{Name: "api", Command: []string{"serve"}, Port: 8080, Restart: "on-failure", Retries: &two})
	if err != nil || info.Restart != "on-failure" || info.Retries != 2 {
		t.Fatalf("started %+v, %v", info, err)
	}
	id := info.ID
	for n := range 3 {
		f.g.exit(id, 1, "boom\n")
		if n == 2 {
			break
		}
		j := f.next(t, "api", id)
		if j.Attempt != n+1 || j.Port != 8080 || j.Restart != store.RestartOnFailure {
			t.Fatalf("start %d: %+v", n+1, j)
		}
		id = j.ID
	}
	eventually(t, "the message", func() bool { return len(f.m.all()) == 1 })
	text := f.m.all()[0].text
	if !strings.Contains(text, "exited with code 1") || !strings.Contains(text, "started it again 2 times in a row and now leaves it off") || !strings.Contains(text, "boom") {
		t.Fatal(text)
	}
	time.Sleep(50 * time.Millisecond)
	if f.running(t, "api").ID != "" || len(f.m.all()) != 1 {
		t.Fatal("it started again after its last retry")
	}
	list, err := f.s.Store.Jobs(context.Background(), f.sb.EnvironmentID, store.JobFilter{}, 10)
	if err != nil || len(list) != 1 || list[0].ID != id {
		t.Fatalf("listed %+v, %v", list, err)
	}
	// Restart counts anew.
	again, err := f.s.Restart(context.Background(), f.job(t, id), store.JobByUser, "")
	if err != nil || again.Attempt != 0 || again.MaxRetries != 2 {
		t.Fatalf("restarted %+v, %v", again, err)
	}
}

// on-failure leaves one that exits with 0 off, always starts it again, and a steady run starts
// the count over.
func TestRestartPolicies(t *testing.T) {
	fastRetries(t)
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	one := 1
	fails, _ := f.start(t, agentproto.JobStartParams{Name: "f", Command: []string{"f"}, Restart: "on-failure", Retries: &one})
	f.g.exit(fails.ID, 0, "")
	eventually(t, "the news", func() bool { return len(f.m.all()) == 1 })
	if text := f.m.all()[0].text; strings.Contains(text, "leaves it off") {
		t.Fatal(text)
	}

	old := steadyRun
	steadyRun = 0
	t.Cleanup(func() { steadyRun = old })
	a, _ := f.start(t, agentproto.JobStartParams{Name: "a", Command: []string{"a"}, Restart: "always", Retries: &one})
	id := a.ID
	for range 3 {
		f.g.exit(id, 0, "")
		j := f.next(t, "a", id)
		if j.Attempt != 1 {
			t.Fatalf("%+v", j)
		}
		id = j.ID
	}
	if f.running(t, "f").ID != "" || len(f.m.all()) != 1 {
		t.Fatal("f started again, or a told its chat")
	}
}

// A stop while it waits ends the restarts; a computer that stops meanwhile has it start with it.
func TestRestartWaits(t *testing.T) {
	first := retryFirst
	retryFirst = 100 * time.Millisecond
	t.Cleanup(func() { retryFirst = first })
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	ctx := context.Background()
	a, _ := f.start(t, agentproto.JobStartParams{Name: "a", Command: []string{"a"}, Restart: "always"})
	f.g.exit(a.ID, 1, "")
	eventually(t, "it to wait", func() bool { return f.job(t, a.ID).Waits == store.JobWaitsRetry })
	if f.job(t, a.ID).RetryAt.IsZero() {
		t.Fatal("no time to start again")
	}
	if j, err := f.s.Stop(ctx, f.job(t, a.ID), store.JobByAgent); err != nil || j.Waiting() {
		t.Fatalf("%+v, %v", j, err)
	}
	b, _ := f.start(t, agentproto.JobStartParams{Name: "b", Command: []string{"b"}, Restart: "always"})
	f.g.exit(b.ID, 1, "")
	eventually(t, "it to wait", func() bool { return f.job(t, b.ID).Waits == store.JobWaitsRetry })
	f.g.drop()
	f.setStopped(true)
	eventually(t, "it to wait for the computer", func() bool { return f.job(t, b.ID).Waits == store.JobWaitsComputer })
	f.g.restart()
	f.setStopped(false)
	f.s.Connected(f.sb.ID)
	if j := f.next(t, "b", b.ID); j.Attempt != 0 && j.Attempt != 1 {
		t.Fatalf("%+v", j)
	}
	if f.running(t, "a").ID != "" {
		t.Fatal("a stopped job started again")
	}
}

func TestRestartParams(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	many := MaxRetries + 1
	for _, p := range []agentproto.JobStartParams{{Restart: "sometimes"}, {Restart: "always", Retries: &many}} {
		p.Command = []string{"x"}
		if _, err := f.start(t, p); err == nil {
			t.Fatalf("%+v started", p)
		}
	}
	// One that exits as its agent starts it didn't start: no restarts, its agent mends it.
	f.g.mu.Lock()
	f.g.exitAtOnce["x"] = 127
	f.g.mu.Unlock()
	info, err := f.start(t, agentproto.JobStartParams{Name: "x", Command: []string{"x"}, Restart: "always"})
	if err != nil || info.State != store.JobExited || f.job(t, info.ID).Waiting() {
		t.Fatalf("%+v, %v", info, err)
	}
}

// Many runs of one job leave few rows.
func TestRestartTrims(t *testing.T) {
	fastRetries(t)
	old := steadyRun
	steadyRun = 0
	t.Cleanup(func() { steadyRun = old })
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	a, _ := f.start(t, agentproto.JobStartParams{Name: "a", Command: []string{"a"}, Restart: "always"})
	id := a.ID
	for range seriesKept + 5 {
		f.g.exit(id, 0, "")
		id = f.next(t, "a", id).ID
	}
	var n int
	eventually(t, fmt.Sprintf("at most %d runs", seriesKept), func() bool {
		if err := f.s.Store.DB().QueryRow("SELECT count(*) FROM jobs").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n <= seriesKept
	})
}
