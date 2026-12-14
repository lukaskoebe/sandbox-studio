package logfiles

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// KeepCrashes is how many crash files stay: the newest.
const KeepCrashes = 5

// crashPrefix and crashStamp name a run's crash file: crash-20261214-153000.123456789.log,
// sorting by when the run started. Nanoseconds, as two runs can start in the same second (a
// restart, or a second Studio that finds the first and exits); oldStamp is the seconds-only
// name of earlier versions.
const (
	crashPrefix = "crash-"
	crashStamp  = "20060102-150405.000000000"
	oldStamp    = "20060102-150405"
)

// Crash is a run's crash file.
type Crash struct {
	Path string
	At   time.Time // when the run started
	Size int64     // 0 for a run that didn't crash, or is still running
}

// Crashed says whether the run crashed: Go wrote its fatal error and stacks to the file.
func (c Crash) Crashed() bool { return c.Size > 0 }

// StartCrashFile creates this run's crash file in dir, named after now, and makes it where Go
// writes a fatal error and the goroutines' stacks besides stderr (debug.SetCrashOutput): a
// Studio started by the Windows tray has no stderr anyone sees, and a service manager's
// journal rotates it away. The file stays empty unless the run crashes, and stays after a
// run that ended, so that the next start can tell whether this run crashed (LastRun); that
// start removes it if it is empty (TidyCrashes). A run killed from outside, as by the
// out-of-memory killer, leaves it empty too.
func StartCrashFile(dir string, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// A file of its own, never another run's: one that exists is a run of the same
	// nanosecond, and the next nanosecond is tried.
	var f *os.File
	var path string
	for i := range 100 {
		path = filepath.Join(dir, crashPrefix+now.Add(time.Duration(i)).UTC().Format(crashStamp)+".log")
		var err error
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || i == 99 {
			return "", err
		}
	}
	// SetCrashOutput keeps a duplicate of the file, so this one can go.
	defer f.Close()
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// Crashes lists the runs' crash files in dir, oldest first, empty ones too.
func Crashes(dir string) ([]Crash, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Crash
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, crashPrefix) || !strings.HasSuffix(name, ".log") {
			continue
		}
		stamp := strings.TrimSuffix(strings.TrimPrefix(name, crashPrefix), ".log")
		at, err := time.Parse(crashStamp, stamp)
		if err != nil {
			if at, err = time.Parse(oldStamp, stamp); err != nil {
				continue
			}
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Crash{Path: filepath.Join(dir, name), At: at, Size: info.Size()})
	}
	slices.SortFunc(out, func(a, b Crash) int { return a.At.Compare(b.At) })
	return out, nil
}

// LastRun is the crash file of the run before the one whose file is own ("" when no Studio
// runs): its Crashed says whether Studio crashed last time. ok is false when no run left one.
func LastRun(dir, own string) (Crash, bool, error) {
	all, err := Crashes(dir)
	if err != nil {
		return Crash{}, false, err
	}
	all = slices.DeleteFunc(all, func(c Crash) bool { return c.Path == own })
	if len(all) == 0 {
		return Crash{}, false, nil
	}
	return all[len(all)-1], true, nil
}

// TidyCrashes removes the empty crash files of runs that ended, but the last one's, which
// says the last run didn't crash, and own's, and keeps the KeepCrashes newest crashes.
func TidyCrashes(dir, own string) error {
	all, err := Crashes(dir)
	if err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(c Crash) bool { return c.Path == own })
	var crashes []Crash
	for i, c := range all {
		switch {
		case c.Crashed():
			crashes = append(crashes, c)
		case i < len(all)-1:
			if err := os.Remove(c.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	for len(crashes) > KeepCrashes {
		if err := os.Remove(crashes[0].Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		crashes = crashes[1:]
	}
	return nil
}
