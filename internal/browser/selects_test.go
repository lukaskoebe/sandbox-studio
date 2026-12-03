package browser

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// While the live view is open, its page reports the lists it would open: the script goes into
// each of its documents, its lease is renewed only while the user drives, a list reaches the
// view then, and the option chosen goes back to the document that asked, once.
func TestRelayLists(t *testing.T) {
	v := newWatchedView(t)
	f, ctx := v.f, v.ctx
	// list waits for a command of the lists' that matches, past others.
	list := func(what string, match func(method string, p map[string]any) bool) map[string]any {
		t.Helper()
		for {
			select {
			case c := <-v.lists:
				var p map[string]any
				_ = json.Unmarshal(c.Params, &p)
				if match(c.Method, p) {
					return p
				}
			case <-ctx.Done():
				t.Fatalf("the page's socket got no %s", what)
			}
		}
	}
	evaluate := func(expr string, context float64) func(string, map[string]any) bool {
		return func(method string, p map[string]any) bool {
			return method == "Runtime.evaluate" && p["expression"] == expr && p["contextId"] == context
		}
	}
	event := func(method string, params any) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"method": method, "params": params})
		if err := v.page.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}

	list("Runtime.enable", func(m string, _ map[string]any) bool { return m == "Runtime.enable" })
	list("binding", func(m string, p map[string]any) bool { return m == "Runtime.addBinding" && p["name"] == selectBinding })
	list("script", func(m string, p map[string]any) bool {
		return m == "Page.addScriptToEvaluateOnNewDocument" && p["source"] == selectScript
	})
	// A document that is there already gets the script; an isolated world doesn't.
	event("Runtime.executionContextCreated", map[string]any{"context": map[string]any{"id": 4, "auxData": map[string]any{"isDefault": false}}})
	event("Runtime.executionContextCreated", map[string]any{"context": map[string]any{"id": 3, "auxData": map[string]any{"isDefault": true}}})
	list("script in the document", evaluate(selectScript, 3))

	// While the agent drives, a list the page reports goes nowhere.
	st := f.state(f.ada.ID)
	f.svc.mu.Lock()
	vm, session := st.vm, st.session
	f.svc.mu.Unlock()
	idle := &pageWatch{}
	f.svc.pageEvent(ctx, st, &st.page, f.env, vm, session, nil, idle, "Runtime.bindingCalled",
		json.RawMessage(`{"name":"`+selectBinding+`","payload":"{\"seq\":1,\"options\":[{\"label\":\"a\"}],\"selected\":0}","executionContextId":3}`))
	if idle.menu != nil {
		t.Error("a list while the agent drives was kept")
	}

	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	list("lease", evaluate(leaseExpr, 3))
	payload, _ := json.Marshal(map[string]any{"seq": 2, "selected": 1, "rect": map[string]any{"x": 10, "y": 20, "width": 200, "height": 30},
		"options": []map[string]any{{"label": "Small"}, {"label": "Medium\n  size", "disabled": true, "group": "Sizes"}, {"label": strings.Repeat("é", 150)}}})
	event("Runtime.bindingCalled", map[string]any{"name": selectBinding, "payload": string(payload), "executionContextId": 3})
	asked := v.studio()
	if asked["type"] != "studio_select" || asked["selected"] != float64(1) || asked["id"] == "" {
		t.Fatalf("the view was told %v", asked)
	}
	options := asked["options"].([]any)
	if len(options) != 3 || options[1].(map[string]any)["label"] != "Medium size" || options[1].(map[string]any)["disabled"] != true ||
		options[2].(map[string]any)["label"] != strings.Repeat("é", 100) {
		t.Fatalf("options %v", options)
	}
	if r := asked["rect"].(map[string]any); r["x"] != float64(10) || r["width"] != float64(200) {
		t.Fatalf("rect %v", r)
	}

	// The option chosen goes to the document that asked, for that list.
	if err := v.view.Write(ctx, websocket.MessageText, []byte(`{"type":"studio_select","id":"`+asked["id"].(string)+`","index":2}`)); err != nil {
		t.Fatal(err)
	}
	list("pick", evaluate("globalThis.__studioSelect && globalThis.__studioSelect.pick(2, 2)", 3))
	// An option out of the list ends it unchosen.
	event("Runtime.bindingCalled", map[string]any{"name": selectBinding, "payload": strings.Replace(string(payload), `"seq":2`, `"seq":3`, 1), "executionContextId": 3})
	again := v.studio()
	if err := v.view.Write(ctx, websocket.MessageText, []byte(`{"type":"studio_select","id":"`+again["id"].(string)+`","index":9}`)); err != nil {
		t.Fatal(err)
	}
	list("pick of nothing", evaluate("globalThis.__studioSelect && globalThis.__studioSelect.pick(3, -1)", 3))

	// Handed back, the lease runs out: no more renewals.
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(selectRenew + 200*time.Millisecond) // one in flight may still come
	for len(v.lists) > 0 {
		<-v.lists
	}
	time.Sleep(selectRenew + 500*time.Millisecond)
	for len(v.lists) > 0 {
		if c := <-v.lists; strings.Contains(string(c.Params), "lease(") {
			t.Fatalf("renewed after the handback: %s", c.Params)
		}
	}
}

// A label keeps to one line and to whole characters.
func TestClipLabel(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{{"  a \n b  ", 10, "a b"}, {"abc", 2, "ab"}, {"aéb", 2, "a"}} {
		if got := clipLabel(c.in, c.n); got != c.want {
			t.Errorf("clipLabel(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}
