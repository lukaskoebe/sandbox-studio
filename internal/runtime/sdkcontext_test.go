package runtime

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// msb's package-level calls that resolve a context of their own, and so open its database
// under an install lease that a cancelled call leaves held (see sdkContext).
var ownContextCall = regexp.MustCompile(`\bmsb\.(` + strings.Join([]string{
	"CreateSandboxWithProgress", "CreateSnapshot", "CreateSnapshotArchive", "CreateVolume",
	"GetDefaultVolume", "GetRunningSandbox", "GetSandbox", "GetSnapshot", "GetVolume",
	"ListSandboxes", "ListSandboxesWith", "ListSnapshots", "ListSnapshotsDir", "ListVolumes",
	"LoadSnapshot", "LoadSnapshots", "LoadSnapshotWithBase", "LoadSnapshotWithOptions",
	"OpenSnapshot", "ReindexSnapshots", "RemoveSandbox", "RemoveSnapshot", "RemoveVolume",
	"SaveSnapshot", "SetSnapshotGroupHead", "SnapshotGroupHead", "StartSandbox",
	"StartSandboxDetached", "CreateSandbox",
}, "|") + `)\(`)

// msb's image calls open the database in a context of their own too; sdkcontext.go makes
// them uncancelled.
var imageCall = regexp.MustCompile(`\bmsb\.Image\.\w+\(`)

func TestCatalogCallsUseStudioContext(t *testing.T) {
	for _, dir := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for n, line := range strings.Split(string(src), "\n") {
				if m := ownContextCall.FindString(line); m != "" {
					t.Errorf("%s:%d calls %s: make it on Studio's context, sdkContext in internal/runtime", path, n+1, strings.TrimSuffix(m, "("))
				}
				if m := imageCall.FindString(line); m != "" && filepath.Base(path) != "sdkcontext.go" {
					t.Errorf("%s:%d calls %s: make it uncancelled, as sdkcontext.go in internal/runtime does", path, n+1, strings.TrimSuffix(m, "("))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestForgetOnRefusal(t *testing.T) {
	sdk.mu.Lock()
	kept := sdk.ctx
	sdk.ctx = &msb.LocalContext{}
	sdk.mu.Unlock()
	t.Cleanup(func() { sdk.mu.Lock(); sdk.ctx = kept; sdk.mu.Unlock() })

	forgetOnRefusal(nil)
	forgetOnRefusal(errors.New("runtime error: database is locked"))
	if sdk.ctx == nil {
		t.Fatal("another error dropped Studio's context")
	}
	forgetOnRefusal(errors.New("runtime error: microsandbox install operation in progress until 2026-11-30 02:51:53.484377504; retry after it completes"))
	if sdk.ctx != nil {
		t.Fatal("a refusal for an install operation kept Studio's context")
	}
}

func TestSlowProbeIsNotAnUpgrade(t *testing.T) {
	timedOut := errors.New("runtime error: upgrade required: selected runtime /x/msb does not advertise protected sandbox state. " +
		"Update the runtime in the configured home, or select a patched runtime explicitly, then retry. " +
		"Updating the SDK alone may leave an older installed runtime selected. Probe failed: runtime error: runtime version probe timed out.")
	err := slowProbe(timedOut)
	if !errors.Is(err, ErrRuntimeSlow) || !errors.Is(err, timedOut) {
		t.Fatalf("slowProbe = %v, want ErrRuntimeSlow wrapping msb's error", err)
	}
	if strings.Contains(err.Error(), "upgrade") || !strings.Contains(err.Error(), "try again") {
		t.Fatalf("message %q tells the user to upgrade or not to retry", err)
	}
	// A runtime that really lacks the capability still says so.
	old := errors.New("runtime error: upgrade required: selected runtime /x/msb does not advertise protected sandbox state. Update the runtime")
	if got := slowProbe(old); got != old {
		t.Fatalf("slowProbe(old runtime) = %v, want it unchanged", got)
	}
	if slowProbe(nil) != nil {
		t.Fatal("slowProbe(nil) != nil")
	}
}
