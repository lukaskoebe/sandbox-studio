package remote

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"
)

// deviceStatus asks /api/auth/status as a device does, and returns what it clears, if it does.
func deviceStatus(t *testing.T, c *http.Client, cookie string) (statusView, string) {
	t.Helper()
	resp := request(t, c, "GET", "/api/auth/status", cookie, "")
	defer resp.Body.Close()
	var st statusView
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	return st, resp.Header.Get("Clear-Site-Data")
}

// TestOfflineDays: a device learns how long its copies last from the status, 3 days until the
// owner chooses, and the choice survives a restart.
func TestOfflineDays(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	c := ts.client(t)
	ctx := context.Background()
	if st, _ := deviceStatus(t, c, ""); st.OfflineDays != 0 {
		t.Fatalf("an unpaired browser may keep copies for %d days", st.OfflineDays)
	}
	cookie := pair(t, ts, c)
	if st, clears := deviceStatus(t, c, cookie); st.OfflineDays != 3 || clears != "" {
		t.Fatalf("at first: %d days, clears %q", st.OfflineDays, clears)
	}
	for _, days := range []int{-1, 2, 30} {
		if _, err := ts.SetOffline(ctx, days); !errors.Is(err, ErrInvalid) {
			t.Errorf("%d days: %v, want ErrInvalid", days, err)
		}
	}
	for _, days := range []int{7, 0} {
		if v, err := ts.SetOffline(ctx, days); err != nil || v.OfflineDays != days {
			t.Fatalf("%d days: %+v %v", days, v.OfflineDays, err)
		}
		if st, _ := deviceStatus(t, c, cookie); st.OfflineDays != days {
			t.Fatalf("the device hears %d days, want %d", st.OfflineDays, days)
		}
		again := New(ts.st, plainSealer{}, nil, slog.New(slog.DiscardHandler))
		if err := again.load(ctx); err != nil || again.OfflineDays() != days {
			t.Fatalf("after a restart: %d days, want %d (%v)", again.OfflineDays(), days, err)
		}
	}
	// One that can't be read keeps nothing.
	if err := ts.st.SetSetting(ctx, offlineKey, []byte(`"week"`)); err != nil {
		t.Fatal(err)
	}
	again := New(ts.st, plainSealer{}, nil, slog.New(slog.DiscardHandler))
	if err := again.load(ctx); err != nil || again.OfflineDays() != 0 {
		t.Fatalf("an unreadable setting: %d days (%v)", again.OfflineDays(), err)
	}
}

// TestEndedPairingClearsTheBrowser: the next contact of a revoked or an expired device, and a
// sign-out, have the browser drop what it kept. A browser that never paired keeps its storage.
func TestEndedPairingClearsTheBrowser(t *testing.T) {
	app, tier := testApp()
	const all = `"cache", "storage"`
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, ts *testServer, c *http.Client, cookie string)
		path string
	}{
		{"revoked, then the API", revokeAll, "/api/whoami"},
		{"revoked, then the page", revokeAll, "/"},
		{"revoked, then the status", revokeAll, "/api/auth/status"},
		{"revoked, then the pairing page", revokeAll, "/api/pair/info"},
		{"expired", func(_ *testing.T, ts *testServer, _ *http.Client, _ string) {
			now := time.Now()
			ts.Devices.now = func() time.Time { return now.Add(deviceIdle + time.Hour) }
		}, "/api/whoami"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(t, app, tier)
			ts.turnOn(t)
			c := ts.client(t)
			cookie := pair(t, ts, c)
			get := func(cookie string) string {
				resp := request(t, c, "GET", tc.path, cookie, "")
				resp.Body.Close()
				return resp.Header.Get("Clear-Site-Data")
			}
			if got := get(cookie); got != "" {
				t.Fatalf("a paired device is told to clear %s", got)
			}
			if got := get(""); got != "" {
				t.Fatalf("a browser without a cookie is told to clear %s", got)
			}
			tc.end(t, ts, c, cookie)
			if got := get(cookie); got != all {
				t.Fatalf("clears %q, want %q", got, all)
			}
		})
	}
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	c := ts.client(t)
	resp := request(t, c, "POST", "/api/auth/logout", pair(t, ts, c), "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Clear-Site-Data") != all {
		t.Fatalf("sign-out: %d, clears %q", resp.StatusCode, resp.Header.Get("Clear-Site-Data"))
	}
}

func revokeAll(t *testing.T, ts *testServer, _ *http.Client, _ string) {
	t.Helper()
	if _, err := ts.Devices.Revoke(context.Background(), "on the host"); err != nil {
		t.Fatal(err)
	}
}
