package logfiles

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRotateMovesALargeLogAsideAndKeepsThree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "studio.log")
	// A writer that holds the log open, as a detached Studio's stderr does.
	held, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	for i, line := range []string{"first\n", "second\n", "third\n", "fourth\n"} {
		if _, err := held.WriteString(strings.Repeat(line, 4)); err != nil {
			t.Fatal(err)
		}
		moved, err := Rotate(path, 10, 3)
		if err != nil || !moved {
			t.Fatalf("rotation %d: moved %v, %v", i, moved, err)
		}
	}
	if _, err := held.WriteString("fifth\n"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"": "fifth\n", ".1": "fourth\n", ".2": "third\n", ".3": "second\n"}
	for suffix, line := range want {
		b, err := os.ReadFile(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(b), line) {
			t.Errorf("studio.log%s = %q, want it to start with %q", suffix, b, line)
		}
	}
	if _, err := os.Stat(path + ".4"); !os.IsNotExist(err) {
		t.Errorf("studio.log.4 exists (%v): only three are kept", err)
	}
}

func TestRotateLeavesSmallAndMissingLogsAlone(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.log")
	if err := os.WriteFile(small, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{small, filepath.Join(dir, "missing.log")} {
		if moved, err := Rotate(p, 10, 3); err != nil || moved {
			t.Errorf("Rotate(%s) = %v, %v; want nothing done", filepath.Base(p), moved, err)
		}
	}
	if _, err := os.Stat(small + ".1"); !os.IsNotExist(err) {
		t.Errorf("small.log.1 exists: %v", err)
	}
}

func TestWriterRotatesAsItWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "studio.log")
	w, err := OpenWriter(path, 20, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"aaaaaaaaaaaaaaa\n", "bbbbbbbbbbbbbbb\n", "ccccccccccccccc\n", "ddddddddddddddd\n"} {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for suffix, want := range map[string]string{"": "ddddddddddddddd\n", ".1": "ccccccccccccccc\n", ".2": "bbbbbbbbbbbbbbb\n"} {
		b, err := os.ReadFile(path + suffix)
		if err != nil || string(b) != want {
			t.Errorf("studio.log%s = %q, %v; want %q", suffix, b, err, want)
		}
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Errorf("studio.log.3 exists: %v", err)
	}
}

func TestOpenWriterMovesALargeLogAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "studio.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 30), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := OpenWriter(path, 20, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if info, err := os.Stat(path + ".1"); err != nil || info.Size() != 30 {
		t.Fatalf("studio.log.1 = %v, %v", info, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("studio.log = %v, %v", info, err)
	}
}

func TestWatchRotatesAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "studio-app.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), MaxSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); Watch(ctx, slog.New(slog.DiscardHandler), path) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if info, err := os.Stat(path + ".1"); err == nil && info.Size() == MaxSize+1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the log wasn't rotated")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

// A log that can't be moved aside grows on, and isn't tried again on every write; one that
// couldn't be opened again is opened by the next write.
func TestWriterBacksOffAndReopens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "studio.log")
	// Path.1 a directory with a file in it: the old log can't be removed to make room.
	if err := os.MkdirAll(filepath.Join(path+".1", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := OpenWriter(path, 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	line := []byte(strings.Repeat("x", 39) + "\n")
	for range 10 {
		if _, err := w.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if w.attempts != 1 {
		t.Errorf("%d attempts to move it aside, want 1 till rotateRetry passed", w.attempts)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 400 {
		t.Errorf("the log: %v, %v", info, err)
	}
	// Once the way is clear and the wait over, it moves.
	if err := os.RemoveAll(path + ".1"); err != nil {
		t.Fatal(err)
	}
	w.retryAt = time.Time{}
	if _, err := w.Write(line); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path + ".1"); err != nil || info.Size() != 400 {
		t.Errorf("moved aside: %v, %v", info, err)
	}

	// A failed reopen: the next write opens it.
	_ = w.f.Close()
	w.f = nil
	if _, err := w.Write(line); err != nil || w.f == nil {
		t.Fatalf("write after a failed reopen: %v", err)
	}
	_ = w.Close()
	if _, err := w.Write(line); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("write after Close: %v", err)
	}
}
