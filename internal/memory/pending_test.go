package memory

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

// countHandler counts the records at Warn and above.
type countHandler struct{ n *atomic.Int32 }

func (h countHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelWarn }
func (h countHandler) Handle(context.Context, slog.Record) error    { h.n.Add(1); return nil }
func (h countHandler) WithAttrs([]slog.Attr) slog.Handler           { return h }
func (h countHandler) WithGroup(string) slog.Handler                { return h }

// A system without a prebuilt llama.cpp can't embed until a restart: the worker says so once,
// not at every write, and the embedder is unavailable rather than failing anew each time.
func TestNoLlamaForSystemLogsOnce(t *testing.T) {
	f := newFixture(t)
	n := &atomic.Int32{}
	l := &Llama{Assets: Assets{Dir: t.TempDir(), Model: ModelAsset, GOOS: "plan9", GOARCH: "amd64"}}
	svc := New(f.st.DB(), l, slog.New(countHandler{n}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.Run(ctx)
	write := func(text string) {
		if _, err := svc.CreateFact(ctx, f.env, FactInput{Scope: "shared", Kind: KindFact, Text: text}, UserOrigin); err != nil {
			t.Fatal(err)
		}
	}
	write("the heron stands in the reeds")
	for deadline := time.Now().Add(5 * time.Second); n.Load() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nothing logged")
		}
	}
	for _, text := range []string{"the osprey fishes", "the kite circles", "the owl sleeps"} {
		write(text)
	}
	time.Sleep(300 * time.Millisecond)
	if got := n.Load(); got != 1 {
		t.Errorf("%d warnings for a missing llama.cpp", got)
	}
	var u Unavailable
	if !errors.As(l.Failure(), &u) || u.Fix == "" || l.Ready() {
		t.Errorf("failure: %v", l.Failure())
	}
}

// EmbedScopePending embeds one scope's chunks only.
func TestEmbedScopePending(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.fact(f.env, "teammate:a", KindFact, "the heron stands in the reeds", UserOrigin)
	f.fact(f.env, "teammate:a", KindFact, "the osprey fishes in the lake", UserOrigin)
	f.fact(f.env, "teammate:b", KindFact, "the kite circles over the field", UserOrigin)
	if n, err := f.svc.PendingInScope(ctx, f.env, "teammate:a"); n != 2 || err != nil {
		t.Fatalf("pending: %d %v", n, err)
	}
	if n, err := f.svc.EmbedScopePending(ctx, f.env, "teammate:a"); n != 2 || err != nil {
		t.Fatalf("embedded: %d %v", n, err)
	}
	if n, _ := f.svc.PendingInScope(ctx, f.env, "teammate:a"); n != 0 {
		t.Errorf("still pending in a: %d", n)
	}
	if n, _ := f.svc.PendingInScope(ctx, f.env, "teammate:b"); n != 1 {
		t.Errorf("pending in b: %d", n)
	}
}
