package browser

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// A page's drop-down list (a <select> that shows one option) opens in a popup Chromium draws
// apart from the page, which the screencast doesn't carry: in the live view, clicking one
// showed nothing. While the user drives, Studio has the page tell it instead (selectScript),
// shows the options in the view and picks the one chosen (docs/browser.md#drop-down-lists).
const (
	// selectBinding is the function the page calls with a list it would open.
	selectBinding = "__studioSelectOpened"
	// selectLease is how long the page keeps asking Studio after the last renewal: renewed
	// while the user drives, so that the agent's clicks, and the page once the view is gone,
	// open lists as Chromium does.
	selectLease = 8 * time.Second
	// selectRenew is how often the view's watch renews the lease while the user drives, and
	// selectCheck how often it looks whether they do.
	selectRenew = time.Second
	selectCheck = 250 * time.Millisecond
	// maxSelectOptions and maxSelectLabel bound what the view is shown of a list.
	maxSelectOptions = 500
	maxSelectLabel   = 200
	maxSelectPayload = 256 << 10
)

// selectScript runs in each document of the watched page, in its main world, before the
// page's own scripts. A press of the left button on a drop-down list, or the keys that open
// one, while the lease runs, calls selectBinding with its options instead of opening it;
// __studioSelect.pick then sets the one chosen as a user's choice would, with input and change
// events. It installs itself once per document.
//
// While the lease runs it also calls passwordBinding when a password field gets the focus, by
// a press, Tab or the page's own script, with the field's box (passwords.go). The focused
// field is looked at again with each renewal, so a field that had the focus before the user
// took over, or that the page focused before the lease reached a new document, counts too, and
// one that keeps it marks the page again after its address changed: again says it was
// reported before. It never reads what a field holds.
const selectScript = `(() => {
  if (globalThis.__studioSelect) return
  const binding = "` + selectBinding + `", passwordCall = "` + passwordBinding + `"
  let until = 0, open = null, seq = 0, focused = null
  const plain = (s) => s instanceof HTMLSelectElement && !s.multiple && s.size <= 1 && !s.disabled
  const box = (el) => {
    if (window !== window.top) return null
    const r = el.getBoundingClientRect()
    return { x: r.left, y: r.top, width: r.width, height: r.height }
  }
  const password = (el, again) => {
    const call = globalThis[passwordCall]
    if (!(el instanceof HTMLInputElement) || el.type !== "password" || performance.now() > until || typeof call !== "function") return
    focused = el
    call(JSON.stringify(again ? { rect: box(el), again: true } : { rect: box(el) }))
  }
  const active = () => {
    let el = document.activeElement
    while (el && el.shadowRoot && el.shadowRoot.activeElement) el = el.shadowRoot.activeElement
    return el
  }
  addEventListener("focusin", (e) => password(e.composedPath()[0]), true)
  const report = (s) => {
    const call = globalThis[binding]
    if (performance.now() > until || typeof call !== "function") return false
    const options = []
    for (const o of Array.from(s.options).slice(0, ` + "500" + `)) {
      const g = o.parentElement instanceof HTMLOptGroupElement ? o.parentElement : null
      options.push({ label: (o.label || o.text || "").slice(0, 200), disabled: o.disabled || !!(g && g.disabled), group: g ? (g.label || "").slice(0, 100) : "" })
    }
    open = s
    seq++
    call(JSON.stringify({ seq, options, selected: s.selectedIndex, rect: box(s) }))
    return true
  }
  addEventListener("mousedown", (e) => {
    if (e.button !== 0) return
    const t = e.composedPath()[0]
    const s = t instanceof Element ? t.closest("select") : null
    if (!plain(s) || !report(s)) return
    e.preventDefault()
    s.focus()
  }, true)
  addEventListener("keydown", (e) => {
    const s = e.composedPath()[0]
    if (!plain(s)) return
    if (e.key === " " || e.key === "F4" || (e.altKey && (e.key === "ArrowDown" || e.key === "ArrowUp"))) {
      if (report(s)) e.preventDefault()
    }
  }, true)
  Object.defineProperty(globalThis, "__studioSelect", { value: Object.freeze({
    lease(ms) {
      until = performance.now() + Math.min(ms, 60000)
      const el = active()
      password(el, el === focused)
    },
    pick(n, i) {
      const s = open
      if (n !== seq || !s || !s.isConnected) return false
      open = null
      s.focus()
      if (i < 0 || i >= s.options.length || s.options[i].disabled) return false
      if (s.selectedIndex !== i) {
        s.selectedIndex = i
        s.dispatchEvent(new Event("input", { bubbles: true, composed: true }))
        s.dispatchEvent(new Event("change", { bubbles: true }))
      }
      return true
    },
  }) })
})()`

// selectMenu is a list the page asked the view to show: in which document, and which time.
type selectMenu struct {
	id      string
	context int64
	seq     int
	n       int
}

// selectOption is one option of a list, as the view shows it.
type selectOption struct {
	Label    string `json:"label"`
	Disabled bool   `json:"disabled,omitempty"`
	Group    string `json:"group,omitempty"`
}

// selectRect is a list's box in CSS pixels on the page; the page leaves it out for a list in
// a frame.
type selectRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// enableSelects has the watched page tell Studio of the lists it opens and of the password
// fields the user focuses. A browser that refuses any of it leaves lists as they were; the
// watch goes on for files.
func (s *Service) enableSelects(ctx context.Context, w *pageWatch) {
	for _, c := range []struct {
		method string
		params any
	}{
		{"Runtime.enable", nil},
		{"Runtime.addBinding", map[string]string{"name": selectBinding}},
		{"Runtime.addBinding", map[string]string{"name": passwordBinding}},
		{"Page.addScriptToEvaluateOnNewDocument", map[string]string{"source": selectScript}},
	} {
		if _, err := w.call(ctx, c.method, c.params); err != nil {
			s.log().Debug("the browser page won't report its lists", "call", c.method, "err", err)
			return
		}
	}
}

// documentEvent keeps w's list of the page's documents (the main world of each frame) from
// the Runtime domain's events, and installs selectScript in each new one, whose lease starts
// at once while the user drives. It runs on w's reader, so its calls go on their own.
func (s *Service) documentEvent(ctx context.Context, w *pageWatch, driving func() bool, method string, params json.RawMessage) {
	switch method {
	case "Runtime.executionContextCreated":
		var p struct {
			Context struct {
				ID      int64 `json:"id"`
				AuxData struct {
					IsDefault bool `json:"isDefault"`
				} `json:"auxData"`
			} `json:"context"`
		}
		if json.Unmarshal(params, &p) != nil || !p.Context.AuxData.IsDefault {
			return
		}
		w.mu.Lock()
		if w.contexts == nil {
			w.contexts = map[int64]bool{}
		}
		w.contexts[p.Context.ID] = true
		w.mu.Unlock()
		go func() {
			ctx, cancel := context.WithTimeout(ctx, cdpWait)
			defer cancel()
			expr := selectScript
			if driving() {
				expr += ";" + leaseExpr
			}
			_, _ = w.call(ctx, "Runtime.evaluate", map[string]any{"expression": expr, "contextId": p.Context.ID})
		}()
	case "Runtime.executionContextDestroyed":
		var p struct {
			ID int64 `json:"executionContextId"`
		}
		if json.Unmarshal(params, &p) == nil {
			w.mu.Lock()
			delete(w.contexts, p.ID)
			w.mu.Unlock()
		}
	case "Runtime.executionContextsCleared":
		w.mu.Lock()
		w.contexts = nil
		w.mu.Unlock()
	}
}

// leaseExpr renews the lease of selectScript in a document.
var leaseExpr = "globalThis.__studioSelect && globalThis.__studioSelect.lease(" + strconv.FormatInt(selectLease.Milliseconds(), 10) + ")"

// renewSelects renews the lease of every document of w's page, while the user drives.
func (s *Service) renewSelects(ctx context.Context, w *pageWatch) {
	w.mu.Lock()
	ids := make([]int64, 0, len(w.contexts))
	for id := range w.contexts {
		ids = append(ids, id)
	}
	w.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, selectRenew)
	defer cancel()
	for _, id := range ids {
		// A document that went meanwhile refuses; its Destroyed event follows.
		_, _ = w.call(ctx, "Runtime.evaluate", map[string]any{"expression": leaseExpr, "contextId": id})
	}
}

// selectOpened tells the view of a list the page would open, while the user drives.
func (s *Service) selectOpened(ctx context.Context, client *websocket.Conn, w *pageWatch, params json.RawMessage) {
	var p struct {
		Name    string `json:"name"`
		Payload string `json:"payload"`
		Context int64  `json:"executionContextId"`
	}
	if json.Unmarshal(params, &p) != nil || p.Name != selectBinding || len(p.Payload) > maxSelectPayload {
		return
	}
	var list struct {
		Seq      int            `json:"seq"`
		Options  []selectOption `json:"options"`
		Selected int            `json:"selected"`
		Rect     *selectRect    `json:"rect"`
	}
	if json.Unmarshal([]byte(p.Payload), &list) != nil || list.Seq < 1 {
		return
	}
	if len(list.Options) > maxSelectOptions {
		list.Options = list.Options[:maxSelectOptions]
	}
	for i := range list.Options {
		list.Options[i].Label = clipLabel(list.Options[i].Label, maxSelectLabel)
		list.Options[i].Group = clipLabel(list.Options[i].Group, 100)
	}
	if list.Selected < -1 || list.Selected >= len(list.Options) {
		list.Selected = -1
	}
	if r := list.Rect; r != nil && !(r.Width >= 0 && r.Height >= 0 && r.X > -1e5 && r.Y > -1e5 && r.X < 1e5 && r.Y < 1e5 && r.Width < 1e5 && r.Height < 1e5) {
		list.Rect = nil
	}
	w.mu.Lock()
	w.menus++
	m := &selectMenu{id: strconv.Itoa(w.menus), context: p.Context, seq: list.Seq, n: len(list.Options)}
	w.menu = m
	w.mu.Unlock()
	msg := map[string]any{"type": "studio_select", "id": m.id, "options": list.Options, "selected": list.Selected}
	if list.Rect != nil {
		msg["rect"] = list.Rect
	}
	b, _ := json.Marshal(msg)
	_ = client.Write(ctx, websocket.MessageText, b)
}

// clipLabel keeps s to n bytes of whole runes, on one line.
func clipLabel(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// selectMessage is the view's answer to a list: the option chosen, or -1 when none was.
type selectMessage struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Index int    `json:"index"`
}

// parseSelectMessage reads a message of the view's that answers a list.
func parseSelectMessage(data []byte) (selectMessage, bool) {
	var m selectMessage
	if json.Unmarshal(data, &m) != nil || m.Type != "studio_select" {
		return selectMessage{}, false
	}
	return m, true
}

// pickOption sets the option the user chose in the view, on the list the page asked about
// last, while the user drives.
func (s *Service) pickOption(ctx context.Context, st *state, pg *page, envID, vm, session string, vf *viewFiles, m selectMessage) {
	s.mu.Lock()
	ok := s.streamCurrentLocked(st, pg, envID, vm, session) && pg.takeover
	s.mu.Unlock()
	w := vf.get()
	if !ok || w == nil {
		return
	}
	w.mu.Lock()
	menu := w.menu
	if menu == nil || menu.id != m.ID {
		w.mu.Unlock()
		return
	}
	w.menu = nil
	w.mu.Unlock()
	index := m.Index
	if index < -1 || index >= menu.n {
		index = -1
	}
	ctx, cancel := context.WithTimeout(ctx, cdpWait)
	defer cancel()
	// -1 still ends the list, which hands the focus back to it, as Escape would.
	expr := "globalThis.__studioSelect && globalThis.__studioSelect.pick(" + strconv.Itoa(menu.seq) + ", " + strconv.Itoa(index) + ")"
	if _, err := w.call(ctx, "Runtime.evaluate", map[string]any{"expression": expr, "contextId": menu.context}); err != nil {
		s.log().Debug("setting a list's option", "teammate", st.teammate, "err", err)
	}
}
