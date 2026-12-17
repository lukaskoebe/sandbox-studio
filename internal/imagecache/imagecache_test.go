package imagecache

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type fakeImages struct {
	dir    string
	images []Image
	inUse  map[string]bool // by digest
	broken string          // a reference whose removal fails
}

func (f *fakeImages) List(context.Context) ([]Image, error) { return slices.Clone(f.images), nil }

func (f *fakeImages) Remove(_ context.Context, ref string) error {
	i := slices.IndexFunc(f.images, func(i Image) bool { return i.Reference == ref })
	if ref == f.broken {
		return errors.New("broken")
	}
	digest := f.images[i].Digest
	if f.inUse[digest] {
		return ErrInUse
	}
	f.images = slices.Delete(f.images, i, i+1)
	if !slices.ContainsFunc(f.images, func(i Image) bool { return i.Digest == digest }) {
		return os.Remove(filepath.Join(f.dir, "layers", digest))
	}
	return nil
}

type fakeStore struct {
	sandboxes []store.Sandbox
	templates map[string][]store.Template
}

func (s fakeStore) AllSandboxes(context.Context) ([]store.Sandbox, error) { return s.sandboxes, nil }
func (s fakeStore) Environments(context.Context) ([]store.Environment, error) {
	return []store.Environment{{ID: "env1"}, {ID: "env2"}}, nil
}
func (s fakeStore) Templates(_ context.Context, env string) ([]store.Template, error) {
	return s.templates[env], nil
}

func TestCleanKeepsWhatIsNeeded(t *testing.T) {
	const base = "registry.example/sandbox-studio-base@"
	f := &fakeImages{dir: t.TempDir(), inUse: map[string]bool{"running": true}, images: []Image{
		{base + "old1", "old1"},
		{"registry.example/sandbox-studio-base:v0.3.2", "old1"}, // the same image by another name
		{base + "old2", "old2"},
		{"registry.example/sandbox-studio-browser:v0.3.2", "old3"},
		{base + "now", "now"},
		{base + "running", "running"},
		{base + "repair", "repair"},     // a computer was made from it
		{base + "template", "template"}, // a template stands on it
		{"127.0.0.1:7880/studio/env1/tpl@x", "tpl"},
		{"127.0.0.1:7880/studio/env2/gone@x", "gone"},    // its environment has no template anymore
		{"127.0.0.1:38035/studio/lost/base@x", "lost"},   // its environment is gone
		{"sandbox-studio-base:dev", "dev"},               // built here
		{"alpine", "alpine"},                             // another program's
		{"registry.example/my-sandbox-studio-base", "x"}, // another program's
	}}
	if err := os.Mkdir(filepath.Join(f.dir, "layers"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, i := range f.images {
		if err := os.WriteFile(filepath.Join(f.dir, "layers", i.Digest), make([]byte, 100), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := &Cleaner{Images: f, Dir: f.dir, Keep: []string{base + "now"}, Log: slog.New(slog.DiscardHandler), Store: fakeStore{
		sandboxes: []store.Sandbox{{BaseImage: base + "repair"}, {}},
		templates: map[string][]store.Template{"env1": {{BaseRef: base + "moved", BaseDigest: "template"}}},
	}}
	u, err := c.Usage(context.Background())
	if err != nil || u.Bytes != 1300 || u.Images != 13 || u.Candidates != 6 {
		t.Fatalf("usage %+v %v", u, err)
	}
	res, err := c.Clean(context.Background())
	if err != nil || res != (Result{Removed: 5, InUse: 1, Freed: 500}) {
		t.Fatalf("clean %+v %v", res, err)
	}
	var left []string
	for _, i := range f.images {
		left = append(left, i.Digest)
	}
	if got := strings.Join(left, " "); got != "now running repair template tpl dev alpine x" {
		t.Fatalf("left %s", got)
	}
	if res, err = c.Clean(context.Background()); err != nil || res != (Result{InUse: 1}) {
		t.Fatalf("again %+v %v", res, err)
	}
}

func TestCleanSaysWhatFailed(t *testing.T) {
	ref := "registry.example/sandbox-studio-base:old"
	f := &fakeImages{dir: t.TempDir(), broken: ref, images: []Image{{ref, "old"}}}
	c := &Cleaner{Images: f, Dir: f.dir, Log: slog.New(slog.DiscardHandler), Store: fakeStore{}}
	if res, err := c.Clean(context.Background()); err == nil || res.Removed != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}
