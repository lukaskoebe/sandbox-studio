package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A preview keeps its port on devices; another gets it only once the first wasn't opened for long.
func TestDevicePreviewPorts(t *testing.T) {
	st, _, _ := openTeammateStore(t)
	ctx := context.Background()
	open := func(sb string, port int, stale time.Time, ports ...int) (int, bool) {
		t.Helper()
		p, err := st.OpenDevicePreview(ctx, sb, port, ports, stale)
		if err != nil {
			t.Fatal(err)
		}
		return p.DevicePort, p.Reused
	}
	past, later := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	if p, re := open("a", 3000, past, 17900, 17901); p != 17900 || re {
		t.Fatal(p, re)
	}
	if p, re := open("a", 5173, past, 17900, 17901); p != 17901 || re {
		t.Fatal(p, re)
	}
	// Its own again, also when that port is in use, as by itself.
	if p, _ := open("a", 3000, past); p != 17900 {
		t.Fatal(p)
	}
	if _, err := st.OpenDevicePreview(ctx, "b", 3000, []int{17900, 17901}, past); !errors.Is(err, ErrNoDevicePort) {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, "UPDATE device_previews SET opened_at = opened_at - 60 WHERE port = 5173"); err != nil {
		t.Fatal(err)
	}
	if p, re := open("b", 3000, later, 17900, 17901); p != 17901 || !re {
		t.Fatal(p, re)
	}
	// It stays marked, and the one that lost its port gets another.
	if _, re := open("b", 3000, past); !re {
		t.Fatal("not marked as reused")
	}
	if p, re := open("a", 5173, past, 17902); p != 17902 || re {
		t.Fatal(p, re)
	}
	// One whose port another program has gets another, and that port stays taken.
	if err := st.SkipDevicePort(ctx, "a", 5173); err != nil {
		t.Fatal(err)
	}
	if p, re := open("a", 5173, past, 17902, 17903); p != 17903 || re {
		t.Fatal(p, re)
	}
}
