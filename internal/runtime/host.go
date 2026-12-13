package runtime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lukaskoebe/sandbox-studio/internal/msbdb"
	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// MSBPath returns the installed msb executable without installing anything. When microsandbox
// isn't installed at all, as before Studio's first start, the error wraps fs.ErrNotExist; an
// install without the msb this Studio needs is another error.
func MSBPath() (string, error) {
	r, err := msb.ResolveRuntime(msb.RuntimeConfig{})
	if err != nil && msb.IsKind(err, msb.ErrRuntimeNotInstalled) && !msbBinDir() {
		return "", fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return r.MSBPath, err
}

// msbBinDir reports whether microsandbox's home has its bin folder, which an install of any
// version makes; true when that can't be told.
func msbBinDir() bool {
	home, err := msbdb.Home()
	if err != nil {
		return true
	}
	_, err = os.Stat(filepath.Join(home, "bin"))
	return !errors.Is(err, fs.ErrNotExist)
}

// MSBVersion is the msb release the SDK was built against.
func MSBVersion() string { return msb.SDKVersion() }

// ImageCached reports whether msb has ref in its image cache, under the reference it was
// given for ref (see msbImage).
func ImageCached(ctx context.Context, ref string) (bool, error) {
	_, err := imageGet(ctx, msbImage(ctx, ref))
	if err != nil {
		if msb.IsKind(err, msb.ErrImageNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
