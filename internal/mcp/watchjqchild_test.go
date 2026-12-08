package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// jqScript has conditions run by a shell script, as a binary that behaves otherwise than
// Studio's would. The returned func, and the test's end, go back to Studio's.
func jqScript(t *testing.T, body string) func() {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the child stands in as a shell script")
	}
	old := jqExe.Load()
	path := filepath.Join(t.TempDir(), "studio")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	UseJQChild(path)
	back := func() {
		if old != nil {
			UseJQChild(*old)
		}
	}
	t.Cleanup(back)
	return back
}

// readyLine is what a child of this version says once it read its input.
var readyLine = fmt.Sprintf("echo '%s%d'", jqReadyPrefix, jqProtocol)

// TestJQChildLarge: conditions on an answer as large as a tool's may be run well within the
// child's limits.
func TestJQChildLarge(t *testing.T) {
	items := make([]map[string]any, 0, 2500)
	for i := range 2500 {
		items = append(items, map[string]any{"id": fmt.Sprintf("item-%05d", i), "n": i, "text": strings.Repeat("y", 40)})
	}
	b, _ := json.Marshal(map[string]any{"items": items})
	if len(b) > MaxResult {
		t.Fatalf("the answer is %d bytes, more than a tool's may be", len(b))
	}
	res := textResult(string(b))
	for _, c := range []struct{ sel, until string }{
		{`[.items[] | select(.n % 7 == 0) | .id]`, `length > 300`},
		{`[.items[] | tostring] | join(",") | length`, `. > 100000`},
		{`.items | sort_by(.text, .id) | group_by(.n % 10) | map(length)`, `length == 10`},
		{`[paths] | length`, `. > 1000`},
	} {
		r, err := judgeAnswer(t.Context(), c.sel, c.until, res)
		if err != nil || !r.Fired {
			t.Fatalf("%s: %+v, %v", c.sel, r, err)
		}
	}
}

// TestJQChildProtocol: the child says it's ready, with its version, once it read its input,
// and its second starts then; Studio tells a binary that can't run conditions from one that
// was replaced on disk and from one that is slow to start, and what the agent reads names no
// path.
func TestJQChildProtocol(t *testing.T) {
	req := jqRequest{Until: "true", Input: json.RawMessage("1")}
	fault := func(t *testing.T, err error, msg, detail string) {
		t.Helper()
		var f *jqFault
		if !errors.As(err, &f) || f.Error() != msg || !strings.Contains(f.detail, detail) {
			t.Fatalf("got %v (%+v), want %q with %q", err, f, msg, detail)
		}
		if strings.Contains(err.Error(), "/") {
			t.Fatalf("the agent reads a path: %v", err)
		}
	}
	t.Run("ready", func(t *testing.T) {
		if r, err := evalJQ(t.Context(), req); err != nil || !r.Fired {
			t.Fatalf("%+v, %v", r, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		old := jqExe.Load()
		defer UseJQChild(*old)
		UseJQChild(filepath.Join(t.TempDir(), "gone"))
		_, err := evalJQ(t.Context(), req)
		fault(t, err, jqCantCheck, "gone")
	})
	t.Run("not a Studio that runs conditions", func(t *testing.T) {
		jqScript(t, `echo 'flag provided but not defined: -mcp' >&2; exit 2`)
		_, err := evalJQ(t.Context(), req)
		fault(t, err, jqCantCheck, "flag provided but not defined")
	})
	t.Run("another version", func(t *testing.T) {
		jqScript(t, `cat >/dev/null; echo '`+jqReadyPrefix+`99'; echo '{"fired":true}'`)
		_, err := evalJQ(t.Context(), req)
		fault(t, err, jqUpdated, "99")
	})
	t.Run("slow to start", func(t *testing.T) {
		jqScript(t, `sleep 5`)
		old := jqSpawn
		jqSpawn = 200 * time.Millisecond
		defer func() { jqSpawn = old }()
		start := time.Now()
		if _, err := evalJQ(t.Context(), req); !errors.Is(err, errJQNotReady) {
			t.Fatalf("got %v", err)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("it took %s", took)
		}
	})
	t.Run("its second starts once it is ready", func(t *testing.T) {
		jqScript(t, `sleep 1.5; cat >/dev/null; `+readyLine+`; echo '{"key":"k","shown":"1","fired":true}'`)
		if r, err := evalJQ(t.Context(), req); err != nil || !r.Fired {
			t.Fatalf("%+v, %v", r, err)
		}
	})
	t.Run("its cause, past the log lines of Studio's packages", func(t *testing.T) {
		jqScript(t, `cat >/dev/null; `+readyLine+`; echo '{"level":"warn","msg":"no home directory"}' >&2; `+
			`echo 'panic: boom' >&2; echo 'goroutine 1 [running]:' >&2; exit 2`)
		if _, err := evalJQ(t.Context(), req); err == nil || err.Error() != "its process failed: panic: boom" {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("ran out of time", func(t *testing.T) {
		jqScript(t, `cat >/dev/null; `+readyLine+`; sleep 5`)
		start := time.Now()
		if _, err := evalJQ(t.Context(), req); !errors.Is(err, errJQTime) {
			t.Fatalf("got %v", err)
		}
		if took := time.Since(start); took > jqTimeout+jqKillGrace+time.Second {
			t.Fatalf("it took %s", took)
		}
	})
}

// TestWatchJQProbe: Studio tries the child once; a watch with --select or --until is refused
// when it can't run, naming no path, and one without them still starts. A binary replaced on
// disk fails the rounds of the watches that run, and new ones are refused.
func TestWatchJQProbe(t *testing.T) {
	w := newWatchFixture(t)
	old := jqExe.Load()
	gone := filepath.Join(t.TempDir(), "gone")
	UseJQChild(gone)
	_, err := w.start(w.sb, "chat-1", `{"server":"fake","tool":"echo","until":".state == \"done\""}`)
	if err == nil || !strings.Contains(err.Error(), jqCantCheck) || strings.Contains(err.Error(), gone) {
		t.Fatalf("with the binary gone: %v", err)
	}
	w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
	UseJQChild(*old)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","until":".state == \"done\"","everySeconds":30}`)
	jqScript(t, `cat >/dev/null; echo '`+jqReadyPrefix+`99'`)
	w.run()
	if got := w.watch(started.ID); got.Errors != 1 || got.LastError != jqUpdated {
		t.Fatalf("a round after the binary was replaced: %+v", got)
	}
	_, err = w.start(w.sb, "chat-1", `{"server":"fake","tool":"echo","select":".state"}`)
	if err == nil || !strings.Contains(err.Error(), jqUpdated) || !strings.Contains(err.Error(), "restart Studio") {
		t.Fatalf("a new watch after it: %v", err)
	}
}

// TestWatchSlowChild: a round whose condition's process didn't start in time doesn't count as
// an error; the next tries again.
func TestWatchSlowChild(t *testing.T) {
	w := newWatchFixture(t)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","until":".state == \"done\"","everySeconds":30}`)
	back := jqScript(t, `sleep 5`)
	old := jqSpawn
	jqSpawn = 100 * time.Millisecond
	defer func() { jqSpawn = old }()
	w.run()
	got := w.watch(started.ID)
	if got.State != store.WatchActive || got.Calls != 1 || got.Errors != 0 || got.LastError != "" || !got.NextAt.After(w.clock.now()) {
		t.Fatalf("a round whose child didn't start: %+v", got)
	}
	back()
	jqSpawn = old // the next round's child gets the usual time, which a busy host may need
	w.set("state", "done")
	w.clock.add(30 * time.Second)
	w.run()
	if got := w.watch(started.ID); got.State != store.WatchFired || got.Calls != 2 {
		t.Fatalf("the next round: %+v", got)
	}
}

// TestWatchWaitsForChats: Studio starts its jobs before it can write into chats; until then the
// watches wait, so the news of one that fired before a restart goes to its chat, not Home.
func TestWatchWaitsForChats(t *testing.T) {
	w := newWatchFixture(t)
	a := w.mustStart("chat-1", `{"server":"fake","tool":"echo"}`)
	if _, err := w.st.EndMCPWatch(w.ctx, a.ID, store.WatchEnd{State: store.WatchFired, Result: "x"}, store.WatchRun{Calls: 2}, w.clock.now()); err != nil {
		t.Fatal(err)
	}
	s := &Service{Store: w.st, Vault: w.vault, HTTPClient: w.up.srv.Client(), clock: w.clock.now, limitsOf: w.svc.limitsOf}
	t.Cleanup(s.Close)
	s.watches.newsGrace = time.Millisecond
	if err := s.runWatches(w.ctx); err != nil {
		t.Fatal(err)
	}
	s.watches.wg.Wait()
	if home, _ := w.st.ApprovalsByKind(w.ctx, KindWatched, store.StatusPending, 10); len(home) != 0 || w.watch(a.ID).Delivered != "" {
		t.Fatalf("before chats: %d on Home, delivered %q", len(home), w.watch(a.ID).Delivered)
	}
	m := &fakeMessenger{}
	s.SetMessenger(m)
	if err := s.runWatches(w.ctx); err != nil {
		t.Fatal(err)
	}
	s.watches.wg.Wait()
	if len(m.all()) != 1 || w.watch(a.ID).Delivered != store.WatchToChat {
		t.Fatalf("after: %d message(s), delivered %q", len(m.all()), w.watch(a.ID).Delivered)
	}
}

// TestWatchTwoWaits: two commands wait for one watch; the first leaving doesn't leave the
// second waiting past the watch's end.
func TestWatchTwoWaits(t *testing.T) {
	w := newWatchFixture(t)
	started := w.mustStart("chat-1", `{"server":"fake","tool":"echo","until":".state == \"done\"","everySeconds":30}`)
	w.run()
	type answer struct {
		v   ScriptWatch
		err error
	}
	wait := func(ctx context.Context, ch chan<- answer) {
		out, err := w.svc.scriptWatchStatus(ctx, w.sb, json.RawMessage(`{"watch":"`+started.ID+`","wait":true}`))
		v, _ := out.(ScriptWatch)
		ch <- answer{v, err}
	}
	first, second := make(chan answer, 1), make(chan answer, 1)
	ctx, cancel := context.WithCancel(w.ctx)
	go wait(ctx, first)
	go wait(w.ctx, second)
	for deadline := time.Now().Add(5 * time.Second); ; {
		w.svc.watches.mu.Lock()
		n := w.svc.watches.waiters[started.ID]
		w.svc.watches.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d command(s) wait", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-first
	w.set("state", "done")
	w.clock.add(30 * time.Second)
	w.run()
	select {
	case a := <-second:
		if a.err != nil || a.v.State != store.WatchFired || a.v.Delivered != store.WatchToWait {
			t.Fatalf("the second command got %+v, %v", a.v, a.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the second command still waits after the watch ended")
	}
}

// TestWatchSeenKeepsNews: Seen on Home's card of news keeps the news that came in after the
// user's page read the card.
func TestWatchSeenKeepsNews(t *testing.T) {
	w := newWatchFixture(t)
	w.mustStart("", `{"server":"fake","tool":"echo","until":"true","note":"one"}`)
	w.run()
	card := w.pending(KindWatched) // as the page read it
	w.mustStart("", `{"server":"fake","tool":"echo","until":"true","note":"two"}`)
	w.run()
	w.decide(KindWatched, card, Decision{Action: Dismiss})
	got := mustApproval(w.fixture, card.ID)
	p, err := ReadWatch(got)
	if err != nil || got.Status != store.StatusDismissed || len(p.Earlier) != 1 || p.Note != "two" || p.Earlier[0].Note != "one" {
		t.Fatalf("after Seen: %s %+v %v", got.Status, p, err)
	}
}
