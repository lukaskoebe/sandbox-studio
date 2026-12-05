//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// The fake's sessions serve their DevTools on devToolsPort+slot, as Chromium serves its
// debugging protocol on the port --remote-debugging-port=0 picked: the list of tabs, a
// frontend page and the tab's socket, which answers every message with the page's URL.
// With STUDIO_E2E_DEVTOOLS set to the address of a real Chromium's debugging server, the
// port relays to that instead, for its real frontend.
const devToolsPort = 9400

// devToolsTarget is the fake tab's DevTools target ID.
const devToolsTarget = "E2E00000000000000000000000000001"

// devToolsPortOf answers devtools-port for a started session.
func devToolsPortOf(slot int) json.RawMessage {
	out, _ := json.Marshal(map[string]any{"success": true, "data": map[string]int{"port": devToolsPort + slot}, "error": nil})
	return out
}

// devToolsTab returns the started session whose DevTools listen on port, if any.
func (g *Guest) devToolsTab(port int) (*browserVM, *tab) {
	g.mu.Lock()
	b := g.browser
	g.mu.Unlock()
	slot := port - devToolsPort
	if b == nil || slot < 0 || slot > agentproto.MaxBrowserEphemeral {
		return nil, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if t := b.tabs[slot]; t != nil {
		return b, t
	}
	return nil, nil
}

// serveDevTools serves a session's debugging server on one tcp stream.
func (g *Guest) serveDevTools(st net.Conn, br *bufio.Reader, b *browserVM, t *tab, port int) error {
	if addr := os.Getenv("STUDIO_E2E_DEVTOOLS"); addr != "" {
		up, err := net.Dial("tcp", addr)
		if err != nil {
			return err
		}
		defer up.Close()
		go func() {
			io.Copy(up, br)
			up.(*net.TCPConn).CloseWrite()
		}()
		_, err = io.Copy(st, up)
		return err
	}
	conn := &streamConn{Conn: st, r: br, closed: make(chan struct{})}
	page := func() (string, string) {
		b.mu.Lock()
		defer b.mu.Unlock()
		return t.url(), t.title()
	}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Chromium's own checks: a Host that is an address or localhost, and no Origin on a
		// socket it wasn't told to allow.
		if h, _, _ := net.SplitHostPort(r.Host); h != "127.0.0.1" && h != "localhost" {
			http.Error(w, "Host header is specified and is not an IP address or localhost.", http.StatusInternalServerError)
			return
		}
		switch {
		case r.URL.Path == "/json/list":
			u, title := page()
			json.NewEncoder(w).Encode([]map[string]string{{
				"id": devToolsTarget, "type": "page", "title": title, "url": u,
				"webSocketDebuggerUrl": "ws://127.0.0.1:" + strconv.Itoa(port) + "/devtools/page/" + devToolsTarget,
			}})
		case r.URL.Path == "/devtools/devtools_app.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, fakeFrontend)
		case r.URL.Path == "/devtools/page/"+devToolsTarget:
			if r.Header.Get("Origin") != "" {
				http.Error(w, "Rejected an incoming WebSocket connection from the "+r.Header.Get("Origin")+" origin.", http.StatusForbidden)
				return
			}
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			b.devToolsSocket(r.Context(), c, t, page)
		case strings.HasPrefix(r.URL.Path, "/json"), strings.HasPrefix(r.URL.Path, "/devtools/browser"):
			// What Studio must never pass on.
			http.Error(w, "the fake's browser-wide endpoints were reached", http.StatusTeapot)
		default:
			http.NotFound(w, r)
		}
	})}
	srv.Serve(&oneListener{conn: conn})
	<-conn.closed
	return nil
}

// devToolsSocket answers a tab's debugging socket: the file chooser's interception, setting a
// file input's files and dropping files, the script that reports drop-down lists, the option
// chosen for one and focused password fields, as Chromium does for Studio's live view, and
// any other call with the page's URL and title, for the fake frontend.
func (b *browserVM) devToolsSocket(ctx context.Context, c *websocket.Conn, t *tab, page func() (string, string)) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	chooser := make(chan struct{}, 1)
	list := make(chan string, 4)
	seq := 0 // the lists the page reported on this socket, under b.mu
	defer func() {
		b.mu.Lock()
		delete(t.choosers, chooser)
		delete(t.lists, list)
		b.mu.Unlock()
	}()
	// The page's one document is execution context 1; its list reports itself there.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case kind := <-list:
				if kind == "password" {
					// The password field of the sign-in page, with its box.
					r := loginPage[1].rect
					payload, _ := json.Marshal(map[string]any{"rect": map[string]int{"x": r.Min.X, "y": r.Min.Y, "width": r.Dx(), "height": r.Dy()}})
					ev, _ := json.Marshal(map[string]any{"method": "Runtime.bindingCalled",
						"params": map[string]any{"name": "__studioPasswordFocused", "payload": string(payload), "executionContextId": 1}})
					if c.Write(ctx, websocket.MessageText, ev) != nil {
						return
					}
					continue
				}
				b.mu.Lock()
				seq++
				options, selected := []map[string]any{}, 0
				for i, s := range sizes {
					options = append(options, map[string]any{"label": s.label, "disabled": s.disabled, "group": ""})
					if t.values[orderPage[0].ref] == s.label {
						selected = i
					}
				}
				r := orderPage[0].rect
				payload, _ := json.Marshal(map[string]any{"seq": seq, "options": options, "selected": selected,
					"rect": map[string]int{"x": r.Min.X, "y": r.Min.Y, "width": r.Dx(), "height": r.Dy()}})
				b.mu.Unlock()
				ev, _ := json.Marshal(map[string]any{"method": "Runtime.bindingCalled",
					"params": map[string]any{"name": "__studioSelectOpened", "payload": string(payload), "executionContextId": 1}})
				if c.Write(ctx, websocket.MessageText, ev) != nil {
					return
				}
			}
		}
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-chooser:
				ev, _ := json.Marshal(map[string]any{"method": "Page.fileChooserOpened",
					"params": map[string]any{"frameId": "E2EFRAME", "mode": "selectMultiple", "backendNodeId": fileInputNode}})
				if c.Write(ctx, websocket.MessageText, ev) != nil {
					return
				}
			}
		}
	}()
	for {
		_, msg, err := c.Read(ctx)
		if err != nil {
			return
		}
		var call struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Enabled       bool     `json:"enabled"`
				Files         []string `json:"files"`
				BackendNodeID int      `json:"backendNodeId"`
				Type          string   `json:"type"`
				Expression    string   `json:"expression"`
				X             float64  `json:"x"`
				Y             float64  `json:"y"`
				Data          struct {
					Files []string `json:"files"`
				} `json:"data"`
			} `json:"params"`
		}
		json.Unmarshal(msg, &call)
		// Any call the fake doesn't know is answered with the page, for the fake frontend.
		// (page takes the lock itself.)
		u, title := page()
		var result any = map[string]string{"url": u, "title": title}
		var failure string
		var then []byte // an event after the answer
		b.mu.Lock()
		switch call.Method {
		case "Page.enable", "Runtime.addBinding":
			result = map[string]any{}
		case "Runtime.enable":
			result = map[string]any{}
			then, _ = json.Marshal(map[string]any{"method": "Runtime.executionContextCreated",
				"params": map[string]any{"context": map[string]any{"id": 1, "origin": "", "name": "",
					"auxData": map[string]any{"isDefault": true, "type": "default", "frameId": "E2EFRAME"}}}})
		case "Page.addScriptToEvaluateOnNewDocument":
			result = map[string]any{"identifier": "1"}
		case "Runtime.evaluate":
			result = map[string]any{"result": map[string]any{"type": "undefined"}}
			expr := call.Params.Expression
			if _, after, ok := strings.Cut(expr, "__studioSelect.lease("); ok {
				ms, _ := strconv.Atoi(strings.TrimRight(after, ")"))
				t.lists[list] = time.Now().Add(time.Duration(ms) * time.Millisecond)
			}
			if _, after, ok := strings.Cut(expr, "__studioSelect.pick("); ok {
				var n, i int
				fmt.Sscanf(after, "%d, %d", &n, &i)
				picked := n == seq && i >= 0 && i < len(sizes) && !sizes[i].disabled
				if picked {
					t.values[orderPage[0].ref] = sizes[i].label
					t.changed()
				}
				result = map[string]any{"result": map[string]any{"type": "boolean", "value": picked}}
			}
		case "Page.setInterceptFileChooserDialog":
			result = map[string]any{}
			if call.Params.Enabled {
				t.choosers[chooser] = struct{}{}
			} else {
				delete(t.choosers, chooser)
			}
		case "DOM.setFileInputFiles":
			result = map[string]any{}
			if call.Params.BackendNodeID != fileInputNode {
				failure = "No node with given id found"
				break
			}
			t.files = call.Params.Files
			t.changed()
		case "Input.dispatchDragEvent":
			result = map[string]any{}
			if call.Params.Type == "drop" {
				t.dropped, t.dropAt = call.Params.Data.Files, &[2]float64{call.Params.X, call.Params.Y}
				t.changed()
			}
		}
		b.mu.Unlock()
		reply := map[string]any{"id": call.ID, "result": result}
		if failure != "" {
			reply = map[string]any{"id": call.ID, "error": map[string]any{"code": -32000, "message": failure}}
		}
		out, _ := json.Marshal(reply)
		if c.Write(ctx, websocket.MessageText, out) != nil {
			return
		}
		if then != nil && c.Write(ctx, websocket.MessageText, then) != nil {
			return
		}
	}
}

// fakeFrontend stands in for Chromium's DevTools frontend: it connects to the socket its ws
// parameter names, as the real one does, and shows what the page's socket answered.
const fakeFrontend = `<!doctype html><meta charset="utf-8"><title>DevTools</title>
<body style="font:13px system-ui;margin:0;padding:12px;background:#fff;color:#222">
<h1 style="font-size:14px;margin:0 0 8px">Elements · Console · Network</h1>
<p id="state">Connecting…</p>
<script>
const q = new URLSearchParams(location.search)
const ws = new WebSocket((q.has("wss") ? "wss://" + q.get("wss") : "ws://" + q.get("ws")))
const state = document.getElementById("state")
ws.onopen = () => ws.send(JSON.stringify({ id: 1, method: "Page.getNavigationHistory" }))
ws.onmessage = (e) => { const r = JSON.parse(e.data).result; state.textContent = "Inspecting " + r.title + " at " + r.url }
ws.onerror = () => { state.textContent = "The page's socket failed" }
</script>`
