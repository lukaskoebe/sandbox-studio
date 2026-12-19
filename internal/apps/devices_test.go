package apps

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeDevices is the remote listener: it hands out ports from 7900 on.
type fakeDevices struct {
	err     error
	closed  []string
	changed int
}

func (f *fakeDevices) FreeAppPort(used map[int]bool) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	for p := 7900; ; p++ {
		if !used[p] {
			return p, nil
		}
	}
}
func (f *fakeDevices) AppsChanged()             { f.changed++ }
func (f *fakeDevices) CloseApp(id string)       { f.closed = append(f.closed, id) }
func (f *fakeDevices) AppProblem(string) string { return "" }

func TestAppsOnDevices(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	dev := &fakeDevices{}
	w.s.Devices = dev
	a := w.add(nil)
	open := func() []int {
		t.Helper()
		list, err := w.s.ForDevices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ports []int
		for _, d := range list {
			ports = append(ports, d.Port)
		}
		return ports
	}
	if v := w.apps()[0]; v.Devices || open() != nil {
		t.Fatal("an app is open to devices by itself")
	}
	rec := httptest.NewRecorder()
	get := httptest.NewRequest("GET", "/", nil)
	if _, _, _, ok := w.s.EnterApp(rec, get, a.ID, true); ok || rec.Code != 404 {
		t.Fatalf("a closed app: %d", rec.Code)
	}
	dev.err = errors.New("remote access is off")
	if _, err := w.s.SetDevices(ctx, a.EnvironmentID, a.ID, true); !errors.Is(err, ErrDevices) || w.apps()[0].Devices {
		t.Fatal(err)
	}
	dev.err = nil
	v, err := w.s.SetDevices(ctx, a.EnvironmentID, a.ID, true)
	if err != nil || !v.Devices || v.DevicePort != 7900 || !slices.Equal(open(), []int{7900}) || dev.changed == 0 {
		t.Fatalf("%+v %v", v, err)
	}
	// A change of the app, as the teammate makes it, neither opens nor closes it.
	w.add(func(s *store.AppServe) { s.Port = 8001 })
	if v := w.apps()[0]; !v.Devices || v.DevicePort != 7900 {
		t.Fatalf("%+v", v)
	}
	w.add(nil)

	// A page's load starts it; then its requests go to its computer, and count as uses.
	rec = httptest.NewRecorder()
	if _, _, _, ok := w.s.EnterApp(rec, get, a.ID, true); ok || rec.Code != 503 || !strings.Contains(rec.Body.String(), "Starting Desk…") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	w.until(StateRunning)
	id, port, done, ok := w.s.EnterApp(httptest.NewRecorder(), get, a.ID, true)
	if !ok || id != w.sb.ID || port != 8000 {
		t.Fatal(id, port, ok)
	}
	w.s.mu.Lock()
	n := w.s.used[portKey(id, port)].open
	w.s.mu.Unlock()
	if done(); n != 1 {
		t.Fatalf("%d uses", n)
	}

	// Off closes it at once; its port is its own, also for the next time.
	if v, err = w.s.SetDevices(ctx, a.EnvironmentID, a.ID, false); err != nil || v.Devices || open() != nil || !slices.Equal(dev.closed, []string{a.ID}) {
		t.Fatalf("%+v %v %v", v, err, dev.closed)
	}
	if v, err = w.s.SetDevices(ctx, a.EnvironmentID, a.ID, true); err != nil || v.DevicePort != 7900 {
		t.Fatalf("%+v %v", v, err)
	}

	// Gone and added again it is another app: closed, and never with the old one's port.
	if err := w.s.Drop(ctx, v.App); err != nil || len(dev.closed) != 2 {
		t.Fatal(err, dev.closed)
	}
	b := w.add(nil)
	if v := w.apps()[0]; b.ID == a.ID || v.Devices {
		t.Fatalf("%+v", v)
	}
	if v, err = w.s.SetDevices(ctx, b.EnvironmentID, b.ID, true); err != nil || v.DevicePort != 7901 {
		t.Fatalf("%+v %v", v, err)
	}

	// An app that becomes a page is closed, and stays so as a server again.
	page := v.App
	page.Page, page.Serve = "projects/desk/index.html", nil
	if _, err := w.s.Set(ctx, page); err != nil || open() != nil || len(dev.closed) != 3 {
		t.Fatal(err, dev.closed)
	}
	if _, err := w.s.SetDevices(ctx, b.EnvironmentID, b.ID, true); !errors.Is(err, ErrDevices) {
		t.Fatal(err)
	}
	if w.add(nil); open() != nil {
		t.Fatal("it opened to devices again by itself")
	}
}
