package runtime

import (
	"errors"
	"strings"
	"testing"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

func TestCatalogErrorNamesTheFix(t *testing.T) {
	for _, tc := range []struct{ msg, want, fix string }{
		{"connect to /h/.microsandbox/db/msb.db: error returned from database: (code: 11) database disk image is malformed", "is damaged", "Restart Studio"},
		{"connect to /h/.microsandbox/db/msb.db: error returned from database: (code: 26) file is not a database", "is damaged", "Restart Studio"},
		{"runtime error: database schema is newer than this msb binary or has an unknown migration prefix; refusing to change an unrecognized catalog", "a newer msb", "msb self downgrade " + MSBVersion()},
		{"connect to /h/.microsandbox/db/msb.db: unable to open database file", "can't be opened", "writable"},
		{"io error: catalog ancestor /home/u/.claude permits path substitution; use a storage root protected from other accounts", "where other accounts could change it", "chmod g-w,o-w"},
	} {
		err := catalogError(errors.New(tc.msg))
		var ce *CatalogError
		if !errors.As(err, &ce) || !errors.Is(err, ErrCatalog) {
			t.Fatalf("%s: %v is no catalog error", tc.msg, err)
		}
		if !strings.Contains(ce.Err.Error(), tc.want) || !strings.Contains(ce.Fix, tc.fix) || !strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("%s: got %q / %q", tc.msg, ce.Err, ce.Fix)
		}
	}
	other := errors.New("sandbox not found")
	damaged := catalogError(errors.New("file is not a database"))
	if again := catalogError(damaged); again != damaged {
		t.Fatalf("wrapped twice: %v", again)
	}
	if catalogError(other) != other || catalogError(nil) != nil {
		t.Fatal("other errors must pass through")
	}
}

func TestCatalogBusy(t *testing.T) {
	for msg, want := range map[string]bool{
		"Database error: error returned from database: (code: 5) database is locked": true,
		"database table is locked":                            true,
		"pool timed out while waiting for an open connection": true,
		"database disk image is malformed":                    false,
		"sandbox not found: ss-a-g1":                          false,
	} {
		if got := catalogBusy(errors.New(msg)); got != want {
			t.Errorf("catalogBusy(%q) = %v, want %v", msg, got, want)
		}
	}
}

// TestStillHeld checks which refusals Remove tries again: the ones of a sandbox that a VM, a
// start or a create still holds, but not a missing or broken one.
func TestStillHeld(t *testing.T) {
	for msg, want := range map[string]bool{
		`failed to start "ss-a-g1": insert run: FOREIGN KEY constraint failed; startup cleanup pending: runtime still owns sandbox "ss-a-g1"`: true,
		`cannot remove sandbox "ss-a-g1": status is Running`:                        true,
		`cannot remove sandbox "ss-a-g1": status changed to Starting`:               false,
		`cannot replace sandbox "ss-a-g1": a runtime endpoint may still be live`:    true,
		"error returned from database: (code: 5) database is locked":                true,
		`sandbox not found: ss-a-g1`:                                                false,
		"error returned from database: (code: 11) database disk image is malformed": false,
	} {
		if got := stillHeld(errors.New(msg)); got != want {
			t.Errorf("stillHeld(%q) = %v, want %v", msg, got, want)
		}
	}
	// A stop that ran out of time, by the SDK's deadline or msb's: Remove kills the VM then.
	for _, kind := range []msb.ErrorKind{msb.ErrStopTimeout, msb.ErrSandboxStopTimedOut} {
		err := catalogError(errors.Join(nil, &msb.Error{Kind: kind, Message: "timed out after 30s waiting for shutdown completion"}))
		if !stopTimedOut(err) || !stillHeld(err) {
			t.Errorf("%v isn't a stop that timed out", kind)
		}
	}
}
