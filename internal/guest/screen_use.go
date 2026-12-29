//go:build linux

package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

const (
	// maxShotSide is the longest side of a screenshot an agent gets. Models scale larger pictures
	// down themselves, and then point at the wrong place.
	maxShotSide = 1600
	// maxShotBytes keeps a screenshot, in base64, within one agentproto.MaxCallLine.
	maxShotBytes = 700 << 10
	// runGrace is how long a program started on the screen gets to fail right away.
	runGrace = 1500 * time.Millisecond
)

// screenActions are the actions passed on to Selkies, and whether each needs a place.
var screenActions = map[string]bool{
	"left_click": false, "right_click": false, "middle_click": false, "double_click": false, "triple_click": false,
	"mouse_move": true, "left_click_drag": true, "type": false, "key": false, "scroll": false,
}

// screenCall answers agentproto.MethodScreen, the call of `studio screen`.
func (a *Agent) screenCall(ctx context.Context, params json.RawMessage) (agentproto.ScreenReply, error) {
	var c agentproto.ScreenCall
	var none agentproto.ScreenReply
	if err := json.Unmarshal(params, &c); err != nil {
		return none, err
	}
	switch c.Action {
	case "start":
		a.screen.start(a.runScreen)
	case "stop":
		a.screen.stop()
	case "status":
	default:
		if s := a.screen.now(); s.State != agentproto.ScreenOn {
			return none, fmt.Errorf("the screen is %s: run studio screen start", s.State)
		}
		return a.useScreen(ctx, c)
	}
	return agentproto.ScreenReply{Screen: a.screen.now()}, nil
}

func (a *Agent) useScreen(ctx context.Context, c agentproto.ScreenCall) (agentproto.ScreenReply, error) {
	on := agentproto.ScreenReply{Screen: agentproto.Screen{State: agentproto.ScreenOn}}
	h := &a.screen
	switch c.Action {
	case "run":
		return on, a.runOnScreen(c)
	case "screenshot":
		return h.screenshot(ctx, c.Region)
	case "wait_for_change":
		r, err := h.ask(ctx, map[string]any{"action": c.Action, "duration": min(max(c.Seconds, 0.1), 60)})
		on.Change = r.Status
		return on, err
	}
	place, ok := screenActions[c.Action]
	if !ok {
		return on, fmt.Errorf("unknown screen action %q", c.Action)
	}
	body := map[string]any{"action": c.Action}
	if place && c.At == nil || c.Action == "left_click_drag" && c.From == nil {
		return on, fmt.Errorf("%s needs a place", c.Action)
	}
	for name, p := range map[string][]int{"coordinate": c.At, "start_coordinate": c.From} {
		if p == nil {
			continue
		}
		q, err := h.full(p, 2)
		if err != nil {
			return on, err
		}
		body[name] = q
	}
	if c.Text != "" {
		body["text"] = c.Text
	}
	if c.Action == "scroll" {
		if !slices.Contains([]string{"up", "down", "left", "right"}, c.Direction) {
			return on, fmt.Errorf("scroll goes up, down, left or right, not %q", c.Direction)
		}
		body["scroll_direction"], body["scroll_amount"] = c.Direction, min(max(c.Amount, 1), 100)
	}
	_, err := h.ask(ctx, body)
	return on, err
}

// selkiesReply is the parts of an answer of Selkies' Computer Use that count here.
type selkiesReply struct {
	Error  string `json:"error"`
	Data   []byte `json:"data"`
	Status string `json:"status"`
}

// ask has Selkies do one action. Only the guest agent has the token it asks for.
func (h *screenHost) ask(ctx context.Context, body map[string]any) (selkiesReply, error) {
	var out selkiesReply
	h.mu.Lock()
	token := h.token
	h.mu.Unlock()
	b, err := json.Marshal(body)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url+"/api/computer-use", bytes.NewReader(b))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, fmt.Errorf("the screen didn't answer: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("the screen answered %s", resp.Status)
	}
	if out.Error != "" {
		return out, errors.New(out.Error)
	}
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("the screen answered %s", resp.Status)
	}
	return out, nil
}

// full turns n numbers of the last screenshot into the screen's own pixels.
func (h *screenHost) full(p []int, n int) ([]int, error) {
	if len(p) != n {
		return nil, fmt.Errorf("%d numbers, not %d", n, len(p))
	}
	h.mu.Lock()
	scale := h.scale
	h.mu.Unlock()
	out := make([]int, n)
	for i, v := range p {
		if v < 0 {
			return nil, fmt.Errorf("%d is outside the screen", v)
		}
		out[i] = v
		if scale > 1 {
			out[i] = int(math.Round((float64(v)+0.5)*scale - 0.5))
		}
	}
	return out, nil
}

// screenshot is the whole screen, scaled down if it is large, or region of the last one in full
// detail. Only a whole one changes what places are counted in.
func (h *screenHost) screenshot(ctx context.Context, region []int) (agentproto.ScreenReply, error) {
	out := agentproto.ScreenReply{Screen: agentproto.Screen{State: agentproto.ScreenOn}, Type: "image/png"}
	body := map[string]any{"action": "screenshot"}
	if region != nil {
		r, err := h.full(region, 4)
		if err != nil {
			return out, err
		}
		if r[0] >= r[2] || r[1] >= r[3] {
			return out, errors.New("the region is empty: give left, top, right, bottom")
		}
		body = map[string]any{"action": "zoom", "region": r}
	}
	r, err := h.ask(ctx, body)
	if err != nil {
		return out, err
	}
	img, err := png.Decode(bytes.NewReader(r.Data))
	if err != nil {
		return out, fmt.Errorf("the screenshot doesn't decode: %w", err)
	}
	size := img.Bounds().Size()
	scale := max(1, float64(max(size.X, size.Y))/maxShotSide)
	if region == nil {
		h.mu.Lock()
		h.scale = scale
		h.mu.Unlock()
	}
	out.Data = r.Data
	if scale > 1 {
		img = shrink(img, scale)
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			return out, err
		}
		out.Data = b.Bytes()
	}
	for q := 90; len(out.Data) > maxShotBytes && q > 20; q -= 20 {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q}); err != nil {
			return out, err
		}
		out.Data, out.Type = b.Bytes(), "image/jpeg"
	}
	out.Width, out.Height = img.Bounds().Dx(), img.Bounds().Dy()
	return out, nil
}

// shrink scales img down by scale, each pixel the mean of those it covers.
func shrink(img image.Image, scale float64) image.Image {
	b := img.Bounds()
	w, h := max(1, int(float64(b.Dx())/scale)), max(1, int(float64(b.Dy())/scale))
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := y*b.Dy()/h, max((y+1)*b.Dy()/h, y*b.Dy()/h+1)
		for x := range w {
			x0, x1 := x*b.Dx()/w, max((x+1)*b.Dx()/w, x*b.Dx()/w+1)
			var r, g, bl, n uint32
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, _ := img.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					r, g, bl, n = r+cr>>8, g+cg>>8, bl+cb>>8, n+1
				}
			}
			out.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255})
		}
	}
	return out
}

// runOnScreen starts a program on the screen, apart from the agent that asks, and returns once it
// runs. One that fails right away says why.
func (a *Agent) runOnScreen(c agentproto.ScreenCall) error {
	if len(c.Args) == 0 {
		return errors.New("no program")
	}
	// env finds the program on the login shell's PATH, as a terminal does.
	cmd := a.command("/bin/bash", append([]string{"-lc", `exec "$@"`, "studio-screen"}, c.Args...)...)
	cmd.Env = append(cmd.Env, "DISPLAY="+agentproto.ScreenDisplay, "XDG_RUNTIME_DIR="+screenRuntimeDir)
	if c.Dir != "" {
		cmd.Dir = c.Dir
	}
	log, err := os.CreateTemp("/run/studio-agent", "screen-run-*.log")
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		log.Close()
		os.Remove(log.Name())
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	done := func() { log.Close(); os.Remove(log.Name()) }
	select {
	case err := <-ended:
		out := logTail(log.Name())
		done()
		if err != nil {
			return fmt.Errorf("%s: %w: %s", c.Args[0], err, out)
		}
		return nil
	case <-time.After(runGrace):
		go func() { <-ended; done() }()
		return nil
	}
}
