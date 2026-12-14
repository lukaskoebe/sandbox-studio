package logfiles

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
	"time"
)

// writeCrash writes the crash file of a run that started at minute n, with body.
func writeCrash(t *testing.T, dir string, n int, body string) string {
	t.Helper()
	at := time.Date(2026, 12, 14, 10, n, 0, 0, time.UTC)
	path := filepath.Join(dir, crashPrefix+at.Format(crashStamp)+".log")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStartCrashFileMakesAnEmptyFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	path, err := StartCrashFile(dir, time.Date(2026, 12, 14, 15, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })
	if filepath.Base(path) != "crash-20261214-153000.log" {
		t.Errorf("crash file = %s", path)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("crash file = %v, %v; want it empty", info, err)
	}
}

func TestLastRunTellsWhetherStudioCrashedLastTime(t *testing.T) {
	dir := t.TempDir()
	writeCrash(t, dir, 1, "panic: old\n")
	last := writeCrash(t, dir, 2, "")
	own := writeCrash(t, dir, 3, "")
	if err := os.WriteFile(filepath.Join(dir, "studio.log"), []byte("not a crash file"), 0o600); err != nil {
		t.Fatal(err)
	}

	c, ok, err := LastRun(dir, own)
	if err != nil || !ok || c.Path != last || c.Crashed() {
		t.Errorf("LastRun = %+v, %v, %v; want the run before, which didn't crash", c, ok, err)
	}
	// No Studio runs: the newest file is the last run's.
	c, ok, err = LastRun(dir, "")
	if err != nil || !ok || c.Path != own {
		t.Errorf("LastRun without a running Studio = %+v, %v, %v", c, ok, err)
	}

	crashed := writeCrash(t, dir, 4, "fatal error: concurrent map writes\n")
	now := writeCrash(t, dir, 5, "")
	c, ok, err = LastRun(dir, now)
	if err != nil || !ok || c.Path != crashed || !c.Crashed() {
		t.Errorf("LastRun = %+v, %v, %v; want the crash", c, ok, err)
	}

	if _, ok, err := LastRun(filepath.Join(dir, "missing"), ""); ok || err != nil {
		t.Errorf("LastRun in a missing directory = %v, %v", ok, err)
	}
}

func TestTidyCrashesKeepsTheLastRunAndFiveCrashes(t *testing.T) {
	dir := t.TempDir()
	var crashes []string
	for n := range 7 {
		crashes = append(crashes, writeCrash(t, dir, 2*n, fmt.Sprintf("panic: %d\n", n)))
		writeCrash(t, dir, 2*n+1, "") // a run that ended cleanly
	}
	last := writeCrash(t, dir, 30, "")
	own := writeCrash(t, dir, 31, "")
	if err := TidyCrashes(dir, own); err != nil {
		t.Fatal(err)
	}
	all, err := Crashes(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range all {
		got = append(got, c.Path)
	}
	want := append(append([]string{}, crashes[2:]...), last, own)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("crash files after tidying:\n got %v\nwant %v", got, want)
	}
}
