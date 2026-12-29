//go:build linux

package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

func TestUseScreen(t *testing.T) {
	size, noisy := image.Pt(1440, 900), false
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		got = nil
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		reply := map[string]any{"result": "ok", "change_counter": 3}
		if got["action"] == "screenshot" || got["action"] == "zoom" {
			img := image.NewRGBA(image.Rectangle{Max: size})
			for i := range img.Pix {
				if noisy {
					img.Pix[i] = uint8(rand.IntN(256))
				}
			}
			img.SetRGBA(0, 0, color.RGBA{255, 0, 0, 255})
			var b bytes.Buffer
			_ = png.Encode(&b, img)
			reply = map[string]any{"data": b.Bytes()}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	a := &Agent{}
	a.screen.url, a.screen.token, a.screen.scale = srv.URL, "secret", 1
	use := func(c agentproto.ScreenCall) agentproto.ScreenReply {
		t.Helper()
		r, err := a.useScreen(context.Background(), c)
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		return r
	}
	wantPlace := func(x, y float64) {
		t.Helper()
		if !reflect.DeepEqual(got["coordinate"], []any{x, y}) {
			t.Errorf("clicked at %v, not %v,%v", got["coordinate"], x, y)
		}
	}

	if r := use(agentproto.ScreenCall{Action: "screenshot"}); r.Width != 1440 || r.Height != 900 || r.Type != "image/png" {
		t.Errorf("a small screen: %d x %d %s", r.Width, r.Height, r.Type)
	}
	use(agentproto.ScreenCall{Action: "left_click", At: []int{100, 50}})
	wantPlace(100, 50)

	// A large screen comes scaled down, and places on that picture reach the same spot.
	size, noisy = image.Pt(3200, 1800), true
	r := use(agentproto.ScreenCall{Action: "screenshot"})
	if r.Width != 1600 || r.Height != 900 || r.Type != "image/jpeg" || len(r.Data) > maxShotBytes {
		t.Errorf("a large screen: %d x %d %s, %d bytes", r.Width, r.Height, r.Type, len(r.Data))
	}
	use(agentproto.ScreenCall{Action: "left_click", At: []int{100, 50}})
	wantPlace(201, 101)

	// A part in full detail is of that picture too, and leaves what places mean as it was.
	size, noisy = image.Pt(200, 100), false
	if r := use(agentproto.ScreenCall{Action: "screenshot", Region: []int{0, 0, 100, 50}}); r.Width != 200 {
		t.Errorf("a part is %d wide", r.Width)
	}
	if got["action"] != "zoom" {
		t.Errorf("asked for %v", got["action"])
	}
	use(agentproto.ScreenCall{Action: "mouse_move", At: []int{100, 50}})
	wantPlace(201, 101)

	for _, c := range []agentproto.ScreenCall{
		{Action: "record_start"}, {Action: "mouse_move"}, {Action: "left_click", At: []int{1}}, {Action: "left_click", At: []int{-1, 2}},
		{Action: "scroll", Direction: "sideways"}, {Action: "left_click_drag", At: []int{1, 2}}, {Action: "run"},
		{Action: "screenshot", Region: []int{5, 5, 5, 9}},
	} {
		if _, err := a.useScreen(context.Background(), c); err == nil {
			t.Errorf("%+v did not fail", c)
		}
	}
	a.screen.token = "other"
	if _, err := a.useScreen(context.Background(), agentproto.ScreenCall{Action: "key", Text: "a"}); err == nil {
		t.Error("a refused token did not fail")
	}
	a.screen = screenHost{}
	if _, err := a.screenCall(context.Background(), json.RawMessage(`{"action":"screenshot"}`)); err == nil {
		t.Error("a screenshot of a screen that is off did not fail")
	}
}
