package memory

import (
	"context"
	"log/slog"
	"os"
	"testing"
)

// embedAssets is STUDIO_EMBED_ASSETS, a directory with the pinned assets (such as Studio's
// data dir's memory/); without it the test is skipped, as it needs the 300 MB model.
func embedAssets(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("STUDIO_EMBED_ASSETS")
	if dir == "" {
		t.Skip("STUDIO_EMBED_ASSETS not set")
	}
	return dir
}

// TestLlamaEmbeds loads the real model in the test's process and embeds three texts: later
// calls must not trip over state the first left, and the query must be closest to its text.
func TestLlamaEmbeds(t *testing.T) {
	libDir, modelPath, err := DefaultAssets(embedAssets(t)).Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m, err := loadLlama(libDir, modelPath, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	checkEmbeds(t,
		func(title, text string) ([]float32, error) { return m.embed(documentPrompt(title, text)) },
		func(text string) ([]float32, error) { return m.embed(queryPrompt(text)) })
}

// TestLlamaEmbedsChild is TestLlamaEmbeds the way Studio embeds: with the model in a child
// process, this test binary again (TestMain).
func TestLlamaEmbedsChild(t *testing.T) {
	// A crash's exit status and stderr show in the test's output.
	l := &Llama{Assets: DefaultAssets(embedAssets(t)), Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	if err := l.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	checkEmbeds(t,
		func(title, text string) ([]float32, error) { return l.EmbedDocument(context.Background(), title, text) },
		func(text string) ([]float32, error) { return l.EmbedQuery(context.Background(), text) })
}

func checkEmbeds(t *testing.T, doc func(title, text string) ([]float32, error), query func(string) ([]float32, error)) {
	t.Helper()
	a, err := doc("deploy", "We deploy on Fridays with make release.")
	if err != nil {
		t.Fatal(err)
	}
	other, err := doc("lunch", "The cafeteria serves soup on Mondays.")
	if err != nil {
		t.Fatal(err)
	}
	q, err := query("when do we deploy?")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != len(q) || len(a) == 0 {
		t.Fatalf("dims %d and %d", len(a), len(q))
	}
	dot := func(x, y []float32) (s float32) {
		for i := range x {
			s += x[i] * y[i]
		}
		return s
	}
	if dot(q, a) <= dot(q, other) {
		t.Errorf("the query is closer to the unrelated text: %.3f <= %.3f", dot(q, a), dot(q, other))
	}
}
