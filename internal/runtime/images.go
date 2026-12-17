package runtime

import (
	"context"
	"fmt"
	"path/filepath"

	msb "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/lukaskoebe/sandbox-studio/internal/imagecache"
	"github.com/lukaskoebe/sandbox-studio/internal/msbdb"
)

// ImageCache is microsandbox's image cache, for imagecache.Cleaner.
type ImageCache struct{}

// ImageCacheDir is where microsandbox keeps its images, or "" when its home isn't known.
func ImageCacheDir() string {
	home, err := msbdb.Home()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "cache")
}

// List returns every name microsandbox keeps an image under.
func (ImageCache) List(ctx context.Context) ([]imagecache.Image, error) {
	// Uncancelled, as imageGet is.
	handles, err := msb.Image.List(context.WithoutCancel(ctx))
	if err != nil {
		return nil, err
	}
	out := make([]imagecache.Image, 0, len(handles))
	for _, h := range handles {
		out = append(out, imagecache.Image{Reference: h.Reference(), Digest: h.ManifestDigest()})
	}
	return out, nil
}

// Remove drops a name of an image, unforced: microsandbox refuses one a VM, stopped ones too, or
// a checkpoint stands on, and takes the files only once nothing has them open.
func (ImageCache) Remove(ctx context.Context, reference string) error {
	err := msb.Image.Remove(context.WithoutCancel(ctx), reference, false)
	if msb.IsKind(err, msb.ErrImageInUse) {
		return fmt.Errorf("%w: %w", imagecache.ErrInUse, err)
	}
	if msb.IsKind(err, msb.ErrImageNotFound) {
		return nil // gone already
	}
	return err
}
