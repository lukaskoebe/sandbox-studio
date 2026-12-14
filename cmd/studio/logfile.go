package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"

	"github.com/lukaskoebe/sandbox-studio/internal/autostart"
	"github.com/lukaskoebe/sandbox-studio/internal/logfiles"
)

// fileLogger logs everything to dir/studio.log and only warnings and errors to console, for
// a Studio whose console is a window the user would rather leave alone (Windows). The log
// moves to studio.log.1 past logfiles.MaxSize, while Studio runs too.
func fileLogger(dir string, console io.Writer) (*slog.Logger, string, func() error, error) {
	path := filepath.Join(dir, "studio.log")
	w, err := logfiles.OpenWriter(path, logfiles.MaxSize, logfiles.Keep)
	if err != nil {
		return nil, "", nil, err
	}
	log := slog.New(slog.NewMultiHandler(
		slog.NewTextHandler(w, nil),
		slog.NewTextHandler(console, &slog.HandlerOptions{Level: slog.LevelWarn}),
	))
	return log, path, w.Close, nil
}

// studioLogs are the logs Studio and the Studio app append to, oldest moved aside first, for
// the diagnostics archive: logs/studio.log in the data directory (Studio's own file on
// Windows, a detached Studio's output on Linux and macOS), the app's logs/studio-app.log,
// and on macOS the LaunchAgent's log. Each may not exist.
func studioLogs(data string) []string {
	logs := []string{filepath.Join(data, "logs", "studio.log"), filepath.Join(data, "logs", "studio-app.log")}
	if goruntime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			logs = append(logs, autostart.MacLog(home))
		}
	}
	return logs
}

// watchLogs rotates the logs other processes hold open while Studio runs (logfiles.Watch):
// every one but Windows' studio.log, which Studio writes itself and rotates as it writes.
func watchLogs(ctx context.Context, data string, log *slog.Logger) {
	var held []string
	for _, p := range studioLogs(data) {
		if goruntime.GOOS == "windows" && filepath.Base(p) == "studio.log" {
			continue
		}
		held = append(held, p)
	}
	logfiles.Watch(ctx, log, held...)
}

