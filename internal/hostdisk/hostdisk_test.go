package hostdisk

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestWatchNamesTheFullestDisk(t *testing.T) {
	free := map[string]uint64{"/data": 40 << 30, "/msb": 12 << 30}
	var log bytes.Buffer
	w := &Watch{Dirs: []string{"/data", "/msb", "/missing"}, Log: slog.New(slog.NewTextHandler(&log, nil)),
		Free: func(dir string) (uint64, error) {
			if n, ok := free[dir]; ok {
				return n, nil
			}
			return 0, errors.New("no such directory")
		}}

	st := w.Check()
	if st.Level != Low || st.Free != 12<<30 || st.Dir != "/msb" || st.WarnBelow != WarnBelow || st.RefuseBelow != RefuseBelow {
		t.Fatalf("12 GB free: %+v", st)
	}
	if err := w.RoomForNew(); err != nil {
		t.Fatalf("a new computer under the warning: %v", err)
	}
	if !strings.Contains(log.String(), "getting full") || strings.Count(log.String(), "\n") != 1 {
		t.Errorf("log, once for the change:\n%s", log.String())
	}

	free["/msb"] = 3 << 30
	err := w.RoomForNew()
	var low *LowDiskError
	if !errors.Is(err, ErrLowDisk) || !errors.As(err, &low) || low.State.Level != Full {
		t.Fatalf("3 GB free: %v", err)
	}
	for _, want := range []string{"only 3.0 GB is free on the disk with /msb", "under 5.0 GB", "running computers keep going", "checkpoints"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %q", want, err)
		}
	}

	free["/msb"] = 100 << 30
	if st := w.Check(); st.Level != OK || st.Dir != "/data" {
		t.Fatalf("room again: %+v", st)
	}
	if !strings.Contains(log.String(), "has room again") {
		t.Errorf("log:\n%s", log.String())
	}
}

func TestWatchWithoutAnyKnownDisk(t *testing.T) {
	w := &Watch{Dirs: []string{"/missing"}, Free: func(string) (uint64, error) { return 0, errors.New("unknown") }}
	if st := w.Check(); st.Level != OK || st.Free != 0 {
		t.Fatalf("unknown free space: %+v", st)
	}
	if err := w.RoomForNew(); err != nil {
		t.Fatalf("refused without knowing: %v", err)
	}
}

// With WarnOnly, as on macOS, a nearly full disk warns and refuses nothing; Warn logs what
// goes ahead on a low disk.
func TestWarnOnlyAndWarn(t *testing.T) {
	var log bytes.Buffer
	w := &Watch{Dirs: []string{"/data"}, WarnOnly: true, Log: slog.New(slog.NewTextHandler(&log, nil)),
		Free: func(string) (uint64, error) { return 3 << 30, nil }}
	if st := w.Check(); st.Level != Full || st.Refuses {
		t.Fatalf("state %+v", st)
	}
	if err := w.RoomForNew(); err != nil {
		t.Fatalf("WarnOnly refused: %v", err)
	}
	w.Warn("restoring a checkpoint")
	for _, want := range []string{"not counting what macOS can purge", "purgeable space", `what="restoring a checkpoint"`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("no %q in\n%s", want, log.String())
		}
	}
	w.WarnOnly = false
	if st := w.Check(); !st.Refuses {
		t.Fatalf("state %+v", st)
	}
	if err := w.RoomForNew(); !errors.Is(err, ErrLowDisk) {
		t.Fatalf("refuses: %v", err)
	}
}
