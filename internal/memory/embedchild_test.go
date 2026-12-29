package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeEmbedChild stands in for RunEmbedChild in the test binary (TestMain), as mode says:
//
//   - fake-ok embeds each text as (its length, 1, 0)
//   - fake-crash-once crashes on its first request unless crashed is next to the model, which
//     it writes first: the next child works
//   - fake-crash-always crashes on each request
//   - fake-crash-on-poison crashes on each text with "poison" in it
//   - fake-hang never answers a request
//   - fake-killed ends by SIGKILL on each request, as the out-of-memory killer ends a process
//   - fake-slow-answer answers each request after 300 ms
//   - fake-version says hello in another protocol's version
//   - fake-slow says nothing for a minute
//   - fake-unavailable can't load its library
//   - fake-env answers with the names of its environment's variables, as its error
func fakeEmbedChild(in io.Reader, out io.Writer, mode, modelPath string) int {
	say := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = out.Write(append(b, '\n'))
	}
	switch mode {
	case "fake-slow":
		time.Sleep(time.Minute)
		return 0
	case "fake-version":
		fmt.Fprintf(out, "%s99\n", embedHelloPrefix)
		_, _ = io.Copy(io.Discard, in)
		return 0
	}
	fmt.Fprintf(out, "%s%d\n", embedHelloPrefix, embedProtocol)
	if mode == "fake-unavailable" {
		say(embedLoaded{Error: "load llama.cpp: no such library", Fix: "Install it.", Unavailable: true})
		return 1
	}
	say(embedLoaded{Dims: 3})
	dec := json.NewDecoder(in)
	for {
		var req embedRequest
		if err := dec.Decode(&req); err != nil {
			return 0
		}
		marker := filepath.Join(filepath.Dir(modelPath), "crashed")
		switch mode {
		case "fake-crash-once":
			if _, err := os.Stat(marker); err != nil {
				_ = os.WriteFile(marker, nil, 0o600)
				fmt.Fprintln(os.Stderr, "ggml: a fault in the stand-in")
				return 3
			}
		case "fake-crash-always":
			fmt.Fprintln(os.Stderr, "ggml: a fault in the stand-in")
			return 3
		case "fake-crash-on-poison":
			if strings.Contains(req.Text, "poison") {
				fmt.Fprintln(os.Stderr, "ggml: a fault in the stand-in")
				return 3
			}
		case "fake-hang":
			time.Sleep(time.Minute)
		case "fake-killed":
			self, _ := os.FindProcess(os.Getpid())
			_ = self.Kill()
			time.Sleep(time.Minute)
		case "fake-slow-answer":
			time.Sleep(300 * time.Millisecond)
		case "fake-env":
			var names []string
			for _, kv := range os.Environ() {
				names = append(names, strings.SplitN(kv, "=", 2)[0])
			}
			say(embedReply{ID: req.ID, Error: strings.Join(names, ",")})
			continue
		}
		say(embedReply{ID: req.ID, Vector: []float32{float32(len(req.Text)), 1, 0}})
	}
}

// fakeLlama is a Llama whose child is fakeEmbedChild in mode, with times short for a test.
// Its log goes to the returned buffer.
func fakeLlama(t *testing.T, mode string) (*Llama, *syncBuffer) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "m.gguf"), []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "m.gguf.sha256"), []byte("00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	short := func(v *time.Duration, d time.Duration) {
		old := *v
		*v = d
		t.Cleanup(func() { *v = old })
	}
	short(&embedSpawn, 10*time.Second)
	short(&restartBackoff, 10*time.Millisecond)
	short(&maxBackoff, 50*time.Millisecond)
	logs := &syncBuffer{}
	l := &Llama{
		Assets: Assets{Dir: dir, LibDir: mode, Model: Asset{URL: "https://example.invalid/m.gguf", SHA256: "00"}},
		Log:    slog.New(slog.NewTextHandler(logs, nil)),
	}
	t.Cleanup(l.Close)
	return l, logs
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestEmbedChild: Prepare starts the child, and embeddings go to it; Close ends it.
func TestEmbedChild(t *testing.T) {
	l, _ := fakeLlama(t, "fake-ok")
	if _, err := l.EmbedDocument(t.Context(), "t", "x"); err == nil {
		t.Fatal("embedded before Prepare")
	}
	if err := l.Prepare(t.Context()); err != nil || !l.Ready() {
		t.Fatalf("prepare: %v, ready %v", err, l.Ready())
	}
	for _, text := range []string{"one", "three"} {
		v, err := l.EmbedQuery(t.Context(), text)
		if err != nil || len(v) != 3 || v[0] != float32(len(text)) {
			t.Fatalf("%q: %v, %v", text, v, err)
		}
	}
	c := l.child
	l.Close()
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the child still runs after Close")
	}
	if l.Ready() {
		t.Fatal("ready after Close")
	}
}

// TestEmbedChildCrash: a child that crashes mid-request fails that embedding, with its exit
// status and stderr in Studio's log, and the next embedding starts a new child.
func TestEmbedChildCrash(t *testing.T) {
	l, logs := fakeLlama(t, "fake-crash-once")
	restartBackoff = 300 * time.Millisecond // fakeLlama puts it back
	maxBackoff = time.Second
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err := l.EmbedDocument(t.Context(), "t", "abc")
	if err == nil || !strings.Contains(err.Error(), "failed while embedding") || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("got %v", err)
	}
	if errors.As(err, new(Unavailable)) || !l.Ready() || l.Failure() != nil {
		t.Fatalf("one crash made it unavailable: %v", err)
	}
	if s := logs.String(); !strings.Contains(s, "a fault in the stand-in") || !strings.Contains(s, "exit status 3") {
		t.Fatalf("the log has no stderr or status: %s", s)
	}
	// Within the backoff it doesn't start one.
	if _, err := l.EmbedDocument(t.Context(), "t", "abc"); err == nil || !strings.Contains(err.Error(), "starts again in") {
		t.Fatalf("within the backoff: %v", err)
	}
	time.Sleep(400 * time.Millisecond)
	v, err := l.EmbedDocument(t.Context(), "t", "abcd")
	if err != nil || v[0] != 4 {
		t.Fatalf("after the restart: %v, %v", v, err)
	}
}

// TestEmbedChildCrashLoop: after crashLimit crashes, it is Unavailable until Studio restarts
// and starts no more children.
func TestEmbedChildCrashLoop(t *testing.T) {
	l, _ := fakeLlama(t, "fake-crash-always")
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	var err error
	for i := range crashLimit {
		time.Sleep(60 * time.Millisecond)                                  // past the backoff
		_, err = l.EmbedDocument(t.Context(), "t", fmt.Sprint("text ", i)) // a crash on each, not one text's fault
		if err == nil {
			t.Fatal("embedded")
		}
	}
	var u Unavailable
	if !errors.As(err, &u) || !strings.Contains(err.Error(), fmt.Sprintf("failed %d times", crashLimit)) {
		t.Fatalf("after %d crashes: %v", crashLimit, err)
	}
	if l.Ready() || l.Failure() == nil {
		t.Fatalf("ready %v, failure %v", l.Ready(), l.Failure())
	}
	if l.child != nil {
		t.Fatal("a child runs")
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := l.EmbedDocument(t.Context(), "t", "abc"); !errors.As(err, &u) {
		t.Fatalf("after: %v", err)
	}
	if err := l.Prepare(t.Context()); !errors.As(err, &u) {
		t.Fatalf("Prepare after: %v", err)
	}
}

// TestEmbedChildHang: a child that doesn't answer within embedTimeout is ended, and the
// embedding fails.
func TestEmbedChildHang(t *testing.T) {
	l, _ := fakeLlama(t, "fake-hang")
	old := embedTimeout
	embedTimeout = 300 * time.Millisecond
	defer func() { embedTimeout = old }()
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	c := l.child
	start := time.Now()
	_, err := l.EmbedDocument(t.Context(), "t", "abc")
	if err == nil || !strings.Contains(err.Error(), "no answer within") || !strings.Contains(err.Error(), "ended by Studio") {
		t.Fatalf("got %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("it took %s", took)
	}
	select {
	case <-c.done:
	default:
		t.Fatal("the hung child still runs")
	}
}

// TestEmbedChildCanceled: a caller that gives up leaves the child to finish; the next call
// skips that answer and gets its own.
func TestEmbedChildCanceled(t *testing.T) {
	l, _ := fakeLlama(t, "fake-slow-answer")
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := l.EmbedQuery(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	v, err := l.EmbedQuery(t.Context(), "abcde")
	if err != nil || v[0] != 5 {
		t.Fatalf("got %v, %v", v, err)
	}
}

// TestEmbedChildProtocol: a child of another protocol's version is a binary replaced on disk:
// Unavailable until Studio restarts. One that can't load its library is too, with its fix. One
// slow to start fails the attempt without counting as a crash.
func TestEmbedChildProtocol(t *testing.T) {
	t.Run("another version", func(t *testing.T) {
		l, _ := fakeLlama(t, "fake-version")
		err := l.Prepare(t.Context())
		var u Unavailable
		if !errors.As(err, &u) || !strings.Contains(err.Error(), "Restart Studio") || l.Failure() == nil || l.Ready() {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("library doesn't load", func(t *testing.T) {
		l, _ := fakeLlama(t, "fake-unavailable")
		err := l.Prepare(t.Context())
		var u Unavailable
		if !errors.As(err, &u) || u.Fix != "Install it." || !strings.Contains(u.Err.Error(), "no such library") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("slow to start", func(t *testing.T) {
		l, _ := fakeLlama(t, "fake-slow")
		embedSpawn = 300 * time.Millisecond // fakeLlama puts it back
		start := time.Now()
		if err := l.Prepare(t.Context()); !errors.Is(err, errEmbedNotReady) {
			t.Fatalf("got %v", err)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Fatalf("it took %s", took)
		}
		if l.Failure() != nil || len(l.crashes) != 0 || l.Ready() {
			t.Fatalf("failure %v, crashes %d", l.Failure(), len(l.crashes))
		}
	})
	t.Run("not Studio", func(t *testing.T) {
		l, _ := fakeLlama(t, "fake-ok")
		l.Exe = filepath.Join(t.TempDir(), "gone")
		if err := l.Prepare(t.Context()); err == nil || errors.As(err, new(Unavailable)) {
			t.Fatalf("got %v", err)
		}
	})
}

// TestEmbedChildEnv: the child gets none of Studio's environment but what finds libraries.
func TestEmbedChildEnv(t *testing.T) {
	t.Setenv("STUDIO_EMBED_TEST_SECRET", "x")
	l, _ := fakeLlama(t, "fake-env")
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err := l.EmbedQuery(t.Context(), "q")
	if err == nil || strings.Contains(err.Error(), "STUDIO_EMBED_TEST_SECRET") {
		t.Fatalf("the child's environment: %v", err)
	}
}

// TestEmbedChildWorkerRetries: an embedding lost to a crash isn't lost: the chunk stays
// pending, and the next round embeds it with a new child.
func TestEmbedChildWorkerRetries(t *testing.T) {
	f := newFixture(t)
	l, _ := fakeLlama(t, "fake-crash-once")
	svc := New(f.st.DB(), l, nil)
	if _, err := svc.CreateFact(t.Context(), f.env, FactInput{Scope: "shared", Kind: KindFact, Text: "heron"}, UserOrigin); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EmbedPending(t.Context()); err == nil {
		t.Fatal("the crash was swallowed")
	}
	time.Sleep(20 * time.Millisecond)
	if n, err := svc.EmbedPending(t.Context()); err != nil || n != 1 {
		t.Fatalf("retry: %d, %v", n, err)
	}
}

// TestEmbedChildPoisonText: a text that ends the child a second time is the text's fault: the
// embedding fails with errInputCrashes, neither crash counts toward crashLimit, and other
// texts embed.
func TestEmbedChildPoisonText(t *testing.T) {
	l, _ := fakeLlama(t, "fake-crash-on-poison")
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	for round := range 2 * crashLimit {
		time.Sleep(60 * time.Millisecond) // past the backoff
		_, err := l.EmbedDocument(t.Context(), "t", "poison ivy")
		if err == nil {
			t.Fatal("embedded")
		}
		if got, want := errors.Is(err, errInputCrashes), round%2 == 1; got != want {
			t.Fatalf("round %d: %v", round, err)
		}
		if errors.As(err, new(Unavailable)) || l.Failure() != nil {
			t.Fatalf("round %d: unavailable: %v", round, err)
		}
	}
	if len(l.crashes) != 0 {
		t.Fatalf("%d crashes counted", len(l.crashes))
	}
	if v, err := l.EmbedDocument(t.Context(), "t", "fine"); err != nil || v[0] != 4 {
		t.Fatalf("another text: %v, %v", v, err)
	}
}

// TestEmbedChildWorkerSkipsPoison: the worker marks a chunk whose text ends the child twice as
// not embeddable, for good (a new Studio doesn't try it again), embeds the others, and the
// embedder stays on.
func TestEmbedChildWorkerSkipsPoison(t *testing.T) {
	f := newFixture(t)
	l, logs := fakeLlama(t, "fake-crash-on-poison")
	svc := New(f.st.DB(), l, slog.New(slog.NewTextHandler(logs, nil)))
	for _, text := range []string{"heron", "poison ivy", "osprey"} {
		if _, err := svc.CreateFact(t.Context(), f.env, FactInput{Scope: "shared", Kind: KindFact, Text: text}, UserOrigin); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.EmbedPending(t.Context()); err == nil || errors.Is(err, errInputCrashes) {
		t.Fatalf("first crash: %v", err)
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := svc.EmbedPending(t.Context()); err != nil {
		t.Fatalf("second round: %v", err)
	}
	var embedded, marked int
	if err := f.st.DB().QueryRow(`SELECT (SELECT COUNT(*) FROM memory_embeddings), (SELECT COUNT(*) FROM memory_unembeddable u
		JOIN memory_chunks c ON c.id = u.chunk_id WHERE c.text LIKE '%poison%')`).Scan(&embedded, &marked); err != nil {
		t.Fatal(err)
	}
	if embedded != 2 || marked != 1 {
		t.Fatalf("embedded %d, marked %d", embedded, marked)
	}
	if !l.Ready() || l.Failure() != nil || len(l.crashes) != 0 {
		t.Fatalf("ready %v, failure %v, crashes %d", l.Ready(), l.Failure(), len(l.crashes))
	}
	if s := logs.String(); !strings.Contains(s, "searched by keywords only") || strings.Contains(s, "ivy") {
		t.Fatalf("the log: %s", s)
	}
	// A new Studio leaves it alone.
	l2, _ := fakeLlama(t, "fake-crash-on-poison")
	if n, err := New(f.st.DB(), l2, nil).EmbedPending(t.Context()); err != nil || n != 0 {
		t.Fatalf("after a restart: %d, %v", n, err)
	}
	if l2.child != nil {
		t.Fatal("a child started for nothing")
	}
	// Search finds it by keywords.
	hits := f.search(f.env, SearchRequest{Query: "poison"})
	if len(hits) == 0 {
		t.Fatal("not found by keywords")
	}
}

// TestEmbedChildIdle: a child that embeds nothing for embedIdle is ended, and the next
// embedding starts one again at once.
func TestEmbedChildIdle(t *testing.T) {
	l, _ := fakeLlama(t, "fake-ok")
	old := embedIdle
	embedIdle = 300 * time.Millisecond
	t.Cleanup(func() { l.Close(); embedIdle = old })
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := l.child
	// Used again and again, it stays.
	for range 4 {
		time.Sleep(100 * time.Millisecond)
		if _, err := l.EmbedQuery(t.Context(), "abc"); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-first.done:
		t.Fatal("ended while in use")
	default:
	}
	select {
	case <-first.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the idle child still runs")
	}
	if !l.Ready() || l.Failure() != nil {
		t.Fatal("an idle embedder isn't ready")
	}
	if v, err := l.EmbedQuery(t.Context(), "abcd"); err != nil || v[0] != 4 {
		t.Fatalf("after the idle end: %v, %v", v, err)
	}
	if len(l.crashes) != 0 {
		t.Fatal("the idle end counted as a crash")
	}
}

// TestEmbedChildEndedByHost: a child the host's out-of-memory killer ends is no crash. Ended
// while idle, the next embedding works; ended while embedding, that one fails, however often,
// and neither the text nor the embedder is given up.
func TestEmbedChildEndedByHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no signals")
	}
	l, logs := fakeLlama(t, "fake-ok")
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range crashLimit + 1 {
		c := l.child
		_ = c.cmd.Process.Kill()
		<-c.done
		if v, err := l.EmbedQuery(t.Context(), "abc"); err != nil || v[0] != 3 {
			t.Fatalf("after it ended while idle: %v, %v", v, err)
		}
	}
	if !strings.Contains(logs.String(), "ended while idle") {
		t.Fatalf("log: %s", logs.String())
	}

	l, _ = fakeLlama(t, "fake-killed")
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i := range crashLimit + 1 {
		time.Sleep(60 * time.Millisecond) // past the backoff
		_, err := l.EmbedDocument(t.Context(), "t", "the same text")
		if heavy := errors.Is(err, errTooHeavyNow); heavy != (i%killedLimit == killedLimit-1) {
			t.Fatalf("round %d: too heavy %v: %v", i, heavy, err)
		}
		if err == nil || !strings.Contains(err.Error(), "ended from outside") || errors.Is(err, errInputCrashes) || errors.As(err, new(Unavailable)) {
			t.Fatalf("round %d: %v", i, err)
		}
	}
	if len(l.crashes) != 0 || l.Failure() != nil {
		t.Fatalf("%d crashes, %v", len(l.crashes), l.Failure())
	}
}

// heavyEmbedder runs out of memory on texts with "whale" in them.
type heavyEmbedder struct{ *FakeEmbedder }

func (h heavyEmbedder) EmbedDocument(ctx context.Context, title, text string) ([]float32, error) {
	if strings.Contains(text, "whale") {
		return nil, errTooHeavyNow
	}
	return h.FakeEmbedder.EmbedDocument(ctx, title, text)
}

// A text the host's memory doesn't last for is left alone for a while, and the others embed.
func TestWorkerRestsHeavyChunk(t *testing.T) {
	f := newFixture(t)
	svc := New(f.st.DB(), heavyEmbedder{&FakeEmbedder{Name: "heavy", Dims: 8}}, nil)
	now := time.Now()
	svc.now = func() time.Time { return now }
	for _, text := range []string{"a whale", "osprey"} {
		if _, err := svc.CreateFact(t.Context(), f.env, FactInput{Scope: "shared", Kind: KindFact, Text: text}, UserOrigin); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.EmbedPending(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.st.DB().QueryRow("SELECT COUNT(*) FROM memory_embeddings").Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d embedded, %v", n, err)
	}
	if ids, err := svc.pendingChunks(t.Context(), "", "", -1); err != nil || len(ids) != 0 {
		t.Fatalf("still to do: %v, %v", ids, err)
	}
	now = now.Add(restFor + time.Minute)
	if ids, err := svc.pendingChunks(t.Context(), "", "", -1); err != nil || len(ids) != 1 {
		t.Fatalf("later: %v, %v", ids, err)
	}
}
