// Package hostdisk watches the free space of the disks Studio's data and microsandbox's
// home are on: below WarnBelow Home says so, and below RefuseBelow Studio makes no new
// computers, while the running ones keep going (docs/sandboxes.md#host-disk).
package hostdisk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

const (
	// WarnBelow is the free space under which Home and `studio doctor` warn: what the docs
	// ask to keep free, for the images, the computers' disks and checkpoints.
	WarnBelow = 15 << 30
	// RefuseBelow is the free space under which Studio refuses to create, fork or import a
	// computer: a new computer's disks fill as it works, and a full host disk stops every
	// computer's writes and Studio's own database.
	RefuseBelow = 5 << 30
	// every is how often Run looks.
	every = time.Minute
)

// Level is how full the fullest disk is.
type Level string

const (
	OK   Level = "ok"
	Low  Level = "low"  // under WarnBelow
	Full Level = "full" // under RefuseBelow: no new computers
)

// State is the fullest of the watched disks.
type State struct {
	Level       Level     `json:"level" enum:"ok,low,full" doc:"ok; low under warnBelow; full under refuseBelow, when Studio makes no new computers"`
	Free        uint64    `json:"free" doc:"Bytes free on the fullest disk; 0 when unknown"`
	Dir         string    `json:"dir,omitempty" doc:"The directory on that disk: Studio's data directory or microsandbox's home"`
	WarnBelow   uint64    `json:"warnBelow"`
	RefuseBelow uint64    `json:"refuseBelow"`
	CheckedAt   time.Time `json:"checkedAt"`
}

// ErrLowDisk is wrapped by the error RoomForNew gives under RefuseBelow.
var ErrLowDisk = errors.New("not enough free disk space for a new computer")

// LowDiskError is RoomForNew's error: how much is free, where, and what to remove.
type LowDiskError struct{ State State }

func (e *LowDiskError) Error() string {
	return fmt.Sprintf("only %s is free on the disk with %s, and Studio makes no new computers under %s; running computers keep going. "+
		"Free some space: delete computers, forks and checkpoints you no longer need, or empty Docker's caches inside computers (docker system prune). "+
		"Older base images microsandbox keeps take space too; Studio doesn't remove them itself.",
		GB(e.State.Free), e.State.Dir, GB(RefuseBelow))
}

func (e *LowDiskError) Unwrap() error { return ErrLowDisk }

// Watch keeps the free space of Dirs' disks.
type Watch struct {
	Dirs []string
	// Free returns the bytes an unprivileged process may still write under a directory
	// (diskspace.Free).
	Free func(dir string) (uint64, error)
	Log  *slog.Logger

	mu   sync.Mutex
	last State
}

// Check looks at the disks now, and logs when the level changed since the last look. A
// directory whose free space is unknown, as one that doesn't exist yet, is left out.
func (w *Watch) Check() State {
	st := State{Level: OK, WarnBelow: WarnBelow, RefuseBelow: RefuseBelow, CheckedAt: time.Now().UTC()}
	known := false
	for _, dir := range w.Dirs {
		free, err := w.Free(dir)
		if err != nil {
			continue
		}
		if !known || free < st.Free {
			st.Free, st.Dir, known = free, dir, true
		}
	}
	switch {
	case !known:
	case st.Free < RefuseBelow:
		st.Level = Full
	case st.Free < WarnBelow:
		st.Level = Low
	}
	w.mu.Lock()
	prev := w.last.Level
	w.last = st
	w.mu.Unlock()
	if w.Log != nil && prev != st.Level && (prev != "" || st.Level != OK) {
		switch st.Level {
		case Full:
			w.Log.Warn("the host's disk is nearly full: Studio makes no new computers until more is free", "free", GB(st.Free), "dir", st.Dir, "under", GB(RefuseBelow))
		case Low:
			w.Log.Warn("the host's disk is getting full", "free", GB(st.Free), "dir", st.Dir, "under", GB(WarnBelow))
		default:
			w.Log.Info("the host's disk has room again", "free", GB(st.Free), "dir", st.Dir)
		}
	}
	return st
}

// Run checks every minute until ctx ends, so that the log says when the disk fills while
// nobody looks.
func (w *Watch) Run(ctx context.Context) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		w.Check()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// RoomForNew checks the disks now, and refuses with a *LowDiskError under RefuseBelow.
func (w *Watch) RoomForNew() error {
	if st := w.Check(); st.Level == Full {
		return &LowDiskError{State: st}
	}
	return nil
}

// GB is n bytes in GB, as Studio writes disk sizes: 1 GB is 2^30 bytes.
func GB(n uint64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }
