package memrepo

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/memory"
)

// slowEmbedder is the embedding model on a busy host: ready, counting what it embeds, and,
// with stuck, not answering until the caller gives up (stuckDocs, stuckQueries: only those),
// or with failDocs failing documents. started is closed at its first call.
type slowEmbedder struct {
	memory.FakeEmbedder
	stuck, stuckDocs, stuckQueries bool
	failDocs                       error
	queries                        atomic.Int32
	once                           sync.Once
	started                        chan struct{}
}

func newSlowEmbedder(stuck bool) *slowEmbedder {
	e := &slowEmbedder{stuck: stuck, started: make(chan struct{})}
	_ = e.Prepare(context.Background())
	return e
}

func (e *slowEmbedder) wait(ctx context.Context) error {
	e.once.Do(func() { close(e.started) })
	if !e.stuck {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func (e *slowEmbedder) EmbedDocument(ctx context.Context, title, text string) ([]float32, error) {
	if e.failDocs != nil {
		return nil, e.failDocs
	}
	if e.stuckDocs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := e.wait(ctx); err != nil {
		return nil, err
	}
	return e.FakeEmbedder.EmbedDocument(ctx, title, text)
}

func (e *slowEmbedder) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	e.queries.Add(1)
	if e.stuckQueries {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := e.wait(ctx); err != nil {
		return nil, err
	}
	return e.FakeEmbedder.EmbedQuery(ctx, text)
}

var checkFacts = []string{"Deploy the shop with make ship", "Answers stay short and plain", "The staging port is eighty eighty",
	"Lunch happens at noon daily", "Printer stands on floor two", "Backups finish before sunrise every night",
	"Invoices leave on the first Monday", "Visitors sign in at reception desk", "Plants get water every Thursday",
	"Parking spots belong to the night shift"}

// Both sides of the eval search with the same queries: each is embedded once, as the model
// is what makes a check slow on a busy host.
func TestCheckEmbedsEachQueryOnce(t *testing.T) {
	emb := newSlowEmbedder(false)
	f := newFixtureWith(t, emb)
	for _, text := range checkFacts {
		f.fact(f.ctx, "fact", text)
	}
	if _, err := f.mem.EmbedPending(f.ctx); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Check(f.ctx, f.tm)
	if err != nil || !res.Vectors || res.Queries != len(checkFacts) {
		t.Fatalf("check: %v %+v", err, res)
	}
	if n := emb.queries.Load(); int(n) != res.Queries {
		t.Errorf("embedded %d queries for %d", n, res.Queries)
	}
	if !res.Holds || res.Database != res.InFiles {
		t.Errorf("the same memory both ways: %+v", res)
	}
}

// A check waiting for another gives up when its caller does, and a running check ends when
// its caller gives up.
func TestCheckCancel(t *testing.T) {
	emb := newSlowEmbedder(true)
	f := newFixtureWith(t, emb)
	for _, text := range checkFacts {
		f.fact(f.ctx, "fact", text)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, err := f.svc.Check(ctx, f.tm)
		first <- err
	}()
	select {
	case <-emb.started:
	case <-time.After(30 * time.Second):
		t.Fatal("the check never embedded")
	}

	waiting, stop := context.WithTimeout(f.ctx, 50*time.Millisecond)
	defer stop()
	second := make(chan error, 1)
	go func() {
		_, err := f.svc.Check(waiting, f.tm)
		second <- err
	}()
	select {
	case err := <-second:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("waiting check: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("a check waiting for another ignores its caller")
	}

	cancel()
	select {
	case err := <-first:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled check: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled check goes on")
	}
}

// A check whose model doesn't answer a query ends at CheckTimeout and says why, rather than
// leaving the request open.
func TestCheckTimeLimit(t *testing.T) {
	defer func(d time.Duration) { CheckTimeout = d }(CheckTimeout)
	// Embedding gets half of it, and past that the check searches by keywords and ends well.
	CheckTimeout = 3 * time.Second
	emb := newSlowEmbedder(false)
	emb.stuckQueries = true
	f := newFixtureWith(t, emb)
	for _, text := range checkFacts {
		f.fact(f.ctx, "fact", text)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.Check(f.ctx, f.tm)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCheckTooLong) || !strings.Contains(err.Error(), "more than 3s") {
			t.Errorf("stuck check: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a check with a stuck model never ends")
	}
	if last, err := f.svc.LastCheck(f.ctx, f.tm); err != nil || last != nil {
		t.Errorf("a check that didn't finish was kept: %+v %v", last, err)
	}
}

// The database side is searched as the files are: the teammate's chunks the worker hasn't
// embedded yet are embedded first, else the database would be searched partly by keywords
// and the files wholly by meaning, which favours the move.
func TestCheckEmbedsTheDatabaseFirst(t *testing.T) {
	emb := newSlowEmbedder(false)
	f := newFixtureWith(t, emb)
	for _, text := range checkFacts {
		f.fact(f.ctx, "fact", text)
	}
	res, err := f.svc.Check(f.ctx, f.tm)
	if err != nil || !res.Vectors || res.KeywordsWhy != "" {
		t.Fatalf("check: %v %+v", err, res)
	}
	if n, err := f.mem.PendingInScope(f.ctx, f.env, memory.TeammateScope("iris")); n != 0 || err != nil {
		t.Errorf("%d of the teammate's chunks searched without vectors (%v)", n, err)
	}
	if res.Database != res.InFiles {
		t.Errorf("the same memory both ways: %+v", res)
	}
}

// When the model can't embed both sides, both are searched by keywords, and the check says why.
func TestCheckFallsBackToKeywords(t *testing.T) {
	defer func(d time.Duration) { CheckTimeout = d }(CheckTimeout)
	CheckTimeout = 15 * time.Second // half of it goes to the stuck model, the rest must do on a busy runner
	for _, c := range []struct {
		name string
		emb  *slowEmbedder
		why  string
	}{
		{"slow", &slowEmbedder{stuckDocs: true}, "10 of its chunks weren't embedded yet"},
		{"failing", &slowEmbedder{failDocs: errors.New("the process crashed")}, "the embedding model failed: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			_ = c.emb.Prepare(context.Background())
			f := newFixtureWith(t, c.emb)
			for _, text := range checkFacts {
				f.fact(f.ctx, "fact", text)
			}
			res, err := f.svc.Check(f.ctx, f.tm)
			if err != nil || res.Vectors || !strings.Contains(res.KeywordsWhy, c.why) || !res.Holds {
				t.Fatalf("check: %v %+v", err, res)
			}
			if n := c.emb.queries.Load(); n != 0 {
				t.Errorf("%d queries embedded for a search by keywords", n)
			}
		})
	}
}
