// Package logfiles keeps the log files Studio and the Studio app append to from growing
// without end while they run, and keeps the stacks of Studio's crashes (docs/diagnostics.md).
package logfiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// MaxSize is the size past which a log moves to path.1.
	MaxSize = 10 << 20
	// Keep is how many logs before the current one stay: path.1 to path.3.
	Keep = 3
	// every is how often Watch looks at the logs' sizes.
	every = time.Minute
)

// Rotate moves the log at path aside when it holds more than max bytes: path.1 to path.2 and
// so on up to path.<keep>, the oldest dropped, and path's content to path.1. path stays the
// same file, emptied, so that a process that holds it open, such as a detached Studio with it
// as its stderr or launchd for a LaunchAgent, writes on at its start: they all append (O_APPEND).
// Lines written between the copy and the emptying are lost. It reports whether it moved the
// log; a log that doesn't exist is left alone.
func Rotate(path string, max int64, keep int) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() <= max {
		return false, nil
	}
	if err := shift(path, keep); err != nil {
		return false, err
	}
	if err := copyFile(path, path+".1"); err != nil {
		return false, err
	}
	return true, os.Truncate(path, 0)
}

// shift moves path.n to path.n+1 for n from keep-1 down to 1, dropping path.<keep>.
func shift(path string, keep int) error {
	keep = max(keep, 1)
	if err := os.Remove(fmt.Sprintf("%s.%d", path, keep)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for n := keep - 1; n >= 1; n-- {
		err := os.Rename(fmt.Sprintf("%s.%d", path, n), fmt.Sprintf("%s.%d", path, n+1))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// copyFile copies src to dst through a temporary file, so that dst is whole or absent.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*")
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(out.Name(), dst)
	}
	if err != nil {
		_ = os.Remove(out.Name())
	}
	return err
}

// Watch rotates the logs at paths (Rotate with MaxSize and Keep) every minute until ctx ends,
// and once at once: Studio runs for weeks, and a start alone rotated nothing in between. Only
// logs that exist are looked at, so a log nobody writes, such as studio.log while a service
// manager keeps Studio's log in its journal, stays as it is unless it is already too large.
func Watch(ctx context.Context, log *slog.Logger, paths ...string) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		for _, p := range paths {
			if moved, err := Rotate(p, MaxSize, Keep); err != nil {
				log.Warn("rotate a log", "path", p, "err", err)
			} else if moved {
				log.Info("rotated a log", "path", p, "kept", Keep)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Writer appends to the log at Path, which it opens itself, and moves it aside past Max bytes
// the way Rotate does, before the write that would take it past Max: Studio's own log on
// Windows, where nothing else holds it. It is safe for concurrent use.
type Writer struct {
	Path string
	Max  int64
	Keep int

	mu     sync.Mutex
	f      *os.File // nil once closed, or when opening it again failed
	closed bool
	size   int64
	// retryAt is when to try moving the log aside again after it couldn't be (a program
	// holding it on Windows), rather than closing and opening it on every write till then.
	retryAt  time.Time
	attempts int // moves tried, for tests
}

// rotateRetry is how long a log that couldn't be moved aside grows before the next try.
const rotateRetry = time.Minute

// OpenWriter opens the log at path for appending, moving it aside first if it is past max.
func OpenWriter(path string, max int64, keep int) (*Writer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	w := &Writer{Path: path, Max: max, Keep: keep}
	if _, err := Rotate(path, max, keep); err != nil {
		return nil, err
	}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Writer) open() error {
	f, err := os.OpenFile(w.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	w.f, w.size = f, info.Size()
	return nil
}

// Write appends p, moving the log aside first when p would take it past Max.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, fs.ErrClosed
	}
	if w.f == nil {
		// Opening it after moving it aside failed: each write tries again.
		if err := w.open(); err != nil {
			return 0, fmt.Errorf("reopen %s: %w", w.Path, err)
		}
	}
	if w.size > 0 && w.size+int64(len(p)) > w.Max && !time.Now().Before(w.retryAt) {
		if err := w.rotate(); err != nil {
			return 0, fmt.Errorf("reopen %s after moving it aside: %w", w.Path, err)
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

// rotate closes the log, moves it to Path.1 and opens a new one; it renames rather than copies,
// as nothing else holds the file. A log that can't be moved grows on till rotateRetry passed.
func (w *Writer) rotate() error {
	w.attempts++
	_ = w.f.Close()
	w.f = nil
	moved := false
	if err := shift(w.Path, w.Keep); err == nil {
		if err := os.Rename(w.Path, w.Path+".1"); err == nil {
			moved = true
		} else if copyFile(w.Path, w.Path+".1") == nil {
			// Another program has it open without letting it be renamed (Windows): copy it.
			moved = os.Truncate(w.Path, 0) == nil
		}
	}
	if !moved {
		w.retryAt = time.Now().Add(rotateRetry)
	}
	return w.open()
}

// Close closes the log.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}
