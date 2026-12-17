package runtime

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// Every call Studio makes to msb's catalog goes through one microsandbox context, kept for the
// life of the process.
//
// The SDK's package-level calls (msb.GetSandbox and the like) each resolve a context of their
// own, and msb 0.8.3 to 0.8.5 opens its database anew for each one (fixed after, in #2323). Opening it takes msb's install lease
// for 30 minutes while it reconciles the catalog, and clears the lease after. A call cancelled
// in between, such as the status of a page whose request the browser gave up on, dropped that
// work halfway and left the lease held by Studio's own process. msb never takes a lease of a
// live process for abandoned, so every call after it failed with "microsandbox install
// operation in progress" for half an hour. One context opens the database once, and with a
// context no caller can cancel.
var sdk struct {
	mu   sync.Mutex
	home string // MSB_HOME and HOME when ctx was resolved: a context keeps the home it found
	ctx  msb.Context
}

// sdkContext returns Studio's microsandbox context, and opens msb's database the first time.
// Every call that reads or changes the catalog takes it from here.
func sdkContext(ctx context.Context) (msb.Context, error) {
	home := os.Getenv("MSB_HOME") + "\x00" + os.Getenv("HOME")
	sdk.mu.Lock()
	defer sdk.mu.Unlock()
	if sdk.ctx != nil && sdk.home == home {
		return sdk.ctx, nil
	}
	c, err := msb.ConfiguredContext()
	if err != nil {
		return nil, err
	}
	// Any call that reads the catalog opens it, and this one runs to its end whatever the
	// caller does. Failing, it leaves nothing kept, and the next call tries again.
	page, err := c.Sandboxes().List(context.WithoutCancel(ctx), msb.WithListLimit(1))
	if err != nil {
		return nil, err
	}
	for _, sb := range page.Sandboxes {
		_ = sb.Close()
	}
	sdk.ctx, sdk.home = c, home
	return c, nil
}

// onSDK runs call on Studio's context. msb takes back a lease that a process died holding, such
// as an SSH proxy killed while it opened the catalog, only when it opens its database, and some
// calls refuse while the lease runs: a refusal drops the context, so that the next call opens
// the database again.
func onSDK[T any](ctx context.Context, call func(msb.Context) (T, error)) (T, error) {
	c, err := sdkContext(ctx)
	if err != nil {
		var none T
		return none, err
	}
	v, err := call(c)
	forgetOnRefusal(err)
	return v, slowProbe(err)
}

// ErrRuntimeSlow means msb's runtime didn't answer the version probe msb makes before every VM
// start in time, as under heavy load. msb reports that as "upgrade required", which it isn't.
var ErrRuntimeSlow = errors.New("microsandbox's runtime didn't answer in time, likely because the machine is busy: try again in a moment")

// slowProbeError is ErrRuntimeSlow with msb's own error kept for errors.Is and the logs, but not
// in its text: msb's tells the user to upgrade.
type slowProbeError struct{ msb error }

func (e *slowProbeError) Error() string   { return ErrRuntimeSlow.Error() }
func (e *slowProbeError) Unwrap() []error { return []error{ErrRuntimeSlow, e.msb} }

// slowProbe returns err as ErrRuntimeSlow if msb refused a start only because its runtime's
// version probe timed out, else err.
func slowProbe(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "does not advertise protected sandbox state") && strings.Contains(msg, "probe timed out") {
		return &slowProbeError{msb: err}
	}
	return err
}

// forgetOnRefusal drops Studio's context if msb refused err for an install operation.
func forgetOnRefusal(err error) {
	if err == nil || !strings.Contains(err.Error(), "install operation in progress") {
		return
	}
	sdk.mu.Lock()
	sdk.ctx = nil
	sdk.mu.Unlock()
}

// The calls below are msb's package-level ones of the same name, made on Studio's context.

func getSandbox(ctx context.Context, name string) (*msb.Sandbox, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return onSDK(ctx, func(c msb.Context) (*msb.Sandbox, error) { return c.Sandboxes().Get(ctx, name) })
}

func startSandboxDetached(ctx context.Context, name string) (*msb.Sandbox, error) {
	return onSDK(ctx, func(c msb.Context) (*msb.Sandbox, error) { return c.Sandboxes().StartDetached(ctx, name) })
}

func removeSandbox(ctx context.Context, name string) error {
	_, err := onSDK(ctx, func(c msb.Context) (struct{}, error) { return struct{}{}, c.Sandboxes().Remove(ctx, name) })
	return err
}

func listSandboxes(ctx context.Context, options ...msb.SandboxListOption) (*msb.SandboxPage, error) {
	return onSDK(ctx, func(c msb.Context) (*msb.SandboxPage, error) { return c.Sandboxes().List(ctx, options...) })
}

// createSandboxWithProgress drops Studio's context on a refusal too, which comes as the result.
func createSandboxWithProgress(ctx context.Context, name string, options ...msb.SandboxOption) (<-chan msb.CreationProgress, <-chan msb.CreationResult) {
	err := ctx.Err()
	var c msb.Context
	if err == nil {
		c, err = sdkContext(ctx)
	}
	if err != nil {
		events, results := make(chan msb.CreationProgress), make(chan msb.CreationResult, 1)
		results <- msb.CreationResult{Err: err}
		close(events)
		close(results)
		return events, results
	}
	events, results := c.Sandboxes().CreateWithProgress(ctx, name, options...)
	out := make(chan msb.CreationResult, 1)
	go func() {
		defer close(out)
		for r := range results {
			forgetOnRefusal(r.Err)
			r.Err = slowProbe(r.Err)
			out <- r
		}
	}()
	return events, out
}

func createSnapshot(ctx context.Context, options msb.SnapshotCreateOptions) (*msb.Checkpoint, error) {
	return onSDK(ctx, func(c msb.Context) (*msb.Checkpoint, error) { return c.Checkpoints().Create(ctx, options) })
}

func listSnapshots(ctx context.Context) ([]*msb.Checkpoint, error) {
	return onSDK(ctx, func(c msb.Context) ([]*msb.Checkpoint, error) { return c.Checkpoints().List(ctx) })
}

func snapshotGroupHead(ctx context.Context, group string) (*string, error) {
	return onSDK(ctx, func(c msb.Context) (*string, error) { return c.Checkpoints().GroupHead(ctx, group) })
}

func setSnapshotGroupHead(ctx context.Context, group, id string) (*msb.SnapshotHeadUpdate, error) {
	return onSDK(ctx, func(c msb.Context) (*msb.SnapshotHeadUpdate, error) {
		return c.Checkpoints().SetGroupHead(ctx, group, id)
	})
}

func reindexSnapshots(ctx context.Context, dir string) (uint32, error) {
	return onSDK(ctx, func(c msb.Context) (uint32, error) { return c.Checkpoints().Reindex(ctx, dir) })
}

// msb's image calls have no context to make them on: each opens the database in a context of
// its own, under the install lease. They run uncancelled, so that no cancel strands the lease;
// they read or change msb's image catalog and return soon.

func imageGet(ctx context.Context, ref string) (*msb.ImageHandle, error) {
	return msb.Image.Get(context.WithoutCancel(ctx), ref)
}

func imageInspect(ctx context.Context, ref string) (*msb.ImageDetail, error) {
	return msb.Image.Inspect(context.WithoutCancel(ctx), ref)
}

func imageList(ctx context.Context) ([]*msb.ImageHandle, error) {
	return msb.Image.List(context.WithoutCancel(ctx))
}

func imageRemove(ctx context.Context, ref string) error {
	return msb.Image.Remove(context.WithoutCancel(ctx), ref, false)
}
