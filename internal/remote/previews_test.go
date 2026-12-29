package remote

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// previewWorld is an appWorld without apps, whose computers all run the fake program.
func previewWorld(t *testing.T) *appWorld {
	t.Helper()
	w := newAppWorld(t)
	w.set()
	w.FirstPreviewPort = 17950
	w.DialPreview = func(ctx context.Context, id string, port int) (net.Conn, error) {
		if port != 3000 {
			return nil, errors.New("nothing listens")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", w.apps.guest.Listener.Addr().String())
	}
	return w
}

func (w *appWorld) preview(t *testing.T, sandbox string, port int, path string) (u, cookie, page string) {
	t.Helper()
	u, err := w.PreviewLogin(context.Background(), w.device, sandbox, port, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := w.get(t, "GET", u, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if resp.StatusCode != 200 || len(resp.Cookies()) != 1 {
		t.Fatalf("login: %d %v", resp.StatusCode, resp.Header)
	}
	c := resp.Cookies()[0]
	return u, c.Name + "=" + c.Value, text(resp)
}

func TestPreviewOnADevice(t *testing.T) {
	w := previewWorld(t)
	ctx := context.Background()
	var counted []int
	w.CountPreview = func(id string, port, status int) {
		if id == "iris" {
			counted = append(counted, status)
		}
	}
	if _, err := w.PreviewLogin(ctx, w.device, "iris", 3000, "", nil); !errors.Is(err, ErrPreviewsOff) {
		t.Fatal(err)
	}
	v, err := w.SetPreviews(ctx, true)
	if err != nil || !v.Previews || !v.ByName {
		t.Fatalf("%v by name %v, %v", v.Previews, v.ByName, err)
	}
	u, cookie, page := w.preview(t, "iris", 3000, "/login?a=1&b=2")
	if !strings.HasPrefix(u, "https://10.1.2.3:17950/__studio/app-login?token=") || !strings.Contains(page, `content="0;url=/login?a=1&amp;b=2"`) {
		t.Fatal(u, page)
	}
	at := "https://10.1.2.3:17950/"
	resp := w.get(t, "GET", at, map[string]string{"Cookie": cookie})
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	if h, host := w.apps.got(); host != "localhost:3000" || h.Get("Cookie") != "" {
		t.Fatalf("the program saw %q %v", host, h)
	}
	if !slices.Equal(counted, []int{200}) {
		t.Fatal(counted)
	}
	// Another computer's preview is another origin, and neither's sign-in works at the other.
	u2, cookie2, _ := w.preview(t, "bram", 3000, "")
	if !strings.HasPrefix(u2, "https://10.1.2.3:17951/") {
		t.Fatal(u2)
	}
	for _, h := range []map[string]string{
		{"Cookie": cookie2},
		{"Cookie": strings.Replace(cookie2, "17951", "17950", 1)},
		{},
	} {
		if got := w.get(t, "GET", at, h).StatusCode; got != 401 {
			t.Errorf("%v: %d", h, got)
		}
	}
	if got := w.get(t, "GET", at+"data", map[string]string{"Cookie": cookie, "Sec-Fetch-Site": "same-site", "Sec-Fetch-Mode": "cors"}).StatusCode; got != 403 {
		t.Errorf("from the other preview's page: %d", got)
	}
	// It keeps its port.
	if again, _, _ := w.preview(t, "iris", 3000, ""); !strings.HasPrefix(again, at) {
		t.Fatal(again)
	}
	// Nothing on the port says so.
	_, dead, _ := w.preview(t, "iris", 4000, "")
	if r := w.get(t, "GET", "https://10.1.2.3:17952/", map[string]string{"Cookie": dead}); r.StatusCode != 502 || !strings.Contains(text(r), "Nothing answered on port 4000") {
		t.Fatal(r.StatusCode)
	}

	// Off ends them, and Studio has its address back.
	if v, err = w.SetPreviews(ctx, false); err != nil || v.Previews || v.ByName {
		t.Fatalf("%v by name %v, %v", v.Previews, v.ByName, err)
	}
	if at := w.net.socket("10.1.2.3:17950"); at != "" {
		if _, err := net.DialTimeout("tcp", at, time.Second); err == nil {
			t.Fatal("the preview's port is still open")
		}
	}
}

func TestPreviewPathsStayOnThePreview(t *testing.T) {
	for in, want := range map[string]string{"": "/", "/": "/", "/a b?x=1#y": "/a%20b?x=1#y", `/a"b`: "/a%22b"} {
		if got, err := previewPath(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"//evil.example", `/\evil.example`, "https://evil.example/", "a", "/\r\nx", "/" + strings.Repeat("a", maxPreviewPath)} {
		if got, err := previewPath(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

// A port that was another preview's: what that one left in the browser goes at the first visit.
func TestPreviewOnAReusedPortClearsStorage(t *testing.T) {
	w := previewWorld(t)
	ctx := context.Background()
	if _, err := w.SetPreviews(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Store.OpenDevicePreview(ctx, "gone", 3000, []int{17950}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if p, err := w.Store.OpenDevicePreview(ctx, "iris", 3000, []int{17950}, time.Now().Add(time.Hour)); err != nil || !p.Reused {
		t.Fatal(p, err)
	}
	for i, want := range []string{`"storage"`, ""} {
		u, err := w.PreviewLogin(ctx, w.device, "iris", 3000, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := w.get(t, "GET", u, map[string]string{"Sec-Fetch-Site": "cross-site"}).Header.Get("Clear-Site-Data"); got != want {
			t.Errorf("visit %d: %q", i+1, got)
		}
	}
}

func TestPreviewsNeedANameForStudio(t *testing.T) {
	w := previewWorld(t)
	ctx := context.Background()
	if _, err := w.Update(ctx, Update{Settings: Settings{Networks: home, Name: "10.1.2.3"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.SetPreviews(ctx, true); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "name") {
		t.Fatal(err)
	}
	if _, err := w.Update(ctx, Update{}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.SetPreviews(ctx, true); !errors.Is(err, ErrOff) {
		t.Fatal(err)
	}
}

// A preview's port closes once its last sign-in is over, and a revoke ends its requests.
func TestPreviewEnds(t *testing.T) {
	w := previewWorld(t)
	ctx := context.Background()
	if _, err := w.SetPreviews(ctx, true); err != nil {
		t.Fatal(err)
	}
	_, cookie, _ := w.preview(t, "iris", 3000, "")
	if n := len(w.openPreviews(w.Devices.clock())); n != 1 {
		t.Fatal(n)
	}
	if _, err := w.Devices.Revoke(ctx, "on the host", w.device); err != nil {
		t.Fatal(err)
	}
	if got := w.get(t, "GET", "https://10.1.2.3:17950/", map[string]string{"Cookie": cookie}).StatusCode; got != http.StatusUnauthorized {
		t.Fatal(got)
	}
	if n := len(w.openPreviews(w.Devices.clock().Add(appTicketFor + appSessionFor))); n != 0 {
		t.Fatal(n)
	}
	w.Refresh(ctx)
	if at := w.net.socket("10.1.2.3:17950"); at != "" {
		if _, err := net.DialTimeout("tcp", at, time.Second); err == nil {
			t.Fatal("the preview's port is still open")
		}
	}
}

// A preview whose port another program took since gets another one.
func TestPreviewMovesOffATakenPort(t *testing.T) {
	w := previewWorld(t)
	ctx := context.Background()
	if _, err := w.SetPreviews(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Store.OpenDevicePreview(ctx, "iris", 3000, []int{17960}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	w.Reserved = append(w.Reserved, 17960) // nothing can listen there
	if u, _, _ := w.preview(t, "iris", 3000, ""); !strings.HasPrefix(u, "https://10.1.2.3:17950/") {
		t.Fatal(u)
	}
}
