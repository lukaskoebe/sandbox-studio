package e2e

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/lukaskoebe/sandbox-studio/internal/imagecache"
)

// Images is an image cache with an old base image nothing needs, one a computer uses, and one of
// another program, in files under dir.
type Images struct {
	dir    string
	mu     sync.Mutex
	images []imagecache.Image
}

// NewImages makes the images' files under dir, sparse ones.
func NewImages(dir string) *Images {
	m := &Images{dir: filepath.Join(dir, "layers")}
	_ = os.MkdirAll(m.dir, 0o700)
	for _, i := range []struct {
		ref, digest string
		size        int64
	}{
		{"registry.example/sandbox-studio-base:v0.1.0", "sha256_old", 1200 << 20},
		{"registry.example/sandbox-studio-base:v0.2.0", "sha256_used", 1300 << 20},
		{"registry.example/other:latest", "sha256_other", 100 << 20},
	} {
		path := filepath.Join(m.dir, i.digest)
		if f, err := os.Create(path); err == nil {
			_ = f.Truncate(i.size)
			_ = f.Close()
		}
		m.images = append(m.images, imagecache.Image{Reference: i.ref, Digest: i.digest})
	}
	return m
}

// List returns the images.
func (m *Images) List(context.Context) ([]imagecache.Image, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.images), nil
}

// Remove removes an image, but for the one in use.
func (m *Images) Remove(_ context.Context, reference string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.images, func(i imagecache.Image) bool { return i.Reference == reference })
	if i < 0 {
		return nil
	}
	if m.images[i].Digest == "sha256_used" {
		return imagecache.ErrInUse
	}
	err := os.Remove(filepath.Join(m.dir, m.images[i].Digest))
	m.images = slices.Delete(m.images, i, i+1)
	return err
}
