// Package imagecache frees the space of the base images microsandbox keeps that no computer needs
// anymore: each Studio release brings its own, and a template's build leaves copies
// (docs/sandboxes.md#freeing-space).
package imagecache

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ErrInUse is wrapped by Images.Remove for an image a VM or a checkpoint still uses.
var ErrInUse = errors.New("the image is in use")

// ErrBusy means a cleanup runs already.
var ErrBusy = errors.New("Studio is already removing old images")

// Image is one name microsandbox keeps an image under.
type Image struct {
	Reference string
	Digest    string // of its manifest
}

// Images are microsandbox's image cache.
type Images interface {
	List(ctx context.Context) ([]Image, error)
	// Remove drops a name, and the layers only its image has. It refuses one a VM or a
	// checkpoint uses with ErrInUse.
	Remove(ctx context.Context, reference string) error
}

// Store is what says which images are still needed though no VM uses them.
type Store interface {
	AllSandboxes(ctx context.Context) ([]store.Sandbox, error)
	Environments(ctx context.Context) ([]store.Environment, error)
	Templates(ctx context.Context, envID string) ([]store.Template, error)
}

// Cleaner removes the images nothing needs.
type Cleaner struct {
	Images Images
	Store  Store
	// Keep are the images Studio makes computers and browsers from now.
	Keep []string
	// Dir is microsandbox's cache directory, measured for Size.
	Dir string
	Log *slog.Logger

	mu sync.Mutex
}

// Usage is how much the images take.
type Usage struct {
	Bytes  uint64 `json:"bytes" doc:"The size of every image microsandbox keeps, those of other programs included"`
	Images int    `json:"images" doc:"How many images it keeps"`
	// Candidates are the ones Clean tries.
	Candidates int `json:"candidates" doc:"How many of them Studio brought and doesn't name as needed; the ones a computer or checkpoint still uses stay when the space is freed"`
}

// Result is what Clean did.
type Result struct {
	Removed int    `json:"removed" doc:"How many images went"`
	InUse   int    `json:"inUse" doc:"How many stayed because a computer or a checkpoint uses them"`
	Freed   uint64 `json:"freed" doc:"The bytes that freed"`
}

// Usage measures the images.
func (c *Cleaner) Usage(ctx context.Context) (Usage, error) {
	images, err := c.Images.List(ctx)
	if err != nil {
		return Usage{}, err
	}
	old, err := c.candidates(ctx, images)
	if err != nil {
		return Usage{}, err
	}
	digests := map[string]bool{}
	for _, i := range images {
		digests[i.Digest] = true
	}
	tried := map[string]bool{}
	for _, i := range old {
		tried[i.Digest] = true
	}
	return Usage{Bytes: c.size(), Images: len(digests), Candidates: len(tried)}, nil
}

// Clean removes the images Studio brought that nothing needs. It is safe beside running
// computers: microsandbox refuses an image one of them, or a checkpoint, stands on.
func (c *Cleaner) Clean(ctx context.Context) (Result, error) {
	if !c.mu.TryLock() {
		return Result{}, ErrBusy
	}
	defer c.mu.Unlock()
	images, err := c.Images.List(ctx)
	if err != nil {
		return Result{}, err
	}
	old, err := c.candidates(ctx, images)
	if err != nil {
		return Result{}, err
	}
	before := c.size()
	left := map[string]bool{}
	for _, i := range images {
		left[i.Reference] = true
	}
	used := map[string]bool{}
	var failed error
	for _, i := range old {
		if err := ctx.Err(); err != nil {
			failed = err
			break
		}
		switch err := c.Images.Remove(ctx, i.Reference); {
		case err == nil:
			delete(left, i.Reference)
		case errors.Is(err, ErrInUse):
			used[i.Digest] = true
		default:
			c.Log.Warn("removing an old image", "image", i.Reference, "err", err)
			failed = errors.Join(failed, fmt.Errorf("%s: %w", i.Reference, err))
		}
	}
	gone := map[string]bool{}
	for _, i := range images {
		gone[i.Digest] = true
	}
	for _, i := range images {
		if left[i.Reference] {
			delete(gone, i.Digest)
		}
	}
	res := Result{Removed: len(gone), InUse: len(used)}
	if after := c.size(); after < before {
		res.Freed = before - after
	}
	c.Log.Info("removed old images", "images", res.Removed, "in use", res.InUse, "bytes", res.Freed)
	if res.Removed > 0 {
		failed = nil // some space is free; the rest is in the log, and the next try takes it
	}
	return res, failed
}

var (
	// studioImage matches the images Studio makes computers and browsers from, released or built
	// on this machine. Images another program brought are its own.
	studioImage = regexp.MustCompile(`(^|/)sandbox-studio-(base|browser)([:@]|$)`)
	// templateImage matches what a template's computers pull from Studio's own registry; the
	// group is the environment.
	templateImage = regexp.MustCompile(`^127\.0\.0\.1:\d+/studio/([a-z0-9]+)/`)
)

// candidates are the images Studio brought and nothing it knows of needs: neither what it makes
// computers from now, nor the base a computer was made from, which a repair makes its VM from
// again, nor a template's base, whose layers live in microsandbox's cache alone.
func (c *Cleaner) candidates(ctx context.Context, images []Image) ([]Image, error) {
	needed := map[string]bool{}
	for _, ref := range c.Keep {
		needed[ref] = true
	}
	sandboxes, err := c.Store.AllSandboxes(ctx)
	if err != nil {
		return nil, err
	}
	for _, sb := range sandboxes {
		needed[sb.BaseImage] = true
	}
	envs, err := c.Store.Environments(ctx)
	if err != nil {
		return nil, err
	}
	withTemplates := map[string]bool{}
	for _, env := range envs {
		templates, err := c.Store.Templates(ctx, env.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range templates {
			withTemplates[env.ID] = true
			needed[t.BaseRef], needed[t.BaseDigest] = true, true
		}
	}
	// One name that is needed keeps its image, whatever else it is called.
	for _, i := range images {
		if needed[i.Reference] {
			needed[i.Digest] = true
		}
	}
	var out []Image
	for _, i := range images {
		if needed[i.Digest] || i.Digest == "" || strings.HasSuffix(i.Reference, ":dev") {
			continue // one built on this machine (:dev) can't be pulled again
		}
		if m := templateImage.FindStringSubmatch(i.Reference); m != nil && !withTemplates[m[1]] || studioImage.MatchString(i.Reference) {
			out = append(out, i)
		}
	}
	return out, nil
}

// size is what the images' files take. Files that go while it looks count as gone.
func (c *Cleaner) size() uint64 {
	var total uint64
	for _, part := range []string{"layers", "fsmeta", "vmdk"} {
		_ = filepath.WalkDir(filepath.Join(c.Dir, part), func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || strings.HasSuffix(path, ".lock") {
				return nil
			}
			if info, err := d.Info(); err == nil && info.Size() > 0 {
				total += uint64(info.Size())
			}
			return nil
		})
	}
	return total
}
